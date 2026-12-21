package service

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/kubernetes/scheme"

	"github.com/fqix/theseus/internal/model"
	"github.com/fqix/theseus/internal/store"
)

// pendingNodeShell starts a node shell on a fake API server whose pod never
// runs, and returns once Theseus waits for it. deleted is set when the pod's
// deletion, which takes a moment, is done.
func pendingNodeShell(t *testing.T) (b *BrowseService, started <-chan error, deleted *atomic.Bool) {
	t.Helper()
	b, started, deleted, _ = pendingNodeShellWith(t, "")
	return b, started, deleted
}

// pendingNodeShellWith is pendingNodeShell with an image in the request; image
// is the one the pod was created with.
func pendingNodeShellWith(t *testing.T, req string) (b *BrowseService, started <-chan error, deleted *atomic.Bool, image *atomic.Value) {
	t.Helper()
	deleted, image = &atomic.Bool{}, &atomic.Value{}
	polled := make(chan struct{}, 1)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method {
		case http.MethodPost:
			body, _ := io.ReadAll(r.Body)
			// protobuf or JSON, as the client sent it
			if obj, _, err := scheme.Codecs.UniversalDeserializer().Decode(body, nil, nil); err == nil {
				if pod, ok := obj.(*corev1.Pod); ok && len(pod.Spec.Containers) > 0 {
					image.Store(pod.Spec.Containers[0].Image + " " + string(pod.Spec.Containers[0].ImagePullPolicy))
				}
			}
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
	go func() {
		errc <- b.StartNodeShell(ctx, "ns", NodeShellRequest{ConnID: "c1", Node: "n1", Op: "op", Image: req})
	}()
	select {
	case <-polled:
	case err := <-errc:
		t.Fatalf("the node shell ended early: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("the node shell pod was not created")
	}
	return b, errc, deleted, image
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

// A node shell runs the image asked for, else the first of the settings.
func TestNodeShellImage(t *testing.T) {
	b, _, _, image := pendingNodeShellWith(t, "ghcr.io/nicolaka/netshoot:latest")
	// IfNotPresent, also for latest: an image on the node is run without asking a registry that may limit pulls
	if got := image.Load(); got != "ghcr.io/nicolaka/netshoot:latest IfNotPresent" {
		t.Errorf("asked for netshoot, ran %v", got)
	}
	b.StopStream("ns")
	_, _, _, image = pendingNodeShellWith(t, "")
	if got := image.Load(); got != model.DefaultNodeShellImage+" IfNotPresent" {
		t.Errorf("default: ran %v", got)
	}
	b, _, _, _ = pendingNodeShellWith(t, "")
	if err := b.StartNodeShell(context.Background(), "x", NodeShellRequest{ConnID: "c1", Node: "n1", Image: "two words"}); err == nil || !strings.Contains(err.Error(), "invalid image") {
		t.Errorf("bad image: %v", err)
	}
}

// The settings keep a list of node shell images; the one image of older versions becomes its only entry.
func TestShellImagesSettings(t *testing.T) {
	if got := (model.AppSettings{}).ShellImages(); !slices.Equal(got, model.DefaultNodeShellImages) || got[0] != model.DefaultNodeShellImage {
		t.Errorf("none: %v", got)
	}
	if got := (model.AppSettings{NodeShellImage: "old:1"}).ShellImages(); !slices.Equal(got, []string{"old:1"}) {
		t.Errorf("older version: %v", got)
	}
	core, _ := newCore(t, nil)
	svc := NewAppService(core)
	if err := svc.SaveSettings(model.AppSettings{NodeShellImage: "old:1", NodeShellImages: []string{" a:1 ", "b:2", "a:1", ""}}); err != nil {
		t.Fatal(err)
	}
	v, err := svc.Settings()
	if err != nil || v.NodeShellImage != "" || !slices.Equal(v.ShellImages, []string{"a:1", "b:2"}) {
		t.Errorf("saved: %+v %v", v, err)
	}
	if err := svc.SaveSettings(model.AppSettings{NodeShellImages: []string{"two words"}}); err == nil || !strings.Contains(err.Error(), "invalid image") {
		t.Errorf("bad image: %v", err)
	}
}

// Saving the general settings keeps what other pages set: plugin approvals, the update check.
func TestSaveSettingsKeepsOthers(t *testing.T) {
	core, _ := newCore(t, nil)
	if err := core.update(func(cfg *store.Config) error {
		cfg.App.Plugins = map[string]model.PluginState{"p": {Enabled: true, Approved: "h"}}
		cfg.App.UpdateCheckOff = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := NewAppService(core).SaveSettings(model.AppSettings{NodeShellImages: []string{"a:1"}}); err != nil {
		t.Fatal(err)
	}
	cfg, _ := core.load()
	if cfg.App.Plugins["p"].Approved != "h" || !cfg.App.UpdateCheckOff || cfg.App.ShellImages()[0] != "a:1" {
		t.Errorf("after saving: %+v", cfg.App)
	}
}

// Saving the built-in images stores none, so that a later version's built-in list applies.
func TestSaveSettingsKeepsBuiltinImages(t *testing.T) {
	core, _ := newCore(t, nil)
	if err := NewAppService(core).SaveSettings(model.AppSettings{NodeShellImages: model.DefaultNodeShellImages}); err != nil {
		t.Fatal(err)
	}
	if cfg, _ := core.load(); cfg.App.NodeShellImages != nil {
		t.Errorf("stored %v", cfg.App.NodeShellImages)
	}
}
