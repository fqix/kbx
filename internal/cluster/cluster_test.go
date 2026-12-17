package cluster

import (
	"context"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/fqix/kbx/internal/model"
	"github.com/fqix/kbx/internal/store"
)

type memSecrets map[model.SecretRef][]byte

func (m memSecrets) GetSecret(r model.SecretRef) ([]byte, error) {
	v, ok := m[r]
	if !ok {
		return nil, fmt.Errorf("no secret %s", r)
	}
	return v, nil
}

func TestDirectConfigProxy(t *testing.T) {
	sec := memSecrets{"t1": []byte("tok")}
	base := model.Connection{Name: "x", Mode: model.ModeDirect, Cluster: &model.ClusterAccess{
		Server: "https://k8s.example:6443",
		Auth:   model.AuthConfig{Type: model.AuthToken, TokenRef: "t1"},
	}}
	t.Setenv("HTTPS_PROXY", "http://env-proxy:3128")
	req, _ := http.NewRequest("GET", "https://k8s.example:6443/version", nil)

	rc, err := DirectConfig(&base, sec, false)
	if err != nil {
		t.Fatal(err)
	}
	if u, _ := rc.Proxy(req); u != nil {
		t.Fatalf("the environment proxy should not be used by default, got %v", u)
	}
	if rc.BearerToken != "tok" {
		t.Fatal("token not set")
	}

	withURL := base
	a := *base.Cluster
	a.ProxyURL = "socks5://127.0.0.1:1080"
	withURL.Cluster = &a
	rc, _ = DirectConfig(&withURL, sec, false)
	if u, _ := rc.Proxy(req); u == nil || u.String() != "socks5://127.0.0.1:1080" {
		t.Fatalf("should use proxy-url, got %v", u)
	}

	withEnv := base
	b := *base.Cluster
	b.UseEnvProxy = true
	withEnv.Cluster = &b
	rc, _ = DirectConfig(&withEnv, sec, false)
	if u, _ := rc.Proxy(req); u == nil || u.Host != "env-proxy:3128" {
		t.Fatalf("with UseEnvProxy the environment proxy should be used, got %v", u)
	}
}

func TestExecInteractiveMode(t *testing.T) {
	c := model.Connection{Name: "x", Mode: model.ModeDirect, Cluster: &model.ClusterAccess{
		Server: "https://a",
		Auth:   model.AuthConfig{Type: model.AuthExec, Exec: &model.ExecConfig{Command: "tsh", APIVersion: "client.authentication.k8s.io/v1", InteractiveMode: "Always"}},
	}}
	rc, _ := DirectConfig(&c, nil, false)
	if rc.ExecProvider.InteractiveMode != "Never" {
		t.Fatalf("non-interactive mode should force Never, got %s", rc.ExecProvider.InteractiveMode)
	}
	rc, _ = DirectConfig(&c, nil, true)
	if rc.ExecProvider.InteractiveMode != "Always" {
		t.Fatalf("interactive mode should keep the configured value, got %s", rc.ExecProvider.InteractiveMode)
	}
}

func TestRemoteContext(t *testing.T) {
	sec := memSecrets{"t1": []byte("tok")}
	c := model.Connection{ID: "c1", Name: "x", Mode: model.ModeSSHRemote, Production: true,
		Remote: &model.RemoteKube{CredSource: model.CredRemoteKubeconfig, Context: "prod"}}
	cc, err := RemoteContext(&c, sec, false)
	if err != nil || cc.Context != "prod" || !cc.ReadOnly {
		t.Fatalf("production connections should be read-only: %+v %v", cc, err)
	}
	c.Production = false
	c.Remote.CredSource = model.CredKbx
	c.Cluster = &model.ClusterAccess{Server: "https://a", Auth: model.AuthConfig{Type: model.AuthToken, TokenRef: "t1"}}
	cc, err = RemoteContext(&c, sec, false)
	if err != nil || cc.Token != "tok" || cc.ReadOnly {
		t.Fatalf("kbx credentials should be passed to the agent: %+v %v", cc, err)
	}
	c.Cluster.Auth = model.AuthConfig{Type: model.AuthExec, Exec: &model.ExecConfig{Command: "x"}}
	if _, err := RemoteContext(&c, sec, false); err == nil {
		t.Fatal("kbx-held credentials in remote modes should not support exec plugins")
	}
}

func TestFactoryDirect(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		fmt.Fprint(w, `{"major":"1","minor":"38","gitVersion":"v1.38.0"}`)
	}))
	defer srv.Close()
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1") // requests fail if the environment proxy is used by mistake
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	cfg := &store.Config{Connections: []model.Connection{{ID: "c1", Name: "x", Mode: model.ModeDirect, Cluster: &model.ClusterAccess{
		Server: srv.URL, CAData: ca, Auth: model.AuthConfig{Type: model.AuthToken, TokenRef: "t1"},
	}}}}
	f := NewFactory(cfg, Options{Secrets: memSecrets{"t1": []byte("tok")}})
	defer f.Close()
	cl, err := f.Get("c1")
	if err != nil {
		t.Fatal(err)
	}
	info, err := ServerVersion(context.Background(), cl)
	if err != nil || info.GitVersion != "v1.38.0" {
		t.Fatalf("version request failed: %+v %v", info, err)
	}
	if cl2, _ := f.Get("c1"); cl2 != cl {
		t.Fatal("clients should be reused while the config is unchanged")
	}
	cfg2 := &store.Config{Connections: []model.Connection{cfg.Connections[0]}}
	cfg2.Connections[0].Name = "renamed"
	f.Update(cfg2)
	if cl3, _ := f.Get("c1"); cl3 == cl {
		t.Fatal("clients should be rebuilt after the config changes")
	}
	f.Update(&store.Config{})
	if len(f.clients) != 0 {
		t.Fatal("connections removed from the config should be evicted")
	}
	if _, err := f.Get("nope"); err == nil {
		t.Fatal("a missing connection should be an error")
	}
}

func TestRemoteRestConfig(t *testing.T) {
	rc := RemoteRestConfig("c1", http.DefaultTransport)
	u, _ := url.Parse(rc.Host)
	if !strings.HasSuffix(u.Path, "/k8s/c1") {
		t.Fatalf("wrong path prefix: %s", rc.Host)
	}
}
