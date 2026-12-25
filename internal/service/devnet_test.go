package service

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fqix/theseus/internal/devnet"
	"github.com/fqix/theseus/internal/model"
	"github.com/fqix/theseus/internal/store"
	"github.com/fqix/theseus/internal/tunctl"
)

// fakeTun is a theseus-tun that sets nothing up.
type fakeTun struct {
	version int
	mu      sync.Mutex
	cfg     *tunctl.Config // while there is a session
	ctl     net.Conn
	data    chan net.Conn // connections that Theseus took over
}

func (f *fakeTun) config() *tunctl.Config {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cfg
}

func newFakeTun(t *testing.T) (*fakeTun, string) {
	t.Helper()
	dir, err := os.MkdirTemp("", "tun")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	l, err := net.Listen("unix", filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	f := &fakeTun{version: tunctl.Version, data: make(chan net.Conn, 1)}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go f.handle(c)
		}
	}()
	return f, l.Addr().String()
}

func (f *fakeTun) handle(c net.Conn) {
	br := bufio.NewReader(c)
	var r tunctl.Request
	line, _ := br.ReadBytes('\n')
	_ = json.Unmarshal(line, &r)
	reply := json.NewEncoder(c)
	switch r.Op {
	case tunctl.OpStatus:
		_ = reply.Encode(tunctl.Reply{Version: f.version})
		c.Close()
	case tunctl.OpAccept:
		f.data <- c
	case tunctl.OpStart:
		f.mu.Lock()
		f.cfg, f.ctl = r.Config, c
		f.mu.Unlock()
		_ = reply.Encode(tunctl.Reply{Interface: "utun9", Skipped: []string{"com"}})
		_, _ = io.Copy(io.Discard, br)
		f.mu.Lock()
		f.cfg = nil
		f.mu.Unlock()
		c.Close()
	}
}

func newDevService(t *testing.T) (*DevService, *fakeTun, *Core) {
	t.Helper()
	return newDevServiceOn(t, newDevAPI(t))
}

// devAPI is a cluster that refuses to create pods.
type devAPI struct {
	url  string
	down atomic.Bool // it does not answer about pods any more
}

func newDevAPI(t *testing.T) *devAPI {
	t.Helper()
	fake := &devAPI{}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/pods") && (r.Method != http.MethodGet || fake.down.Load()) {
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"Forbidden","message":"no pods for you","code":403}`)
			return
		}
		switch r.URL.Path {
		case "/api/v1/namespaces":
			_, _ = io.WriteString(w, `{"kind":"NamespaceList","apiVersion":"v1","items":[{"metadata":{"name":"team-a"}},{"metadata":{"name":"dev"}}]}`)
		case "/api/v1/namespaces/team-a/services":
			_, _ = io.WriteString(w, `{"kind":"ServiceList","apiVersion":"v1","items":[{"metadata":{"name":"order","namespace":"team-a"},"spec":{"clusterIP":"10.96.0.1","ports":[{"port":80}]}}]}`)
		case "/api/v1/namespaces/team-a/pods":
			_, _ = io.WriteString(w, `{"kind":"PodList","apiVersion":"v1","items":[]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(api.Close)
	fake.url = api.URL
	return fake
}

