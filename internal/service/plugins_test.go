package service

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fqix/theseus/internal/plugin"
	"github.com/fqix/theseus/internal/secret"
	"github.com/fqix/theseus/internal/store"
)

func TestOnlyFields(t *testing.T) {
	obj := map[string]any{"metadata": map[string]any{"name": "a", "labels": map[string]any{"x": "y"}}, "spec": map[string]any{"list": []any{int64(1)}}, "status": "none"}
	for _, tc := range []struct {
		fields []string
		want   string
	}{
		{nil, `{"metadata":{"labels":{"x":"y"},"name":"a"},"spec":{"list":[1]},"status":"none"}`},
		{[]string{"metadata.name", "spec.list", "metadata.gone", "status.below", "spec.list.0"}, `{"metadata":{"name":"a"},"spec":{"list":[1]}}`},
		{[]string{"metadata", "metadata.name"}, `{"metadata":{"labels":{"x":"y"},"name":"a"}}`},
		{[]string{"", "."}, `{}`},
	} {
		if b, _ := json.Marshal(onlyFields(obj, tc.fields)); string(b) != tc.want {
			t.Errorf("%q: %s, want %s", tc.fields, b, tc.want)
		}
	}
}

func TestOfficialPlugins(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	dir := t.TempDir()
	release := func(version, plugin, write string) {
		t.Helper()
		for _, p := range []string{"darwin_amd64", "darwin_arm64", "linux_amd64", "linux_arm64", "windows_amd64", "windows_arm64"} {
			var b bytes.Buffer
			w := zip.NewWriter(&b)
			f, _ := w.Create("demo/theseus-plugin.json")
			_, _ = f.Write([]byte(`{"name": "demo", "version": "` + plugin + `", "command": ["./demo"], "permissions": {"read": ["pods"], "write": [` + write + `]}}`))
			_ = w.Close()
			if err := os.WriteFile(filepath.Join(dir, "theseus-plugin-demo_"+version+"_"+p+".zip"), b.Bytes(), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	srv := httptest.NewServer(http.FileServer(http.Dir(dir)))
	defer srv.Close()
	home, data := t.TempDir(), t.TempDir()
	c, _ := secret.NewCipher(bytes.Repeat([]byte{1}, secret.KeySize))
	// start is Theseus of a version, whose release has the archives in dir
	start := func(version string) *PluginService {
		t.Helper()
		core := NewCore(Options{Store: store.New(data, c), Home: home, Version: version})
		s := NewPluginService(core, NewBrowseService(core))
		t.Cleanup(func() { _ = s.ServiceShutdown() })
		s.indexURL, s.pub = srv.URL+"/"+plugin.IndexName, pub
		return s
	}
	publish := func(version string) {
		t.Helper()
		index, sig, err := plugin.BuildIndex(key, version, dir, srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		_ = os.WriteFile(filepath.Join(dir, plugin.IndexName), index, 0o644)
		_ = os.WriteFile(filepath.Join(dir, plugin.IndexName+plugin.IndexSignatureSuffix), sig, 0o644)
	}
	clear := func() {
		files, _ := filepath.Glob(filepath.Join(dir, "*.zip"))
		for _, f := range files {
			_ = os.Remove(f)
		}
	}
	offered := func(s *PluginService) string {
		t.Helper()
		l, err := s.Official(t.Context())
		if err != nil || len(l) != 1 {
			t.Fatalf("offered: %+v %v", l, err)
		}
		return l[0].Installed + " -> " + l[0].Version
	}
	state := func(s *PluginService) PluginView {
		t.Helper()
		l, err := s.List()
		if err != nil || len(l) != 1 {
			t.Fatalf("installed: %+v %v", l, err)
		}
		return l[0]
	}

	release("1.0.0", "0.1.0", "")
	publish("1.0.0")
	s := start("1.0.0")
	if got := offered(s); got != " -> 0.1.0" {
		t.Errorf("before the installation: %s", got)
	}
	if err := s.InstallOfficial(t.Context(), "demo"); err != nil {
		t.Fatal(err)
	}
	if p := state(s); p.Enabled || !p.NeedsApproval {
		t.Errorf("on before it was approved: %+v", p)
	}
	if err := s.Approve("demo"); err != nil {
		t.Fatal(err)
	}
	if err := s.InstallOfficial(t.Context(), "gone"); err == nil || !strings.Contains(err.Error(), "no plugin gone") {
		t.Errorf("a plugin that is not in the list: %v", err)
	}

	// the next version of Theseus: the same permissions stay approved, others do not
	clear()
	release("1.1.0", "0.2.0", "")
	publish("1.1.0")
	s = start("1.1.0")
	if got := offered(s); got != "0.1.0 -> 0.2.0" {
		t.Errorf("an update: %s", got)
	}
	if err := s.InstallOfficial(t.Context(), "demo"); err != nil {
		t.Fatal(err)
	}
	if p := state(s); !p.Enabled || p.Version != "0.2.0" {
		t.Errorf("after an update: %+v", p)
	}
	clear()
	release("1.2.0", "0.3.0", `"pods"`)
	publish("1.2.0")
	s = start("1.2.0")
	if err := s.InstallOfficial(t.Context(), "demo"); err != nil {
		t.Fatal(err)
	}
	if p := state(s); p.Enabled || !p.NeedsApproval {
		t.Errorf("an update that asks for more: %+v", p)
	}

	if l, err := start("dev").Official(t.Context()); err != nil || len(l) != 0 {
		t.Errorf("a development build: %+v %v", l, err)
	}
	if _, err := start("1.3.0").Official(t.Context()); err == nil {
		t.Error("took the list of another version")
	}
}
