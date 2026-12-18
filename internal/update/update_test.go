package update

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wailsapp/wails/v3/pkg/updater"
	"github.com/wailsapp/wails/v3/pkg/updater/providers/endpoint"
)

// fakeHost is the application side of the Wails updater, without a GUI.
type fakeHost struct{}

func (fakeHost) Emit(string, ...any) bool                              { return false }
func (fakeHost) OnEvent(string, func(any)) func()                      { return func() {} }
func (fakeHost) OpenWindow(updater.WindowOptions) updater.WindowHandle { return nil }
func (fakeHost) Quit()                                                 {}

const newVersion = "1.1.0"

// release writes the assets of a release to a new directory.
func release(t *testing.T) (dir string, newExe []byte) {
	t.Helper()
	dir = t.TempDir()
	newExe = []byte("#!/bin/sh\necho kbx " + newVersion + "\n")
	write := func(name string, data []byte) {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Linux: a tar.gz holding just the executable
	var tgz bytes.Buffer
	gz := gzip.NewWriter(&tgz)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: "kbx", Mode: 0o755, Size: int64(len(newExe)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	_, _ = tw.Write(newExe)
	_ = tw.Close()
	_ = gz.Close()
	write("kbx-"+newVersion+"-linux-amd64-update.tar.gz", tgz.Bytes())
	write("kbx-"+newVersion+"-linux-arm64-update.tar.gz", tgz.Bytes())
	// macOS and Windows: zips (only signed here, not installed)
	for _, name := range []string{"kbx-" + newVersion + "-macos-universal.app.zip", "kbx-" + newVersion + "-windows-amd64-update.zip", "kbx-" + newVersion + "-windows-arm64-update.zip"} {
		var zb bytes.Buffer
		zw := zip.NewWriter(&zb)
		w, _ := zw.Create("kbx.exe")
		_, _ = w.Write(newExe)
		_ = zw.Close()
		write(name, zb.Bytes())
	}
	write("kbx-mcp-"+newVersion+"-linux-amd64", []byte("kbx-mcp linux"))
	write("kbx-mcp-"+newVersion+"-linux-arm64", []byte("kbx-mcp linux arm64"))
	write("kbx-mcp-"+newVersion+"-windows-amd64.exe", []byte("kbx-mcp windows"))
	write("kbx-mcp-"+newVersion+"-windows-arm64.exe", []byte("kbx-mcp windows arm64"))
	write("kbx-agent-"+newVersion+"-linux-amd64.gz", []byte("agent amd64"))
	write("kbx-agent-"+newVersion+"-linux-arm64.gz", []byte("agent arm64"))
	return dir, newExe
}

// serve publishes dir and its signed manifest; it counts requests.
func serve(t *testing.T, dir string, key ed25519.PrivateKey) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	m, err := BuildManifest(key, newVersion, dir, srv.URL+"/download", "notes", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(m)
	mux.HandleFunc("/"+ManifestName, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(b) })
	files := http.StripPrefix("/download/", http.FileServer(http.Dir(dir)))
	mux.Handle("/download/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		files.ServeHTTP(w, r)
	}))
	return srv, &hits
}

func newKey(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return pub, priv
}

func newUpdater(t *testing.T, url string, pub ed25519.PublicKey) *updater.Updater {
	t.Helper()
	feed, err := endpoint.New(endpoint.Config{URL: url})
	if err != nil {
		t.Fatal(err)
	}
	u := updater.New(fakeHost{})
	if err := u.Init(updater.Config{
		CurrentVersion: "1.0.0",
		Providers:      []updater.Provider{feed},
		PublicKey:      pub,
		Window:         updater.WindowNone,
		Platform:       "linux",
		Arch:           "amd64",
	}); err != nil {
		t.Fatal(err)
	}
	return u
}

// TestUpdateEndToEnd runs a release through the tools kbx publishes it with
// and the Wails updater kbx installs it with.
func TestUpdateEndToEnd(t *testing.T) {
	pub, priv := newKey(t)
	dir, newExe := release(t)
	srv, _ := serve(t, dir, priv)
	u := newUpdater(t, srv.URL+"/"+ManifestName, pub)
	ctx := context.Background()

	rel, err := u.Check(ctx)
	if err != nil || rel == nil || rel.Version != newVersion || rel.Notes != "notes" {
		t.Fatalf("Check = %+v, %v", rel, err)
	}
	if err := u.DownloadAndInstall(ctx); err != nil {
		t.Fatalf("DownloadAndInstall: %v", err)
	}
	staged, err := os.ReadFile(u.DownloadedPath())
	if err != nil || !bytes.Equal(staged, newExe) {
		t.Fatalf("staged executable = %q, %v", staged, err)
	}

	files, err := FilesFrom(rel.Metadata, "linux", "amd64")
	if err != nil || len(files) != 3 {
		t.Fatalf("FilesFrom = %+v, %v", files, err)
	}
	app := t.TempDir()
	if err := InstallFiles(ctx, http.DefaultClient, files, app, pub); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{
		"kbx-mcp": "kbx-mcp linux",
		"agent/kbx-agent-" + newVersion + "-linux-amd64.gz": "agent amd64",
		"agent/kbx-agent-" + newVersion + "-linux-arm64.gz": "agent arm64",
	} {
		got, err := os.ReadFile(filepath.Join(app, path))
		if err != nil || string(got) != want {
			t.Errorf("%s = %q, %v", path, got, err)
		}
	}
	if st, _ := os.Stat(filepath.Join(app, "kbx-mcp")); st.Mode().Perm()&0o100 == 0 {
		t.Errorf("kbx-mcp is not executable: %v", st.Mode())
	}
}

