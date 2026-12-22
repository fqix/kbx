package service

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"k8s.io/client-go/tools/clientcmd"

	"github.com/fqix/theseus/internal/model"
	"github.com/fqix/theseus/internal/store"
)

func TestDisconnect(t *testing.T) {
	var watches atomic.Int32
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Query().Get("watch") != "":
			watches.Add(1)
			defer watches.Add(-1)
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		case r.URL.Path == "/api":
			w.Write([]byte(`{"kind":"APIVersions","versions":["v1"]}`))
		case r.URL.Path == "/apis":
			w.Write([]byte(`{"kind":"APIGroupList","apiVersion":"v1","groups":[]}`))
		case r.URL.Path == "/api/v1":
			w.Write([]byte(`{"kind":"APIResourceList","groupVersion":"v1","resources":[{"name":"pods","namespaced":true,"kind":"Pod","verbs":["get","list","watch"]}]}`))
		default:
			w.Write([]byte(`{"kind":"Pod","apiVersion":"v1","metadata":{"name":"p"},"status":{"phase":"Running"}}`))
		}
	}))
	defer api.Close()
	core, st := newCore(t, nil)
	ref := store.NewSecretRef()
	if err := st.PutSecret(ref, []byte("t")); err != nil {
		t.Fatal(err)
	}
	if err := core.update(func(cfg *store.Config) error {
		for _, id := range []string{"c1", "c2"} {
			cfg.Connections = append(cfg.Connections, model.Connection{ID: id, Name: id, Mode: model.ModeDirect,
				Cluster: &model.ClusterAccess{Server: api.URL, Auth: model.AuthConfig{Type: model.AuthToken, TokenRef: ref}}})
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	b := NewBrowseService(core)
	defer b.ServiceShutdown()
	var told []string
	b.onDisconnect = func(id string) { told = append(told, id) }
	ctx := context.Background()
	use := func(id string) (forward PortForwardView, kubeconfig string) {
		t.Helper()
		if err := b.Watch(ctx, "w-"+id, id, "pods", "", ""); err != nil {
			t.Fatal(err)
		}
		forward, err := b.StartPortForward(ctx, PortForwardRequest{ConnID: id, Namespace: "d", Kind: "Pod", Name: "p", Port: 80})
		if err != nil {
			t.Fatal(err)
		}
		if kubeconfig, err = b.toolKubeconfig(ctx, id); err != nil {
			t.Fatal(err)
		}
		return forward, kubeconfig
	}
	listening := func(addr string) bool {
		c, err := net.DialTimeout("tcp", addr, time.Second)
		if err == nil {
			c.Close()
		}
		return err == nil
	}
	f1, kc1 := use("c1")
	f2, kc2 := use("c2")
	rc, err := clientcmd.BuildConfigFromFlags("", kc1)
	if err != nil {
		t.Fatal(err)
	}
	proxy1 := strings.TrimPrefix(rc.Host, "https://")
	if !listening(proxy1) {
		t.Fatal("the local proxy should run")
	}

	if err := b.Disconnect(context.Background(), "c1"); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); watches.Load() != 1; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("want only c2's watch left, got %d", watches.Load())
		}
	}
	if listening(f1.Address) || listening(proxy1) {
		t.Error("the port forward and the local proxy should be gone")
	}
	if _, err := os.Stat(kc1); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the tools' kubeconfig should be removed: %v", err)
	}
	if fw := b.PortForwards(); len(fw) != 1 || fw[0].ID != f2.ID || !listening(f2.Address) {
		t.Errorf("c2 should keep its port forward: %+v", fw)
	}
	if _, err := os.Stat(kc2); err != nil {
		t.Errorf("c2 should keep its kubeconfig: %v", err)
	}
	if strings.Join(told, ",") != "c1" {
		t.Errorf("onDisconnect got %v", told)
	}
	// and it can be used again
	use("c1")
	if watches.Load() != 2 {
		t.Errorf("want both watches, got %d", watches.Load())
	}
}

// Disconnecting deletes a starting node shell's pod while the connection is still up.
func TestDisconnectNodeShell(t *testing.T) {
	b, started, deleted := pendingNodeShell(t)
	defer b.ServiceShutdown()
	if err := b.Disconnect(context.Background(), "c1"); err != nil {
		t.Fatal(err)
	}
	if !deleted.Load() {
		t.Fatal("Disconnect returned before the node shell pod was deleted")
	}
	if err := <-started; err == nil {
		t.Fatal("the node shell should have been stopped")
	}
}

// The disconnect command runs after a disconnect; its failure is reported.
func TestDisconnectCommand(t *testing.T) {
	core, _ := newCore(t, nil)
	file := filepath.Join(t.TempDir(), "ran")
	if err := core.update(func(cfg *store.Config) error {
		a, b := direct("a", model.AuthToken), direct("b", model.AuthToken)
		a.ID, a.DisconnectCommand = "a", "echo ran > "+file
		b.ID, b.DisconnectCommand = "b", "echo nope; exit 3"
		cfg.Connections = []model.Connection{a, b}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	b := NewBrowseService(core)
	defer b.ServiceShutdown()
	if err := b.Disconnect(context.Background(), "a"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(file); err != nil {
		t.Errorf("the command did not run: %v", err)
	}
	if err := b.Disconnect(context.Background(), "b"); err == nil || !strings.Contains(err.Error(), "nope") {
		t.Errorf("got %v", err)
	}
}
