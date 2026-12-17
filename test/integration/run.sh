#!/usr/bin/env bash
# ssh-remote integration test: local ssh -> sshd container in podman (on the kind network) -> kind cluster.
# Usage: test/integration/run.sh [kind cluster name, default k8s]
# Environment: APT_MIRROR (apt mirror for building the sshd image), SSH_PORT (default 22022)
set -euo pipefail
CLUSTER=${1:-k8s}
CTX="kind-$CLUSTER"
NODE="$CLUSTER-control-plane"
SSH_PORT=${SSH_PORT:-22022}
IMAGE=localhost/kbx-it-sshd:latest
NAME=kbx-it-sshd
cd "$(dirname "$0")/../.."
WORK=$(mktemp -d)
TOTAL=8
SSH_PASSWORD=kbx-it-pass # throwaway password for the test container only
T0=$(date +%s)

step() { STEP_START=$(date +%s); echo "[$1/$TOTAL] ⏳ $2 ..."; }
ok()   { echo "[$1/$TOTAL] ✅ $2  $(( $(date +%s) - STEP_START ))s"; }
cleanup() {
  podman rm -f "$NAME" >/dev/null 2>&1 || true
  rm -rf "$WORK"
}
trap cleanup EXIT

step 1 "build agent (version it)"
scripts/build-agent.sh it "$WORK/agent" | sed 's/^/    /'
ok 1 "build agent"

step 2 "check kind cluster $CTX"
if [ "$(podman inspect -f '{{.State.Running}}' "$NODE" 2>/dev/null)" != "true" ]; then
  echo "    node container $NODE is not running, starting it"
  podman start "$NODE" >/dev/null
fi
for i in $(seq 1 60); do
  if kubectl --context "$CTX" get --raw /readyz >/dev/null 2>&1; then break; fi
  [ "$i" = 60 ] && { echo "[2/$TOTAL] ❌ timed out waiting for the API server (120s)"; exit 1; }
  [ $((i % 5)) = 0 ] && echo "    waited $((i * 2))s"
  sleep 2
done
ok 2 "kind cluster ready"

# metrics-server and a small Prometheus, for the usage and metrics history tests;
# installed once, with a private helm repository config so the user's is not used
step 3 "metrics-server and prometheus in $CTX"
if ! helm --kube-context "$CTX" -n monitoring status prometheus >/dev/null 2>&1 || ! helm --kube-context "$CTX" -n kube-system status metrics-server >/dev/null 2>&1; then
  HELM_ENV=(HELM_REPOSITORY_CONFIG="$WORK/helm/repositories.yaml" HELM_REPOSITORY_CACHE="$WORK/helm/cache")
  mkdir -p "$WORK/helm" && printf 'apiVersion: ""\nrepositories: []\n' > "$WORK/helm/repositories.yaml"
  env "${HELM_ENV[@]}" helm upgrade --install metrics-server metrics-server --repo https://kubernetes-sigs.github.io/metrics-server/ \
    --kube-context "$CTX" -n kube-system --set 'args={--kubelet-insecure-tls}' --wait --timeout 5m | sed 's/^/    /' | tail -2
  env "${HELM_ENV[@]}" helm upgrade --install prometheus prometheus --repo https://prometheus-community.github.io/helm-charts \
    --kube-context "$CTX" -n monitoring --create-namespace \
    --set alertmanager.enabled=false --set prometheus-pushgateway.enabled=false \
    --set prometheus-node-exporter.enabled=false --set kube-state-metrics.enabled=false \
    --set server.persistentVolume.enabled=false --set server.global.scrape_interval=15s \
    --wait --timeout 8m | sed 's/^/    /' | tail -2
  echo "    waiting 2 minutes for metrics and samples"
  sleep 120
fi
ok 3 "metrics-server and prometheus ready"

step 4 "prepare sshd image"
if ! podman image exists "$IMAGE"; then
  podman build --build-arg APT_MIRROR="${APT_MIRROR:-}" -t "$IMAGE" test/integration/sshd 2>&1 | sed 's/^/    /'
