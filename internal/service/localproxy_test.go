package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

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
