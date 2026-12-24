package plugin

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/fqix/theseus/internal/update"
)

type zipFile struct {
	name string
	data []byte
	mode fs.FileMode
}

func writeZip(t *testing.T, file string, files ...zipFile) {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for _, f := range files {
		h := &zip.FileHeader{Name: f.name, Method: zip.Deflate}
		h.SetMode(f.mode)
		fw, err := w.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = fw.Write(f.data)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func manifestOf(name, version string) []byte {
	return []byte(`{"name": "` + name + `", "version": "` + version + `", "description": "For tests.", "command": ["./x"]}`)
}

// releaseOf writes the archives of a release: a folder zipped for every platform.
func releaseOf(t *testing.T, version, name string, files ...zipFile) string {
	t.Helper()
	dir := t.TempDir()
	for _, p := range []string{"darwin_amd64", "darwin_arm64", "linux_amd64", "linux_arm64", "windows_amd64", "windows_arm64"} {
		writeZip(t, filepath.Join(dir, "theseus-plugin-"+name+"_"+version+"_"+p+".zip"), files...)
	}
	return dir
}

func TestIndex(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	ctx := context.Background()
	src := buildExample(t)
	entries, _ := os.ReadDir(src)
	var files []zipFile
	for _, e := range entries {
		b, _ := os.ReadFile(filepath.Join(src, e.Name()))
		info, _ := e.Info()
		files = append(files, zipFile{"deployment-info/" + e.Name(), b, info.Mode()})
	}
	dir := releaseOf(t, "1.2.0", "deployment-info", files...)
	srv := httptest.NewServer(http.FileServer(http.Dir(dir)))
	defer srv.Close()

	index, sig, err := BuildIndex(key, "1.2.0", dir, srv.URL+"/")
	if err != nil {
		t.Fatal(err)
	}
	publish := func(index, sig []byte) {
		t.Helper()
		for name, b := range map[string][]byte{IndexName: index, IndexName + IndexSignatureSuffix: sig} {
			if err := os.WriteFile(filepath.Join(dir, name), b, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	publish(index, sig)
	idx, err := FetchIndex(ctx, srv.Client(), srv.URL+"/"+IndexName, "1.2.0", pub)
	if err != nil || len(idx.Plugins) != 1 || len(idx.Plugins[0].Archives) != 6 || idx.Plugins[0].Description == "" {
		t.Fatalf("index: %+v %v", idx, err)
	}

	// installed while the old version runs, and an open page keeps calling it
	h := NewHost(filepath.Join(t.TempDir(), "plugins"), &fakeAPI{}, "test", nil)
	defer h.Close()
	e := idx.Plugins[0]
	m, err := h.InstallFromIndex(ctx, srv.Client(), e, runtime.GOOS, runtime.GOARCH)
	if err != nil || m.Name != "deployment-info" {
		t.Fatalf("install: %+v %v", m, err)
	}
	if _, err := h.start(m); err != nil {
		t.Fatalf("the installed plugin does not start: %v", err)
	}
	old := h.procs[m.Name]
	if _, err := h.InstallFromIndex(ctx, srv.Client(), e, runtime.GOOS, runtime.GOARCH); err != nil {
		t.Fatalf("install over the running one: %v", err)
	}
	select {
	case <-old.exited:
	default:
		t.Error("the old version still runs")
	}
	if left, _ := os.ReadDir(h.Dir()); len(left) != 1 {
		t.Errorf("left behind: %v", left)
	}

	if _, err := h.InstallFromIndex(ctx, srv.Client(), e, "plan9", "amd64"); err == nil || !strings.Contains(err.Error(), "not available for plan9") {
		t.Errorf("another platform: %v", err)
	}
	other := e
	other.Version = "9.9.9"
	if _, err := h.InstallFromIndex(ctx, srv.Client(), other, runtime.GOOS, runtime.GOARCH); err == nil || !strings.Contains(err.Error(), "not 9.9.9") {
		t.Errorf("another version than listed: %v", err)
	}
	a, _ := e.For(runtime.GOOS, runtime.GOARCH)
	if err := os.WriteFile(filepath.Join(dir, a.URL[strings.LastIndex(a.URL, "/"):]), []byte("forged"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := h.InstallFromIndex(ctx, srv.Client(), e, runtime.GOOS, runtime.GOARCH); err == nil || !strings.Contains(err.Error(), "signed digest") {
		t.Errorf("a forged archive: %v", err)
	}
	if ms, _ := h.Installed(); ms["deployment-info"].Name == "" {
		t.Error("a refused archive removed the installed plugin")
	}

	refused := func(name, want string, index, sig []byte, version string, pub ed25519.PublicKey) {
		t.Helper()
		publish(index, sig)
		if _, err := FetchIndex(ctx, srv.Client(), srv.URL+"/"+IndexName, version, pub); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", name, err, want)
		}
	}
	otherPub, _, _ := ed25519.GenerateKey(rand.Reader)
	refused("changed", "signature", bytes.Replace(index, []byte("0.1.0"), []byte("0.1.1"), 1), sig, "1.2.0", pub)
	refused("no signature", "signature", index, nil, "1.2.0", pub)
	refused("another key", "signature", index, sig, "1.2.0", otherPub)
	refused("another version", "is for Theseus 1.2.0", index, sig, "1.3.0", pub)
	refused("no key", "no key", index, sig, "1.2.0", nil)
	var newer Index
	_ = json.Unmarshal(index, &newer)
	newer.SchemaVersion = 2
	b, _ := json.Marshal(newer)
	_, s, _, _ := update.Sign(key, bytes.NewReader(b))
	refused("another schema", "schema 2", b, []byte(s), "1.2.0", pub)
	if err := os.Remove(filepath.Join(dir, IndexName)); err != nil {
		t.Fatal(err)
	}
	if _, err := FetchIndex(ctx, srv.Client(), srv.URL+"/"+IndexName, "1.2.0", pub); err == nil || !strings.Contains(err.Error(), "404") {
		t.Errorf("no index: %v", err)
	}
}

func TestBuildIndexRefuses(t *testing.T) {
	_, key, _ := ed25519.GenerateKey(rand.Reader)
	good := zipFile{"x/" + ManifestFile, manifestOf("x", "0.1.0"), 0o644}
	short := releaseOf(t, "1.0.0", "x", good)
	if err := os.Remove(filepath.Join(short, "theseus-plugin-x_1.0.0_linux_arm64.zip")); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, dir, want string }{
		{"no archives", t.TempDir(), "no plugin archives"},
		{"a platform is missing", short, "5 archives"},
		{"another release's archive", releaseOf(t, "0.9.0", "x", good), "not of version 1.0.0"},
		{"another plugin in it", releaseOf(t, "1.0.0", "x", zipFile{"x/" + ManifestFile, manifestOf("y", "0.1.0"), 0o644}), "holds plugin y"},
		{"no manifest", releaseOf(t, "1.0.0", "x", zipFile{"x/a", nil, 0o644}), ManifestFile},
	} {
		if _, _, err := BuildIndex(key, "1.0.0", tc.dir, "https://example.com"); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", tc.name, err, tc.want)
		}
	}
}

func TestUnpack(t *testing.T) {
	good := zipFile{"x/" + ManifestFile, manifestOf("x", "0.1.0"), 0o644}
	for _, tc := range []struct {
		name  string
		files []zipFile
		want  string
	}{
		{"folders and files", []zipFile{{"x/", nil, fs.ModeDir | 0o755}, good, {"x/data/a", []byte("a"), 0o600}}, ""},
		{"parent", []zipFile{good, {"x/../../a", nil, 0o644}}, "outside"},
		{"absolute", []zipFile{good, {"/a", nil, 0o644}}, "outside"},
		{"another folder", []zipFile{good, {"xy/a", nil, 0o644}}, "outside"},
		{"link", []zipFile{good, {"x/a", []byte("/etc/passwd"), fs.ModeSymlink | 0o777}}, "not a regular file"},
		{"twice", []zipFile{good, good}, "exist"},
	} {
		dir := t.TempDir()
		file := filepath.Join(dir, "p.zip")
		writeZip(t, file, tc.files...)
		if _, err := unpack(file, filepath.Join(dir, "out"), "x"); (err == nil) != (tc.want == "") || err != nil && !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", tc.name, err, tc.want)
		}
		if _, err := os.Stat(filepath.Join(dir, "a")); err == nil {
			t.Errorf("%s: wrote outside the folder", tc.name)
		}
	}
	file := filepath.Join(t.TempDir(), "big.zip")
	writeZip(t, file, zipFile{"x/big", make([]byte, 1000), 0o644})
	r, err := zip.OpenReader(file)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, err := extract(r.File[0], filepath.Join(t.TempDir(), "big"), 999); err == nil || !strings.Contains(err.Error(), "larger") {
		t.Errorf("a large file: %v", err)
	}
}
