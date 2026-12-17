//go:build integration

// Integration tests run after test/integration/run.sh has set up the environment:
// local ssh -> sshd container (on the kind network) -> kind cluster.
package integration

import (
	"context"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/fqix/kbx/internal/cluster"
	"github.com/fqix/kbx/internal/kubeimport"
	"github.com/fqix/kbx/internal/model"
	"github.com/fqix/kbx/internal/remote"
	"github.com/fqix/kbx/internal/store"
)

func env(t *testing.T, k string) string {
	t.Helper()
	v := os.Getenv(k)
	if v == "" {
		t.Skipf("%s is not set; run via test/integration/run.sh", k)
	}
	return v
}

type memSecrets map[model.SecretRef][]byte

func (m memSecrets) GetSecret(r model.SecretRef) ([]byte, error) { return m[r], nil }

func sshTarget(t *testing.T) *model.SSHTarget {
	port, _ := strconv.Atoi(env(t, "KBX_IT_SSH_PORT"))
	return &model.SSHTarget{
		Host: "root@127.0.0.1",
		Port: port,
		ExtraArgs: []string{
			"-F", "/dev/null", // ignore the user's ~/.ssh/config
			"-i", env(t, "KBX_IT_SSH_KEY"),
			"-o", "IdentitiesOnly=yes",
			"-o", "UserKnownHostsFile=" + env(t, "KBX_IT_KNOWN_HOSTS"),
			"-o", "StrictHostKeyChecking=yes",
		},
	}
}

func TestSSHRemote(t *testing.T) {
	dist, err := remote.LoadDist("it", "", env(t, "KBX_IT_AGENT_DIR"))
	if err != nil {
		t.Fatal(err)
	}
	token, _ := os.ReadFile(env(t, "KBX_IT_TOKEN_FILE"))
	ca, _ := os.ReadFile(env(t, "KBX_IT_CA_FILE"))
	target := sshTarget(t)
	cfg := &store.Config{Connections: []model.Connection{
		{ID: "rk", Name: "remote kubeconfig", Mode: model.ModeSSHRemote, SSH: target,
			Remote: &model.RemoteKube{CredSource: model.CredRemoteKubeconfig, Context: env(t, "KBX_IT_REMOTE_CONTEXT")}},
		{ID: "prod", Name: "production (read-only)", Mode: model.ModeSSHRemote, SSH: target, Production: true,
			Remote: &model.RemoteKube{CredSource: model.CredRemoteKubeconfig, Context: env(t, "KBX_IT_REMOTE_CONTEXT")}},
		{ID: "kb", Name: "kbx credentials", Mode: model.ModeSSHRemote, SSH: target,
			Remote: &model.RemoteKube{CredSource: model.CredKbx},
			Cluster: &model.ClusterAccess{Server: env(t, "KBX_IT_SERVER_INTERNAL"), CAData: ca,
				Auth: model.AuthConfig{Type: model.AuthToken, TokenRef: "tok"}}},
	}}
	var steps []string
	f := cluster.NewFactory(cfg, cluster.Options{
		Secrets:  memSecrets{"tok": []byte(strings.TrimSpace(string(token)))},
		Dist:     dist,
		Progress: func(_, s string) { steps = append(steps, s); t.Logf("progress: %s", s) },
	})
	defer f.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	// 1. Remote kubeconfig: list namespaces.
	rk, err := f.Get("rk")
	if err != nil {
		t.Fatal(err)
	}
	nsList, err := rk.Kube.CoreV1().Namespaces().List(ctx, metav1.ListOptions{})
	if err != nil {
		t.Fatalf("listing namespaces over ssh-remote failed: %v", err)
	}
	found := false
	for _, ns := range nsList.Items {
		found = found || ns.Name == "kube-system"
	}
	if !found {
		t.Fatalf("kube-system not listed among %d namespaces", len(nsList.Items))
	}
	t.Logf("OK: remote kubeconfig listed %d namespaces", len(nsList.Items))

	// 2. Production is read-only: the agent denies writes, reads still work.
	prod, err := f.Get("prod")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := prod.Kube.CoreV1().Namespaces().Get(ctx, "kube-system", metav1.GetOptions{}); err != nil {
		t.Fatalf("read on a read-only connection failed: %v", err)
	}
	_, err = prod.Kube.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "kbx-it-should-not-exist"}}, metav1.CreateOptions{})
	if !apierrors.IsForbidden(err) || !strings.Contains(err.Error(), "read-only connection") {
		t.Fatalf("the agent should deny writes on a read-only connection, got: %v", err)
	}
	t.Logf("OK: read-only connection denied the write: %v", err)

	// 3. kbx-held credentials: reach /version through the agent.
	kb, err := f.Get("kb")
	if err != nil {
		t.Fatal(err)
	}
	info, err := cluster.ServerVersion(ctx, kb)
	if err != nil {
		t.Fatalf("/version with kbx credentials failed: %v", err)
	}
	t.Logf("OK: kbx credentials reached the cluster through the agent, version %s", info.GitVersion)
	// The default SA may not list namespaces: expect an RBAC denial from the API server, not from the agent.
	_, err = kb.Kube.CoreV1().Namespaces().List(ctx, metav1.ListOptions{})
	if !apierrors.IsForbidden(err) || strings.Contains(err.Error(), "read-only connection") {
		t.Fatalf("want an RBAC denial from the API server, got: %v", err)
	}
	t.Logf("OK: token identity in effect (RBAC denial came from the API server)")

	// 4. All three connections share one session: it was started once.
	starts := 0
	for _, s := range steps {
		if strings.HasPrefix(s, "starting ssh session") {
			starts++
		}
	}
	if starts != 1 {
		t.Fatalf("want 1 session for one remote host, got %d", starts)
	}
}

func TestSSHRemoteListContexts(t *testing.T) {
	dist, err := remote.LoadDist("it", "", env(t, "KBX_IT_AGENT_DIR"))
	if err != nil {
		t.Fatal(err)
	}
	l := &remote.SSHLauncher{Target: *sshTarget(t)}
	infos, err := remote.ListContexts(context.Background(), l, dist, "", func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	want := env(t, "KBX_IT_REMOTE_CONTEXT")
	for _, i := range infos {
		if i.Name == want {
			t.Logf("OK: remote context: %+v", i)
			return
		}
	}
	t.Fatalf("%s not in the remote context list: %+v", want, infos)
}

func TestDirectImport(t *testing.T) {
	cands, err := kubeimport.ParseFile(env(t, "KBX_IT_HOST_KUBECONFIG"))
	if err != nil {
		t.Fatal(err)
	}
	var cand *kubeimport.Candidate
	for i := range cands {
		if cands[i].ContextName == env(t, "KBX_IT_HOST_CONTEXT") {
			cand = &cands[i]
		}
	}
	if cand == nil || cand.Unsupported != "" {
		t.Fatalf("no importable context found: %+v", cands)
	}
	secrets := memSecrets{"key": cand.Key, "tok": cand.Token}
	conn := cand.Connection
	conn.ID = "direct"
	conn.Cluster.Auth.KeyRef, conn.Cluster.Auth.TokenRef = "key", "tok"
	f := cluster.NewFactory(&store.Config{Connections: []model.Connection{conn}}, cluster.Options{Secrets: secrets})
	defer f.Close()
	cl, err := f.Get("direct")
	if err != nil {
		t.Fatal(err)
	}
	info, err := cluster.ServerVersion(context.Background(), cl)
	if err != nil {
		t.Fatalf("direct mode request failed: %v", err)
	}
	t.Logf("OK: direct mode (imported kubeconfig) reached the cluster, version %s", info.GitVersion)
}