// TestManifestCoversEveryPlatform checks that every platform the release
// workflow builds gets an artifact and its kbx-mcp.
func TestManifestCoversEveryPlatform(t *testing.T) {
	_, priv := newKey(t)
	dir, _ := release(t)
	m, err := BuildManifest(priv, newVersion, dir, "https://example.com/dl", "", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	artifacts := map[string]bool{}
	for _, a := range m.Artifacts {
		artifacts[a.Platform+"/"+a.Arch] = true
	}
	files := map[string]string{}
	for _, f := range m.Metadata.Files {
		files[f.Platform+"/"+f.Arch] = f.Path
	}
	for _, pa := range []string{"darwin/", "linux/amd64", "linux/arm64", "windows/amd64", "windows/arm64"} {
		if !artifacts[pa] {
			t.Errorf("no artifact for %s", pa)
		}
	}
	for pa, want := range map[string]string{"linux/amd64": "kbx-mcp", "linux/arm64": "kbx-mcp", "windows/amd64": "kbx-mcp.exe", "windows/arm64": "kbx-mcp.exe"} {
		if files[pa] != want {
			t.Errorf("kbx-mcp for %s: got %q, want %q", pa, files[pa], want)
		}
	}
}

func TestUpdateRejectsTamperedArtifact(t *testing.T) {
	pub, priv := newKey(t)
	dir, _ := release(t)
	srv, _ := serve(t, dir, priv)
	// replaced after signing, as a compromised download server would
	if err := os.WriteFile(filepath.Join(dir, "kbx-"+newVersion+"-linux-amd64-update.tar.gz"), []byte("evil"), 0o644); err != nil {
		t.Fatal(err)
	}
	u := newUpdater(t, srv.URL+"/"+ManifestName, pub)
	if _, err := u.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := u.DownloadAndInstall(context.Background()); err == nil {
		t.Fatal("a tampered artifact was installed")
	}
}

func TestUpdateRejectsOtherKey(t *testing.T) {
	pub, _ := newKey(t)
	_, otherPriv := newKey(t)
	dir, _ := release(t)
	srv, hits := serve(t, dir, otherPriv)
	u := newUpdater(t, srv.URL+"/"+ManifestName, pub)
	rel, err := u.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := u.DownloadAndInstall(context.Background()); err == nil {
		t.Fatal("an artifact signed by another key was installed")
	}
	files, _ := FilesFrom(rel.Metadata, "linux", "amd64")
	n := hits.Load()
	if err := InstallFiles(context.Background(), http.DefaultClient, files, t.TempDir(), pub); err == nil || !strings.Contains(err.Error(), "signature") {
		t.Fatalf("InstallFiles with another key: %v", err)
	}
	if hits.Load() != n {
		t.Error("files with a bad signature were downloaded")
	}
}

func TestInstallFilesChecksDigest(t *testing.T) {
	pub, priv := newKey(t)
	dir, _ := release(t)
	srv, _ := serve(t, dir, priv)
	m, err := BuildManifest(priv, newVersion, dir, srv.URL+"/download", "", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "kbx-mcp-"+newVersion+"-linux-amd64"), []byte("evil"), 0o644); err != nil {
		t.Fatal(err)
	}
	app := t.TempDir()
	old := filepath.Join(app, "kbx-mcp")
	if err := os.WriteFile(old, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	var files []File
	for _, f := range m.Metadata.Files {
		if f.Path == "kbx-mcp" {
			files = append(files, f)
		}
	}
	if err := InstallFiles(context.Background(), http.DefaultClient, files, app, pub); err == nil {
		t.Fatal("a file not matching its digest was installed")
	}
	if got, _ := os.ReadFile(old); string(got) != "old" {
		t.Errorf("the working file was replaced: %q", got)
	}
	if left, _ := filepath.Glob(filepath.Join(app, ".kbx-mcp.update-*")); len(left) != 0 {
		t.Errorf("temporary files left: %v", left)
	}
}

func TestFilesFrom(t *testing.T) {
	meta := map[string]any{"files": []any{
		map[string]any{"path": "kbx-mcp", "platform": "linux", "arch": "amd64"},
		map[string]any{"path": "kbx-mcp.exe", "platform": "windows", "arch": "amd64"},
		map[string]any{"path": "agent/kbx-agent-1.1.0-linux-arm64.gz"},
	}}
	files, err := FilesFrom(meta, "windows", "amd64")
	if err != nil || len(files) != 2 || files[0].Path != "kbx-mcp.exe" {
		t.Fatalf("FilesFrom(windows) = %+v, %v", files, err)
	}
	for _, bad := range []string{"../kbx", "/etc/passwd", "agent/../kbx", "kbx", "agent/other.gz"} {
		meta := map[string]any{"files": []any{map[string]any{"path": bad}}}
		if _, err := FilesFrom(meta, "linux", "amd64"); err == nil {
			t.Errorf("FilesFrom accepted %q", bad)
		}
	}
	if files, err := FilesFrom(map[string]any{}, "linux", "amd64"); err != nil || files != nil {
		t.Errorf("FilesFrom(no files) = %v, %v", files, err)
	}
}

func TestKeys(t *testing.T) {
	if _, err := ParsePublicKey("# comment only\n"); err == nil {
		t.Error("empty key file accepted")
	}
	pub, priv := newKey(t)
	k, err := ParsePublicKey("# kbx\n" + base64.StdEncoding.EncodeToString(pub) + "\n")
	if err != nil || !k.Equal(pub) {
		t.Fatalf("ParsePublicKey = %v, %v", k, err)
	}
	p, err := ParsePrivateKey(base64.StdEncoding.EncodeToString(priv.Seed()))
	if err != nil || !p.Equal(priv) {
		t.Fatalf("ParsePrivateKey = %v", err)
	}
}
