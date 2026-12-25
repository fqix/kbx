#!/usr/bin/env bash
# Integration tests: local ssh -> sshd container in podman (on the kind network) -> kind cluster.
# Usage: test/integration/run.sh [kind cluster name, default k8s]
# Environment: APT_MIRROR (apt mirror for building the sshd image), SSH_PORT (default 22022)
set -euo pipefail
CLUSTER=${1:-k8s}
CTX="kind-$CLUSTER"
NODE="$CLUSTER-control-plane"
SSH_PORT=${SSH_PORT:-22022}
IMAGE=localhost/theseus-it-sshd:latest
NAME=theseus-it-sshd
cd "$(dirname "$0")/../.."
WORK=$(mktemp -d)
TOTAL=7
SSH_PASSWORD=theseus-it-pass # throwaway password for the test container only
T0=$(date +%s)

step() { STEP_START=$(date +%s); echo "[$1/$TOTAL] ⏳ $2 ..."; }
ok()   { echo "[$1/$TOTAL] ✅ $2  $(( $(date +%s) - STEP_START ))s"; }
cleanup() {
  podman rm -f "$NAME" >/dev/null 2>&1 || true
  rm -rf "$WORK"
}
trap cleanup EXIT

step 1 "check kind cluster $CTX"
if [ "$(podman inspect -f '{{.State.Running}}' "$NODE" 2>/dev/null)" != "true" ]; then
  echo "    node container $NODE is not running, starting it"
  podman start "$NODE" >/dev/null
fi
for i in $(seq 1 60); do
  if kubectl --context "$CTX" get --raw /readyz >/dev/null 2>&1; then break; fi
  [ "$i" = 60 ] && { echo "[1/$TOTAL] ❌ timed out waiting for the API server (120s)"; exit 1; }
  [ $((i % 5)) = 0 ] && echo "    waited $((i * 2))s"
  sleep 2
done
ok 1 "kind cluster ready"

# metrics-server and a small Prometheus, for the usage and metrics history tests;
# installed once, with a private helm repository config so the user's is not used
step 2 "metrics-server and prometheus in $CTX"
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
ok 2 "metrics-server and prometheus ready"

step 3 "prepare sshd image"
if ! podman image exists "$IMAGE"; then
  podman build --build-arg APT_MIRROR="${APT_MIRROR:-}" -t "$IMAGE" test/integration/sshd 2>&1 | sed 's/^/    /'
fi
ok 3 "sshd image ready"

step 4 "build Theseus (askpass client)"
scripts/build-gui.sh it "$WORK/theseus" | sed 's/^/    /'
ok 4 "build Theseus"

step 5 "start sshd container (kind network, 127.0.0.1:$SSH_PORT)"
ssh-keygen -q -t ed25519 -N "" -f "$WORK/id" -C theseus-it
SERVER_INTERNAL=$(kind get kubeconfig --internal --name "$CLUSTER" | sed -n 's/^ *server: //p')
kind get kubeconfig --name "$CLUSTER" > "$WORK/kubeconfig-host"
kind get kubeconfig --internal --name "$CLUSTER" > "$WORK/kubeconfig-internal"
podman rm -f "$NAME" >/dev/null 2>&1 || true
podman run -d --name "$NAME" --network kind -p "127.0.0.1:$SSH_PORT:22" "$IMAGE" >/dev/null
podman cp "$WORK/id.pub" "$NAME:/root/.ssh/authorized_keys"
podman exec "$NAME" sh -c 'chown -R root:root /root/.ssh && chmod 600 /root/.ssh/authorized_keys'
# kubectl and its kubeconfig, for ssh-kubectl connections
podman cp "$NODE:/usr/bin/kubectl" "$WORK/kubectl"
podman cp "$WORK/kubectl" "$NAME:/usr/bin/kubectl"
podman exec "$NAME" mkdir -p /root/.kube
podman cp "$WORK/kubeconfig-internal" "$NAME:/root/.kube/config"
# password login too, for the askpass test
podman exec "$NAME" sh -c "echo root:$SSH_PASSWORD | chpasswd && printf 'PermitRootLogin yes\nPasswordAuthentication yes\n' > /etc/ssh/sshd_config.d/theseus-it.conf && kill -HUP 1"
for i in $(seq 1 30); do
  ssh -F /dev/null -i "$WORK/id" -o IdentitiesOnly=yes -o UserKnownHostsFile="$WORK/known_hosts" \
    -o StrictHostKeyChecking=accept-new -o BatchMode=yes -p "$SSH_PORT" root@127.0.0.1 true 2>/dev/null && break
  [ "$i" = 30 ] && { echo "[5/$TOTAL] ❌ sshd not ready"; podman logs --tail 20 "$NAME"; exit 1; }
  sleep 1
done
ok 5 "sshd container ready"

step 6 "build theseus-relay and load it into $CTX"
RELAY_IMAGE=localhost/theseus-relay:it
scripts/build-relay.sh it "$RELAY_IMAGE" | sed 's/^/    /'
podman save -q "$RELAY_IMAGE" -o "$WORK/relay.tar"
KIND_EXPERIMENTAL_PROVIDER=podman kind load image-archive "$WORK/relay.tar" --name "$CLUSTER" 2>&1 | sed 's/^/    /'
ok 6 "theseus-relay loaded"

step 7 "go test -tags integration"
THESEUS_IT_RELAY_IMAGE="$RELAY_IMAGE" \
THESEUS_IT_NODE="$NODE" \
THESEUS_IT_SSH_PORT=$SSH_PORT \
THESEUS_IT_SSH_PASSWORD="$SSH_PASSWORD" \
THESEUS_IT_THESEUS_BIN="$WORK/theseus" \
THESEUS_IT_SSH_KEY="$WORK/id" \
THESEUS_IT_KNOWN_HOSTS="$WORK/known_hosts" \
THESEUS_IT_SERVER_INTERNAL="$SERVER_INTERNAL" \
THESEUS_IT_HOST_KUBECONFIG="$WORK/kubeconfig-host" \
THESEUS_IT_HOST_CONTEXT="$CTX" \
  go test -tags integration -count=1 -v ./test/integration/ 2>&1 | sed 's/^/    /' && rc=0 || rc=$?
# with pipefail the pipeline fails when go test does; || keeps set -e from exiting before the summary
if [ "$rc" = 0 ]; then ok 7 "integration tests passed"; else echo "[7/$TOTAL] ❌ integration tests failed"; fi
echo "total $(( $(date +%s) - T0 ))s"
exit "$rc"