func newDevServiceOn(t *testing.T, api *devAPI) (*DevService, *fakeTun, *Core) {
	t.Helper()
	core, st := newCore(t, nil)
	ref := store.NewSecretRef()
	if err := st.PutSecret(ref, []byte("t")); err != nil {
		t.Fatal(err)
	}
	if err := core.update(func(cfg *store.Config) error {
		cfg.Connections = []model.Connection{{ID: "c1", Name: "c1", Mode: model.ModeDirect,
			Cluster: &model.ClusterAccess{Server: api.url, Auth: model.AuthConfig{Type: model.AuthToken, TokenRef: ref}}}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	b := NewBrowseService(core)
	t.Cleanup(func() { _ = b.ServiceShutdown() })
	s := NewDevService(core, b)
	tun, socket := newFakeTun(t)
	s.supported, s.socket, s.check = true, socket, func(context.Context) error { return nil }
	return s, tun, core
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("timed out: " + what)
		}
	}
}

func TestDevNetwork(t *testing.T) {
	ctx := context.Background()
	s, tun, core := newDevService(t)
	var mu sync.Mutex
	var watched []string
	WatchDev(s, func() {
		id := SummarizeDev(s).Network
		mu.Lock()
		defer mu.Unlock()
		if len(watched) == 0 || watched[len(watched)-1] != id {
			watched = append(watched, id)
		}
	})
	o, err := s.Options(ctx, "c1")
	if err != nil || !slices.Equal(o.Namespaces, []string{"dev", "team-a"}) || !slices.Equal(o.Public, []string{"dev"}) || o.Settings.Namespace != "" {
		t.Fatalf("options: %+v %v", o, err)
	}
	d := DevNetwork{ConnID: "c1", Namespace: "team-a", Networks: []string{"10.244.0.0/16"}}
	if err := s.Start(ctx, d); err != nil {
		t.Fatal(err)
	}
	st := s.Status()
	if st.State != "on" || st.Service != "ready" || st.Interface != "utun9" || st.Settings.Namespace != "team-a" || !slices.Equal(st.Skipped, []string{"com"}) {
		t.Errorf("status: %+v", st)
	}
	cfg := tun.config()
	zones := []string{"cluster.local", "svc", "team-a"}
	if runtime.GOOS == "darwin" { // elsewhere, Search is for the names of Services
		zones = []string{"cluster.local", "order", "svc", "team-a"}
	}
	if cfg.CIDR != devnet.DefaultCIDR || len(cfg.Routes) != 1 || !slices.Equal(cfg.Zones, zones) || cfg.Search != "team-a.svc.cluster.local" {
		t.Errorf("config: %+v", cfg)
	}
	// queries and connections are answered here
	r := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return net.DialUDP("udp4", nil, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: cfg.DNSPort})
	}}
	ips, err := r.LookupNetIP(ctx, "ip4", "order.team-a.svc.cluster.local")
	if err != nil || len(ips) != 1 {
		t.Fatalf("%v %v", ips, err)
	}
	_ = json.NewEncoder(tun.ctl).Encode(tunctl.Reply{Open: &tunctl.Open{ID: "x", Dst: netip.AddrPortFrom(ips[0].Unmap(), 80)}})
	if b, _ := io.ReadAll(<-tun.data); len(b) != 0 {
		t.Errorf("got %q", b)
	}
	waitFor(t, "the failure", func() bool { return len(s.Status().Failures) == 1 })
	if f := s.Status().Failures[0]; f.Target != "order.team-a:80" || !strings.Contains(f.Error, "create the relay's pod: no pods for you") {
		t.Errorf("failure: %+v", f)
	}

	s.Stop()
	if st := s.Status(); st.State != "off" || st.Error != "" || tun.config() != nil {
		t.Errorf("after Stop: %+v", st)
	}
	if o, _ := s.Options(ctx, "c1"); o.Settings.Namespace != "team-a" || len(o.Settings.Networks) != 1 {
		t.Errorf("settings were not kept: %+v", o.Settings)
	}

	// disconnecting ends it, before it returns
	d.Networks = nil
	if err := s.Start(ctx, d); err != nil {
		t.Fatal(err)
	}
	if err := s.browse.Disconnect(ctx, "c1"); err != nil || tun.config() != nil {
		t.Errorf("after Disconnect: %+v %v", tun.config(), err)
	}

	// so does making the connection a production one
	if err := s.Start(ctx, d); err != nil {
		t.Fatal(err)
	}
	if err := core.update(func(cfg *store.Config) error { cfg.Connections[0].Production = true; return nil }); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the end of the session", func() bool { return s.Status().State == "off" })
	if st := s.Status(); !strings.Contains(st.Error, "production") || tun.config() != nil {
		t.Errorf("on production: %+v", st)
	}
	if err := s.Start(ctx, d); err == nil || !strings.Contains(err.Error(), "production") {
		t.Errorf("start on production: %v", err)
	}
	if _, err := s.Options(ctx, "c1"); err == nil {
		t.Error("options on production")
	}
	mu.Lock()
	defer mu.Unlock()
	if want := []string{"", "c1", "", "c1", "", "c1", ""}; !slices.Equal(watched, want) {
		t.Errorf("watched %q, want %q", watched, want)
	}
}

