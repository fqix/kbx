package service

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"

	"github.com/fqix/theseus/internal/model"
	"github.com/fqix/theseus/internal/store"
)

func TestInterceptRequest(t *testing.T) {
	ok := InterceptRequest{Service: "order", Kind: InterceptHeader, Header: DefaultRouteHeader, Value: "ann", Ports: []InterceptPort{{Port: 80, Local: 8080}}}
	for name, tt := range map[string]struct {
		change func(*InterceptRequest)
		want   string // in the error
	}{
		"fine": {func(*InterceptRequest) {}, ""},
		"all":  {func(r *InterceptRequest) { r.Kind, r.Header, r.Value = InterceptAll, "", "" }, ""},
		"tcp and udp": {func(r *InterceptRequest) {
			r.Kind, r.Header, r.Value, r.Ports = InterceptAll, "", "", []InterceptPort{{53, 53, false}, {53, 53, true}}
		}, ""},
		"udp by header":   {func(r *InterceptRequest) { r.Ports[0].UDP = true }, "not UDP"},
		"all with header": {func(r *InterceptRequest) { r.Kind = InterceptAll }, "only for requests"},
		"no value":        {func(r *InterceptRequest) { r.Value = "" }, "value of the header"},
		"bad value":       {func(r *InterceptRequest) { r.Value = "a,b" }, "value of the header"},
		"bad header":      {func(r *InterceptRequest) { r.Header = "a b" }, "not the name of a header"},
		"no ports":        {func(r *InterceptRequest) { r.Ports = nil }, "choose a port"},
		"port twice":      {func(r *InterceptRequest) { r.Ports = append(r.Ports, r.Ports[0]) }, "twice"},
		"bad port":        {func(r *InterceptRequest) { r.Ports[0].Local = 0 }, "between 1 and"},
		"kind":            {func(r *InterceptRequest) { r.Kind = "x" }, "unknown kind"},
		"preview name":    {func(r *InterceptRequest) { r.Kind, r.Header, r.Value, r.Service = InterceptPreview, "", "", "Mine" }, "cannot be the name"},
	} {
		r := ok
		r.Ports = append([]InterceptPort(nil), ok.Ports...)
		tt.change(&r)
		if err := r.check(); tt.want == "" && err != nil || tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestInterceptsAreRefused(t *testing.T) {
	ctx := context.Background()
	s, _, core := newDevService(t)
	r := InterceptRequest{ConnID: "c1", Namespace: "team-a", Service: "order", Kind: InterceptHeader, Header: "X", Value: "x", Ports: []InterceptPort{{Port: 80, Local: 8080}}}
	if _, err := s.StartIntercept(ctx, r); err == nil || !strings.Contains(err.Error(), "not allowed") {
		t.Errorf("before the user allowed it: %v", err)
	}
	if err := s.AllowIntercepts("c1", true); err != nil {
		t.Fatal(err)
	}
	if o, err := s.InterceptOptions("c1"); err != nil || !o.Allowed || o.User == "" || o.Image != model.RelayRepository+":latest" {
		t.Errorf("options %+v, %v", o, err)
	}
	if err := core.update(func(cfg *store.Config) error { cfg.Connections[0].Production = true; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := s.StartIntercept(ctx, r); err == nil {
		t.Error("started on production")
	}
	if _, err := s.PlanIntercept(ctx, "c1", "team-a", "order"); err == nil {
		t.Error("planned on production")
	}
	if _, err := s.TakenServices(ctx, "c1", ""); err == nil {
		t.Error("listed on production")
	}
	if err := s.RestoreService(ctx, "c1", "team-a", "order", true); err == nil {
		t.Error("restored on production")
	}
	if err := s.AllowIntercepts("c1", true); err == nil {
		t.Error("allowed on production")
	}
	if len(s.Intercepts()) != 0 {
		t.Errorf("left: %+v", s.Intercepts())
	}
}

func TestHeaderValue(t *testing.T) {
	for user, want := range map[string]string{"ann": "ann", "John Smith": "John-Smith", "Jörg": "J-rg", "a_b.c-1": "a_b.c-1"} {
		if got := headerValue(user); got != want {
			t.Errorf("%s: %s", user, got)
		}
	}
	for _, user := range []string{"", "张三"} {
		v := headerValue(user)
		if err := (InterceptRequest{Service: "order", Kind: InterceptHeader, Header: "X", Value: v, Ports: []InterceptPort{{Port: 1, Local: 1}}}).check(); err != nil || !strings.HasPrefix(v, "user-") {
			t.Errorf("%q: %q, %v", user, v, err)
		}
	}
}

func TestLocalPort(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	port := srv.Listener.Addr().(*net.TCPAddr).Port
	if p := localPort(t.Context(), port, false); p.State != LocalListening {
		t.Errorf("%+v", p)
	}
	srv.Close()
	if p := localPort(t.Context(), port, false); p.State != LocalFree || p.Process != "" {
		t.Errorf("closed: %+v", p)
	}
	pc, err := net.ListenPacket("udp4", ":0")
	if err != nil {
		t.Fatal(err)
	}
	port = pc.LocalAddr().(*net.UDPAddr).Port
	busy, free := LocalListening, LocalFree
	if runtime.GOOS == "windows" {
		busy, free = LocalUnknown, LocalUnknown
	}
	if p := localPort(t.Context(), port, true); p.State != busy {
		t.Errorf("udp: %+v", p)
	}
	pc.Close()
	if p := localPort(t.Context(), port, true); p.State != free {
		t.Errorf("udp closed: %+v", p)
	}
}

// The relay's image is ours or the one of the settings, with the tag of this
// version of Theseus unless it names one.
func TestRelayImage(t *testing.T) {
	for _, tc := range []struct{ version, set, want string }{
		{"dev", "", model.RelayRepository + ":latest"},
		{"1.2.3", "", model.RelayRepository + ":1.2.3"},
		{"1.2.3", model.RelayMirror, model.RelayMirror + ":1.2.3"},
		{"1.2.3-beta.1", "registry.example:5000/relay", "registry.example:5000/relay:1.2.3-beta.1"},
		{"dev", "registry.example:5000/relay", "registry.example:5000/relay:latest"},
		{"1.2.3", "registry.example:5000/relay:mine", "registry.example:5000/relay:mine"},
		{"1.2.3", "registry.example/relay@sha256:0123", "registry.example/relay@sha256:0123"},
	} {
		core, _ := newCore(t, func(o *Options) { o.Version = tc.version })
		app := NewAppService(core)
		if err := app.SaveSettings(model.AppSettings{RelayImage: " " + tc.set + " "}); err != nil {
			t.Fatal(err)
		}
		v, err := app.Settings()
		if err != nil || v.RelayImage != tc.set || v.RelayImageMirror != model.RelayMirror {
			t.Errorf("%s with %q: settings %+v, %v", tc.version, tc.set, v, err)
		}
		if tc.set == "" && v.DefaultRelayImage != tc.want {
			t.Errorf("%s: the default is %s, want %s", tc.version, v.DefaultRelayImage, tc.want)
		}
		if got := core.relayImage(v.AppSettings); got != tc.want {
			t.Errorf("%s with %q: %s, want %s", tc.version, tc.set, got, tc.want)
		}
	}
	core, _ := newCore(t, nil)
	if err := NewAppService(core).SaveSettings(model.AppSettings{RelayImage: "two words"}); err == nil || !strings.Contains(err.Error(), "invalid image") {
		t.Errorf("bad image: %v", err)
	}
}
