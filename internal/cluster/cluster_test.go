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
	"strings"
	"sync/atomic"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/fqix/theseus/internal/model"
	"github.com/fqix/theseus/internal/store"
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

// Teleport filters lists of namespaced objects by the user's roles. It decodes
// kinds it does not know as unstructured and cannot send those as protobuf.
func TestDRAWithoutProtobuf(t *testing.T) {
	accepts := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		accept := r.Header.Get("Accept")
		accepts[r.URL.Path] = accept
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/api/v1/pods":
			fmt.Fprint(w, `{"kind":"PodList","apiVersion":"v1","items":[]}`)
		case strings.Contains(accept, "protobuf"):
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","code":500,"message":"object *unstructured.Unstructured does not implement the protobuf marshalling interface and cannot be encoded to a protobuf message"}`)
		default:
			fmt.Fprint(w, `{"kind":"ResourceClaimList","apiVersion":"resource.k8s.io/v1","items":[{"metadata":{"name":"gpu","namespace":"ml"}}]}`)
		}
	}))
	defer srv.Close()
	f := NewFactory(&store.Config{Connections: []model.Connection{{ID: "c1", Name: "x", Mode: model.ModeDirect, Cluster: &model.ClusterAccess{
		Server: srv.URL, Auth: model.AuthConfig{Type: model.AuthToken, TokenRef: "t1"},
	}}}}, Options{Secrets: memSecrets{"t1": []byte("tok")}})
	defer f.Close()
	cl, err := f.Get("c1")
	if err != nil {
		t.Fatal(err)
	}
	claims, err := cl.Kube.ResourceV1().ResourceClaims("").List(t.Context(), metav1.ListOptions{})
	if err != nil {
		t.Fatalf("list resourceclaims: %v", err)
	}
	if len(claims.Items) != 1 || claims.Items[0].Name != "gpu" {
		t.Fatalf("claims: %+v", claims.Items)
	}
	if _, err := cl.Kube.CoreV1().Pods("").List(t.Context(), metav1.ListOptions{}); err != nil {
		t.Fatal(err)
	}
	if a := accepts["/api/v1/pods"]; !strings.Contains(a, "protobuf") {
		t.Fatalf("other kinds should still be read as protobuf, got Accept %q", a)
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

// A connection saved with a mode this version does not know must not fall back
// to a direct one, which would send its credentials another way.
func TestUnknownMode(t *testing.T) {
	cfg := &store.Config{Connections: []model.Connection{{ID: "a", Mode: "ssh-remote", Cluster: &model.ClusterAccess{
		Server: "https://127.0.0.1:1", Auth: model.AuthConfig{Type: model.AuthToken, TokenRef: "t1"},
	}}}}
	_, err := NewFactory(cfg, Options{Secrets: memSecrets{"t1": []byte("tok")}}).Get("a")
	if err == nil || !strings.Contains(err.Error(), `unknown mode "ssh-remote"`) {
		t.Fatalf("want the mode refused, got %v", err)
	}
}