func TestDevNetworkFailures(t *testing.T) {
	ctx := context.Background()
	s, tun, _ := newDevService(t)
	d := DevNetwork{ConnID: "c1", Namespace: "team-a"}

	// nothing is left when the check fails
	s.check = func(context.Context) error { return errors.New("another VPN") }
	if err := s.Start(ctx, d); err == nil || err.Error() != "another VPN" {
		t.Errorf("got %v", err)
	}
	waitFor(t, "the clean-up", func() bool { return tun.config() == nil })
	if st := s.Status(); st.State != "off" {
		t.Errorf("status: %+v", st)
	}

	// Stop ends one that is starting
	started := make(chan struct{})
	s.check = func(ctx context.Context) error { close(started); <-ctx.Done(); return ctx.Err() }
	done := make(chan error, 1)
	go func() { done <- s.Start(ctx, d) }()
	<-started
	if st := s.Status(); st.State != "starting" {
		t.Errorf("status: %+v", st)
	}
	s.Stop()
	if err := <-done; err != nil {
		t.Errorf("stopping it is no error: %v", err)
	}
	if st := s.Status(); st.State != "off" || st.Error != "" {
		t.Errorf("status: %+v", st)
	}

	// the service ends
	s.check = func(context.Context) error { return nil }
	if err := s.Start(ctx, d); err != nil {
		t.Fatal(err)
	}
	tun.mu.Lock()
	tun.ctl.Close()
	tun.mu.Unlock()
	waitFor(t, "the end of the session", func() bool { return s.Status().State == "off" })
	if st := s.Status(); !strings.Contains(st.Error, "background service stopped") {
		t.Errorf("status: %+v", st)
	}

	for _, x := range []struct {
		d    DevNetwork
		want string
	}{
		{DevNetwork{ConnID: "c1"}, "choose a namespace"},
		{DevNetwork{ConnID: "c1", Namespace: "team-a", CIDR: "x"}, "not an IPv4 network"},
		{DevNetwork{ConnID: "c1", Namespace: "team-a", Networks: []string{"fd00::/64"}}, "not an IPv4 network"},
		{DevNetwork{ConnID: "c1", Namespace: "team-a", Networks: []string{"198.18.0.0/15"}}, "overlaps"},
		{DevNetwork{ConnID: "c1", Namespace: "team-a", Networks: []string{"127.0.0.0/16"}}, "Theseus needs 127.0.0.1"},
		{DevNetwork{ConnID: "nope", Namespace: "team-a"}, "not found"},
	} {
		if err := s.Start(ctx, x.d); err == nil || !strings.Contains(err.Error(), x.want) {
			t.Errorf("%+v: %v, want %s", x.d, err, x.want)
		}
	}
}

