package service

import (
	"context"
	"encoding/base64"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/fqix/kbx/internal/model"
	"github.com/fqix/kbx/internal/store"
)

// TestLocalProxy runs a client built from the tool kubeconfig against a fake
// API server through the local proxy: the token gets in, the connection's
// credentials go out, and production connections only read.
func TestLocalProxy(t *testing.T) {
	var gotAuth []string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = append(gotAuth, r.Method+" "+r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusCreated)
			w.Write([]byte(`{"kind":"ConfigMap","apiVersion":"v1","metadata":{"name":"x","namespace":"default"}}`))
			return
		}
		w.Write([]byte(`{"kind":"Namespace","apiVersion":"v1","metadata":{"name":"default"}}`))
	}))
	defer api.Close()
	core, st := newCore(t, nil)
	ref := store.NewSecretRef()
	if err := st.PutSecret(ref, []byte("real-token")); err != nil {
		t.Fatal(err)
	}
	if err := core.update(func(cfg *store.Config) error {
		cfg.Connections = append(cfg.Connections, model.Connection{ID: "c1", Name: "fake", Mode: model.ModeDirect,
			Cluster: &model.ClusterAccess{Server: api.URL, Auth: model.AuthConfig{Type: "token", TokenRef: ref}}})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	core.opts.SecretsErr = nil
	b := NewBrowseService(core)
	defer b.ServiceShutdown()
	ctx := context.Background()
	path, err := b.toolKubeconfig(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	rc, err := clientcmd.BuildConfigFromFlags("", path)
	if err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(path); strings.Contains(string(raw), "real-token") {
		t.Fatal("the tool kubeconfig holds the real credentials")
	}
	kc := kubernetes.NewForConfigOrDie(rc)
	if _, err := kc.CoreV1().Namespaces().Get(ctx, "default", metav1.GetOptions{}); err != nil {
		t.Fatalf("get through the proxy: %v", err)
	}
	if len(gotAuth) != 1 || gotAuth[0] != "GET Bearer real-token" {
		t.Fatalf("the API server saw %v", gotAuth)
	}

	// a wrong token is refused before reaching the API server
	rc.BearerToken = "guess"
	if _, err := kubernetes.NewForConfigOrDie(rc).CoreV1().Namespaces().Get(ctx, "default", metav1.GetOptions{}); err == nil || len(gotAuth) != 1 {
		t.Fatalf("a wrong token got through: %v %v", err, gotAuth)
	}

	// production: reads pass, writes are refused by the proxy
	if err := core.update(func(cfg *store.Config) error {
		cfg.Connections[0].Production = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	rc.BearerToken = ""
	rc, _ = clientcmd.BuildConfigFromFlags("", path)
	kc = kubernetes.NewForConfigOrDie(rc)
	if _, err := kc.CoreV1().Namespaces().Get(ctx, "default", metav1.GetOptions{}); err != nil {
		t.Fatalf("read on production: %v", err)
	}
	_, err = kc.CoreV1().ConfigMaps("default").Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "x"}}, metav1.CreateOptions{})
	if err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Fatalf("write on production: %v", err)
	}
	if len(gotAuth) != 2 {
		t.Fatalf("the API server saw %v", gotAuth)
	}
}

// TestLocalTerminal opens the local terminal on a fake cluster: the shell
// runs in a pseudo-terminal with KUBECONFIG set to the tool kubeconfig.
func TestLocalTerminal(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{}`))
	}))
	defer api.Close()
	var mu sync.Mutex
	var out strings.Builder
	done := make(chan TermEvent, 1)
	core, st := newCore(t, func(o *Options) {
		o.Emit = func(_ string, data any) {
			e, ok := data.(TermEvent)
			if !ok {
				return
			}
			b, _ := base64.StdEncoding.DecodeString(e.Data)
			mu.Lock()
			out.Write(b)
			mu.Unlock()
			if e.Done {
				done <- e
			}
		}
	})
	ref := store.NewSecretRef()
	if err := st.PutSecret(ref, []byte("t")); err != nil {
		t.Fatal(err)
	}
	if err := core.update(func(cfg *store.Config) error {
		cfg.Connections = append(cfg.Connections, model.Connection{ID: "c1", Name: "fake", Mode: model.ModeDirect,
			Cluster: &model.ClusterAccess{Server: api.URL, Auth: model.AuthConfig{Type: "token", TokenRef: ref}}})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", "/bin/sh")
	b := NewBrowseService(core)
	defer b.ServiceShutdown()
	if err := b.StartLocalTerminal(context.Background(), "lt", "c1", 100, 30); err != nil {
		t.Fatal(err)
	}
	if err := b.ExecResize("lt", 120, 40); err != nil {
		t.Fatal(err)
	}
	if err := b.ExecInput("lt", "echo kc=$KUBECONFIG cols=$(tput cols 2>/dev/null || stty size); exit 3\n"); err != nil {
		t.Fatal(err)
	}
	select {
	case e := <-done:
		mu.Lock()
		got := out.String()
		mu.Unlock()
		if e.Code != 3 || !strings.Contains(got, ".kubeconfig") || !strings.Contains(got, "kbx: KUBECONFIG points at fake") {
			t.Fatalf("end %+v, output:\n%s", e, got)
		}
	case <-time.After(20 * time.Second):
		t.Fatalf("the shell did not exit; output:\n%s", out.String())
	}
}

// Requests of local tools share the connection's transport instead of each
// connecting to the API server anew.
func TestLocalProxyReusesConnections(t *testing.T) {
	var opened atomic.Int32
	api := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"kind":"Namespace","apiVersion":"v1","metadata":{"name":"default"}}`)
	}))
	api.Config.ConnState = func(_ net.Conn, st http.ConnState) {
		if st == http.StateNew {
			opened.Add(1)
		}
	}
	api.Start()
	defer api.Close()
	core, st := newCore(t, nil)
	ref := store.NewSecretRef()
	if err := st.PutSecret(ref, []byte("t")); err != nil {
		t.Fatal(err)
	}
	if err := core.update(func(cfg *store.Config) error {
		cfg.Connections = append(cfg.Connections, model.Connection{ID: "c1", Name: "fake", Mode: model.ModeDirect,
			Cluster: &model.ClusterAccess{Server: api.URL, Auth: model.AuthConfig{Type: "token", TokenRef: ref}}})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	b := NewBrowseService(core)
	defer b.ServiceShutdown()
	ctx := context.Background()
	path, err := b.toolKubeconfig(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	rc, err := clientcmd.BuildConfigFromFlags("", path)
	if err != nil {
		t.Fatal(err)
	}
	kc := kubernetes.NewForConfigOrDie(rc)
	for range 5 {
		if _, err := kc.CoreV1().Namespaces().Get(ctx, "default", metav1.GetOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	if n := opened.Load(); n != 1 {
		t.Fatalf("5 requests in a row opened %d connections to the API server, want 1", n)
	}
}