fi
ok 4 "sshd image ready"

step 5 "build kbx (askpass client)"
scripts/build-gui.sh it "$WORK/kbx" | sed 's/^/    /'
ok 5 "build kbx"

step 6 "start sshd container (kind network, 127.0.0.1:$SSH_PORT)"
ssh-keygen -q -t ed25519 -N "" -f "$WORK/id" -C kbx-it
kind get kubeconfig --internal --name "$CLUSTER" > "$WORK/kubeconfig-internal"
kind get kubeconfig --name "$CLUSTER" > "$WORK/kubeconfig-host"
podman rm -f "$NAME" >/dev/null 2>&1 || true
podman run -d --name "$NAME" --network kind -p "127.0.0.1:$SSH_PORT:22" "$IMAGE" >/dev/null
podman cp "$WORK/id.pub" "$NAME:/root/.ssh/authorized_keys"
podman cp "$WORK/kubeconfig-internal" "$NAME:/root/.kube/config"
podman exec "$NAME" sh -c 'chown -R root:root /root/.ssh /root/.kube && chmod 600 /root/.ssh/authorized_keys /root/.kube/config'
# password login too, for the askpass test
podman exec "$NAME" sh -c "echo root:$SSH_PASSWORD | chpasswd && printf 'PermitRootLogin yes\nPasswordAuthentication yes\n' > /etc/ssh/sshd_config.d/kbx-it.conf && kill -HUP 1"
for i in $(seq 1 30); do
  ssh -F /dev/null -i "$WORK/id" -o IdentitiesOnly=yes -o UserKnownHostsFile="$WORK/known_hosts" \
    -o StrictHostKeyChecking=accept-new -o BatchMode=yes -p "$SSH_PORT" root@127.0.0.1 true 2>/dev/null && break
  [ "$i" = 30 ] && { echo "[5/$TOTAL] ❌ sshd not ready"; podman logs --tail 20 "$NAME"; exit 1; }
  sleep 1
done
ok 6 "sshd container ready"

step 7 "prepare token and CA for the kbx credential source"
kubectl --context "$CTX" -n default create token default --duration=1h > "$WORK/token"
kubectl --kubeconfig "$WORK/kubeconfig-internal" config view --raw --minify \
  -o jsonpath='{.clusters[0].cluster.certificate-authority-data}' | base64 -d > "$WORK/ca.crt"
SERVER_INTERNAL=$(kubectl --kubeconfig "$WORK/kubeconfig-internal" config view --minify -o jsonpath='{.clusters[0].cluster.server}')
ok 7 "token and CA ready (in-cluster address $SERVER_INTERNAL)"

step 8 "go test -tags integration"
KBX_IT_SSH_PORT=$SSH_PORT \
KBX_IT_SSH_PASSWORD="$SSH_PASSWORD" \
KBX_IT_KBX_BIN="$WORK/kbx" \
KBX_IT_SSH_KEY="$WORK/id" \
KBX_IT_KNOWN_HOSTS="$WORK/known_hosts" \
KBX_IT_AGENT_DIR="$WORK/agent" \
KBX_IT_REMOTE_CONTEXT="$CTX" \
KBX_IT_TOKEN_FILE="$WORK/token" \
KBX_IT_CA_FILE="$WORK/ca.crt" \
KBX_IT_SERVER_INTERNAL="$SERVER_INTERNAL" \
KBX_IT_HOST_KUBECONFIG="$WORK/kubeconfig-host" \
KBX_IT_HOST_CONTEXT="$CTX" \
  go test -tags integration -count=1 -v ./test/integration/ 2>&1 | sed 's/^/    /' && rc=0 || rc=$?
# with pipefail the pipeline fails when go test does; || keeps set -e from exiting before the summary
if [ "$rc" = 0 ]; then ok 8 "integration tests passed"; else echo "[8/$TOTAL] ❌ integration tests failed"; fi
echo "total $(( $(date +%s) - T0 ))s"
exit "$rc"
