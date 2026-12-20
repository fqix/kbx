//go:build integration

// Integration tests run after test/integration/run.sh has set up the environment:
// local ssh -> sshd container (on the kind network) -> kind cluster.
package integration

import (
	"context"
	"os"
	"strconv"
	"testing"

	"github.com/fqix/theseus/internal/cluster"
	"github.com/fqix/theseus/internal/kubeimport"
	"github.com/fqix/theseus/internal/model"
	"github.com/fqix/theseus/internal/store"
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
	port, _ := strconv.Atoi(env(t, "THESEUS_IT_SSH_PORT"))
	return &model.SSHTarget{
		Host: "root@127.0.0.1",
		Port: port,
		ExtraArgs: []string{
			"-F", "/dev/null", // ignore the user's ~/.ssh/config
			"-i", env(t, "THESEUS_IT_SSH_KEY"),
			"-o", "IdentitiesOnly=yes",
			"-o", "UserKnownHostsFile=" + env(t, "THESEUS_IT_KNOWN_HOSTS"),
			"-o", "StrictHostKeyChecking=yes",
		},
	}
}

func TestDirectImport(t *testing.T) {
	cands, err := kubeimport.ParseFile(env(t, "THESEUS_IT_HOST_KUBECONFIG"))
	if err != nil {
		t.Fatal(err)
	}
	var cand *kubeimport.Candidate
	for i := range cands {
		if cands[i].ContextName == env(t, "THESEUS_IT_HOST_CONTEXT") {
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
