package cluster

import (
	"context"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fqix/kbx/internal/model"
	"github.com/fqix/kbx/internal/remote"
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
		Auth:   model.AuthConfig{Type: model.AuthExec, Exec: &model.ExecConfig{Command: "kubelogin", APIVersion: "client.authentication.k8s.io/v1", InteractiveMode: "Always"}},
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
	cfg2.Connections[0].Name, cfg2.Connections[0].Production = "renamed", true
	f.Update(cfg2)
	if cl3, _ := f.Get("c1"); cl3 != cl {
		t.Fatal("a new name should not connect again: ssh may ask for a password")
	}
	access := *cfg.Connections[0].Cluster
	access.TLSServerName = "example.com"
	cfg2.Connections[0].Cluster = &access
	f.Update(cfg2)
	if cl3, _ := f.Get("c1"); cl3 == cl {
		t.Fatal("clients should be rebuilt after the cluster settings change")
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

func TestDisconnectDirect(t *testing.T) {
	var open atomic.Int32
	release := make(chan struct{})
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/hang" {
			w.(http.Flusher).Flush()
			select {
			case <-r.Context().Done():
			case <-release:
			}
			return
		}
		fmt.Fprint(w, `{"gitVersion":"v1.38.0"}`)
	}))
	srv.Config.ConnState = func(_ net.Conn, st http.ConnState) {
		switch st {
		case http.StateNew:
			open.Add(1)
		case http.StateClosed:
			open.Add(-1)
		}
	}
	srv.Start()
	defer srv.Close()
	defer close(release)
	f := NewFactory(&store.Config{Connections: []model.Connection{{ID: "c1", Name: "x", Mode: model.ModeDirect, Cluster: &model.ClusterAccess{
		Server: srv.URL, Auth: model.AuthConfig{Type: model.AuthToken, TokenRef: "t1"},
	}}}}, Options{Secrets: memSecrets{"t1": []byte("tok")}})
	defer f.Close()
	cl, err := f.Get("c1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ServerVersion(context.Background(), cl); err != nil {
		t.Fatal(err)
	}
	// one more connection, in the middle of a response
	stream, err := cl.Kube.Discovery().RESTClient().Get().AbsPath("/hang").Stream(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if open.Load() == 0 {
		t.Fatal("expected open connections")
	}

	f.Disconnect("c1")()
	if _, err := io.ReadAll(stream); err == nil {
		t.Error("a running response should be cut off")
	}
	for deadline := time.Now().Add(5 * time.Second); open.Load() > 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d connections still open", open.Load())
		}
	}
	if _, err := ServerVersion(context.Background(), cl); !errors.Is(err, errDisconnected) {
		t.Errorf("the old clients should not connect again: %v", err)
	}
	again, err := f.Get("c1")
	if err != nil || again == cl {
		t.Fatalf("want new clients: %v", err)
	}
	if _, err := ServerVersion(context.Background(), again); err != nil {
		t.Errorf("connecting again: %v", err)
	}
	f.Disconnect("unknown")()
}

// Connections on the same remote host share a session, which closes with the last one.
func TestDisconnectSharedSession(t *testing.T) {
	conn := func(id string) model.Connection {
		return model.Connection{ID: id, Name: id, Mode: model.ModeSSHRemote, SSH: &model.SSHTarget{Host: "h"}, Remote: &model.RemoteKube{CredSource: model.CredRemoteKubeconfig, Context: id}}
	}
	f := NewFactory(&store.Config{Connections: []model.Connection{conn("a"), conn("b")}}, Options{Secrets: memSecrets{}, Dist: &remote.Dist{}})
	a, err := f.Get("a")
	if err != nil {
		t.Fatal(err)
	}
	if b, err := f.Get("b"); err != nil || b.remote != a.remote {
		t.Fatalf("want one session for both: %v", err)
	}
	f.Disconnect("a")()
	if len(f.remotes) != 1 {
		t.Fatal("the session must stay while b uses it")
	}
	f.Disconnect("b")()
	if len(f.remotes) != 0 {
		t.Fatal("the session should go with its last connection")
	}
	if err := a.Warm(context.Background()); err == nil || !strings.Contains(err.Error(), "session was closed") {
		t.Fatalf("a closed session must not be opened again: %v", err)
	}
}