// Changing over to another cluster: two are never connected at once, and the
// old one stays when the new one cannot be reached.
func TestDevNetworkSwitch(t *testing.T) {
	ctx := context.Background()
	s, tun, core := newDevService(t)
	api := newDevAPI(t) // of the second cluster
	add := func(id, server string) {
		if err := core.update(func(cfg *store.Config) error {
			c := cfg.Connections[0]
			access := *c.Cluster
			access.Server = server
			c.ID, c.Name, c.Cluster = id, id, &access
			cfg.Connections = append(cfg.Connections, c)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	add("c2", api.url)
	add("gone", "http://127.0.0.1:1")
	first, second := DevNetwork{ConnID: "c1", Namespace: "team-a"}, DevNetwork{ConnID: "c2", Namespace: "team-a"}
	if err := s.Start(ctx, first); err != nil {
		t.Fatal(err)
	}
	before := tun.config()
	if err := s.Start(ctx, DevNetwork{ConnID: "gone", Namespace: "team-a"}); err == nil {
		t.Error("connected a cluster that does not answer")
	}
	if st := s.Status(); st.State != "on" || st.Settings.ConnID != "c1" || st.Next != nil || tun.config() != before {
		t.Errorf("after a cluster that does not answer: %+v", st)
	}

	if addrs := s.addrs; s.Start(ctx, DevNetwork{ConnID: "gone", Namespace: "team-a", CIDR: "198.18.0.0/16"}) == nil || s.addrs != addrs {
		t.Error("the addresses that programs may have kept are given out again")
	}

	// the new cluster is in a network that the old one has taken over
	s.cur.routes = append(s.cur.routes, netip.MustParsePrefix("127.0.0.0/8"))
	if err := s.Start(ctx, DevNetwork{ConnID: "gone", Namespace: "team-a"}); err == nil || s.Status().State != "off" {
		t.Errorf("not out of the way: %v, %+v", err, s.Status())
	}
	if err := s.Start(ctx, first); err != nil {
		t.Fatal(err)
	}

	if err := s.Start(ctx, second); err != nil {
		t.Fatal(err)
	}
	if st := s.Status(); st.State != "on" || st.Settings.ConnID != "c2" || len(st.Left) != 0 {
		t.Errorf("changed over: %+v", st)
	}

	// a relay pod that cannot be deleted
	need := func() {
		c := s.cur.access
		a, b := net.Pipe()
		defer a.Close()
		_ = c.Carry(ctx, "udp", "x:53", b)
	}
	need()
	if st := s.Status(); st.Relay.State != "failed" || !strings.Contains(st.Relay.Error, "no pods for you") {
		t.Errorf("relay: %+v", st.Relay)
	}
	api.down.Store(true)
	if err := s.Start(ctx, first); err == nil || !strings.Contains(err.Error(), "not everything was cleaned up") {
		t.Errorf("changed over although a pod is left: %v", err)
	}
	if st := s.Status(); st.State != "off" || len(st.Left) != 1 || st.Left[0].ConnID != "c2" || tun.config() != nil {
		t.Errorf("after that: %+v", st)
	}
	if err := s.CleanUp(ctx); err == nil || len(s.Status().Left) != 1 {
		t.Errorf("cleaned up: %v", err)
	}
	// the user knows now, and may go on
	if err := s.Start(ctx, first); err != nil {
		t.Error(err)
	}
	if st := s.Status(); st.State != "on" || st.Settings.ConnID != "c1" || len(st.Left) != 1 {
		t.Errorf("again: %+v", st)
	}
	api.down.Store(false)
	if err := s.CleanUp(ctx); err != nil || len(s.Status().Left) != 0 || s.Status().State != "on" {
		t.Errorf("clean up: %v, %+v", err, s.Status())
	}
}

// Users who may not list namespaces type the name of theirs.
func TestDevOptionsForbidden(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"Forbidden","code":403}`)
	}))
	defer api.Close()
	s, _, core := newDevService(t)
	if err := core.update(func(cfg *store.Config) error { cfg.Connections[0].Cluster.Server = api.URL; return nil }); err != nil {
		t.Fatal(err)
	}
	if o, err := s.Options(context.Background(), "c1"); err != nil || len(o.Namespaces) != 0 {
		t.Errorf("%+v %v", o, err)
	}
}

func TestDevHosts(t *testing.T) {
	ctx := context.Background()
	networks := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/16")}
	for _, x := range []struct {
		c    model.Connection
		want string // the hosts, or the error
	}{
		{model.Connection{Mode: model.ModeDirect, Cluster: &model.ClusterAccess{Server: "https://10.1.0.1:6443"}}, "10.1.0.1"},
		{model.Connection{Mode: model.ModeDirect, Cluster: &model.ClusterAccess{Server: "https://10.0.1.1:6443"}}, "needs 10.0.1.1"},
		{model.Connection{Mode: model.ModeDirect, Cluster: &model.ClusterAccess{Server: "https://10.1.0.1:6443", ProxyURL: "socks5://10.0.1.2:1080"}}, "needs 10.0.1.2"},
		// the tunnel's end is reached from the SSH host
		{model.Connection{Mode: model.ModeSSHTunnel, SSH: &model.SSHTarget{Host: "me@10.1.0.5"}, Cluster: &model.ClusterAccess{Server: "https://10.0.1.1:6443"}}, "10.1.0.5"},
		{model.Connection{Mode: model.ModeSSHTunnel, SSH: &model.SSHTarget{Host: "me@10.0.1.5"}, Cluster: &model.ClusterAccess{Server: "https://10.1.0.1:6443"}}, "needs 10.0.1.5"},
	} {
		h, err := devHosts(ctx, &x.c, networks)
		if err == nil && strings.Join(h, " ") != x.want || err != nil && !strings.Contains(err.Error(), x.want) {
			t.Errorf("%v %v, want %s", h, err, x.want)
		}
	}
}

func TestDevServiceState(t *testing.T) {
	s, tun, core := newDevService(t)
	bundle := t.TempDir()
	core.opts.BundleDir = bundle
	socket := s.socket
	s.socket = filepath.Join(bundle, "none")
	if st := s.Status(); st.Service != "unavailable" {
		t.Errorf("without the program: %s", st.Service)
	}
	if err := s.InstallService(context.Background()); err == nil {
		t.Error("installed nothing")
	}
	program := filepath.Join(bundle, exeName("theseus-tun"))
	if err := os.WriteFile(program, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	if st := s.Status(); st.Service != "missing" {
		t.Errorf("not installed: %s", st.Service)
	}
	s.socket, tun.version = socket, tunctl.Version+1
	if st := s.Status(); st.Service != "outdated" {
		t.Errorf("another version: %s", st.Service)
	}
	if err := s.Start(context.Background(), DevNetwork{ConnID: "c1", Namespace: "team-a"}); err == nil || !strings.Contains(err.Error(), "update it first") {
		t.Errorf("start with another version: %v", err)
	}
	var ran []string
	s.elevate = func(_ context.Context, p string, args ...string) error {
		ran = append([]string{p}, args...)
		return nil
	}
	if err := s.InstallService(context.Background()); err != nil || len(ran) != 4 || ran[0] != program || ran[1] != "install" || ran[2] != "--uid" {
		t.Errorf("install ran %q: %v", ran, err)
	}
	// a network stays connected if the user cancels, and ends without a complaint if not
	tun.version = tunctl.Version
	if err := s.Start(context.Background(), DevNetwork{ConnID: "c1", Namespace: "team-a"}); err != nil {
		t.Fatal(err)
	}
	elevate := s.elevate
	s.elevate = func(context.Context, string, ...string) error { return errors.New("cancelled") }
	if err := s.UninstallService(context.Background()); err == nil || s.Status().State != "on" {
		t.Errorf("cancelled: %v, %+v", err, s.Status())
	}
	s.elevate = func(ctx context.Context, p string, args ...string) error {
		tun.mu.Lock()
		tun.ctl.Close()
		tun.mu.Unlock()
		return elevate(ctx, p, args...)
	}
	if err := s.UninstallService(context.Background()); err != nil || s.Status().State != "off" || s.Status().Error != "" {
		t.Errorf("uninstalled while connected: %v, %+v", err, s.Status())
	}
	if err := s.UninstallService(context.Background()); err != nil || !slices.Equal(ran, []string{program, "uninstall"}) {
		t.Errorf("uninstall ran %q: %v", ran, err)
	}
}
