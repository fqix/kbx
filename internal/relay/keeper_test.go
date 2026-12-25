package relay

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

type fakeCluster struct {
	mu       sync.Mutex
	made     []string
	failures int // of Restore
	changed  bool
}

func (f *fakeCluster) calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.made)
}

func (f *fakeCluster) Restore(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.made = append(f.made, "restore")
	if f.failures > 0 {
		f.failures--
		return errors.New("the API server is away")
	}
	if f.changed {
		return ErrChanged
	}
	return nil
}

func (f *fakeCluster) Repair(context.Context) (bool, error) { return false, nil }

func (f *fakeCluster) Remove(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.made = append(f.made, "remove")
	return nil
}

func TestKeep(t *testing.T) {
	const grace = 10 * time.Minute
	for name, tt := range map[string]struct {
		cluster *fakeCluster
		want    []string
	}{
		"restores":        {&fakeCluster{}, []string{"restore", "remove"}},
		"tries again":     {&fakeCluster{failures: 2}, []string{"restore", "restore", "restore", "remove"}},
		"changed by hand": {&fakeCluster{changed: true}, []string{"restore", "remove"}},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := NewRouter("")
				tun := &computer{done: make(chan struct{})}
				join(t, r, Claim{Ports: tcp(80)}, tun)
				ctx, cancel := context.WithCancel(t.Context())
				done := make(chan struct{})
				go func() { defer close(done); Keep(ctx, r, tt.cluster, grace) }()
				time.Sleep(time.Hour)
				synctest.Wait()
				if len(tt.cluster.calls()) > 0 {
					t.Fatalf("calls while connected: %v", tt.cluster.calls())
				}
				close(tun.done)
				time.Sleep(grace - 5*time.Second)
				synctest.Wait()
				if len(tt.cluster.calls()) > 0 {
					t.Fatalf("calls before the time of grace is over: %v", tt.cluster.calls())
				}
				time.Sleep(40 * time.Second)
				synctest.Wait()
				if got := slices.Compact(tt.cluster.calls()); !slices.Equal(got, slices.Compact(slices.Clone(tt.want))) {
					t.Errorf("calls %v, want %v", tt.cluster.calls(), tt.want)
				}
				if err := r.Join(Claim{Ports: tcp(80)}, tun); !errors.Is(err, errClosing) {
					t.Errorf("join while ending: %v", err)
				}
				cancel()
				<-done
				if n := len(tt.want) - 1; slices.Index(tt.cluster.calls(), "remove") != n {
					t.Errorf("calls %v, want %v", tt.cluster.calls(), tt.want)
				}
			})
		})
	}
}

// A pod that is deleted puts the Service back at once, whoever is connected.
func TestKeepStopped(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, cl := NewRouter(""), &fakeCluster{}
		tun := &computer{done: make(chan struct{})}
		join(t, r, Claim{Ports: tcp(80)}, tun)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		Keep(ctx, r, cl, time.Minute)
		if !slices.Equal(cl.calls(), []string{"restore"}) {
			t.Errorf("calls %v", cl.calls())
		}
		close(tun.done)
	})
}

func TestAPI(t *testing.T) {
	svc := `{"metadata":{"annotations":{"a":"b","theseus.fqix.io/original-selector":"{\"app\":\"order\"}"}},"spec":{"selector":{"theseus.fqix.io/relay":"order"}}}`
	var got []string
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = append(got, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization")+" "+string(b))
		switch r.Method {
		case "GET":
			_, _ = io.WriteString(w, svc)
		case "DELETE":
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"message":"not allowed"}`)
		}
	}))
	defer s.Close()
	a := &API{URL: s.URL, Dir: t.TempDir(), Service: "order", Owner: "order-theseus-relay"}
	_ = os.WriteFile(filepath.Join(a.Dir, "namespace"), []byte("shop"), 0o600)
	_ = os.WriteFile(filepath.Join(a.Dir, "token"), []byte("secret\n"), 0o600)
	a.namespace, a.client = "shop", s.Client()
	if err := a.Restore(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := a.Remove(t.Context()); err == nil || !strings.Contains(err.Error(), "not allowed") {
		t.Errorf("remove: %v", err)
	}
	if len(got) != 3 || !strings.HasPrefix(got[1], "PATCH /api/v1/namespaces/shop/services/order Bearer secret [") ||
		!strings.HasPrefix(got[2], "DELETE /api/v1/namespaces/shop/serviceaccounts/order-theseus-relay") {
		t.Errorf("requests %q", got)
	}
	got = nil
	if repaired, err := a.Repair(t.Context()); repaired || err != nil || len(got) != 1 {
		t.Errorf("repaired what was fine: %v %v %q", repaired, err, got)
	}
	svc = `{"spec":{"selector":{"app":"order","theseus.fqix.io/relay":"order"}}}`
	if repaired, err := a.Repair(t.Context()); !repaired || err != nil || !strings.HasSuffix(got[len(got)-1], `{"op":"replace","path":"/spec/selector","value":{"app":"order"}}]`) {
		t.Errorf("not repaired: %v %v %q", repaired, err, got)
	}
	svc = `{"spec":{"selector":{"app":"order","v":"2"}}}`
	if err := a.Restore(t.Context()); !errors.Is(err, ErrChanged) {
		t.Errorf("restore a changed service: %v", err)
	}
}

func TestRestorePatch(t *testing.T) {
	b, err := RestorePatch("order", Selector("order"), map[string]string{SelectorAnnotation: `{"app":"order"}`})
	if err != nil {
		t.Fatal(err)
	}
	var ops []map[string]any
	if err := json.Unmarshal(b, &ops); err != nil || len(ops) != 4 || ops[0]["op"] != "test" {
		t.Errorf("patch %s", b)
	}
	for _, a := range []string{"", "{}", "x"} {
		if _, err := RestorePatch("order", Selector("order"), map[string]string{SelectorAnnotation: a}); err == nil || errors.Is(err, ErrChanged) {
			t.Errorf("annotation %q: %v", a, err)
		}
	}
}
