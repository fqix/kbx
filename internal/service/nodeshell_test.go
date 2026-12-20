package service

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fqix/theseus/internal/model"
	"github.com/fqix/theseus/internal/store"
)

// pendingNodeShell starts a node shell on a fake API server whose pod never
// runs, and returns once Theseus waits for it. deleted is set when the pod's
// deletion, which takes a moment, is done.
func pendingNodeShell(t *testing.T) (b *BrowseService, started <-chan error, deleted *atomic.Bool) {
	t.Helper()
	deleted = &atomic.Bool{}
	polled := make(chan struct{}, 1)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method {
		case http.MethodPost:
			body, _ := io.ReadAll(r.Body)
			w.Header().Set("Content-Type", r.Header.Get("Content-Type"))
			w.WriteHeader(http.StatusCreated)
			w.Write(body)
		case http.MethodDelete:
			time.Sleep(300 * time.Millisecond)
			deleted.Store(true)
			w.Write([]byte(`{"kind":"Status","apiVersion":"v1","status":"Success"}`))
		default:
			w.Write([]byte(`{"kind":"Pod","apiVersion":"v1","metadata":{"name":"x"},"status":{"phase":"Pending"}}`))
			select {
			case polled <- struct{}{}:
			default:
			}
		}
	}))
	t.Cleanup(api.Close)
	core, st := newCore(t, func(o *Options) { o.Emit = func(string, any) {} })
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
	b = NewBrowseService(core)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	errc := make(chan error, 1)
	go func() { errc <- b.StartNodeShell(ctx, "ns", NodeShellRequest{ConnID: "c1", Node: "n1", Op: "op"}) }()
	select {
	case <-polled:
	case err := <-errc:
		t.Fatalf("the node shell ended early: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("the node shell pod was not created")
	}
	return b, errc, deleted
}

// Closing the terminal while its pod starts must not leave the pod behind.
func TestNodeShellStoppedWhileStarting(t *testing.T) {
	b, started, deleted := pendingNodeShell(t)
	defer b.ServiceShutdown()
	b.StopStream("ns")
	select {
	case err := <-started:
		if err == nil || !deleted.Load() {
			t.Fatalf("err = %v, pod deleted = %v", err, deleted.Load())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("StopStream did not stop the starting node shell")
	}
}

// Quitting deletes the pod before the process goes away.
func TestNodeShellShutdown(t *testing.T) {
	b, _, deleted := pendingNodeShell(t)
	if err := b.ServiceShutdown(); err != nil {
		t.Fatal(err)
	}
	if !deleted.Load() {
		t.Fatal("ServiceShutdown returned before the node shell pod was deleted")
	}
}
