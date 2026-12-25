package service

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wailsapp/wails/v3/pkg/updater"

	"github.com/fqix/theseus/internal/update"
)

// fakeUpdater records what UpdateService asks of the Wails updater.
type fakeUpdater struct {
	rel      *updater.Release
	checkErr error
	dlErr    error
	calls    []string
}

func (f *fakeUpdater) Check(context.Context) (*updater.Release, error) {
	f.calls = append(f.calls, "check")
	return f.rel, f.checkErr
}

func (f *fakeUpdater) DownloadAndInstall(context.Context) error {
	f.calls = append(f.calls, "download")
	return f.dlErr
}

func (f *fakeUpdater) Restart(context.Context) error {
	f.calls = append(f.calls, "restart")
	return nil
}

func TestUpdateDisabled(t *testing.T) {
	c, _ := newCore(t, nil)
	s := NewUpdateService(c)
	AttachUpdater(s, nil, nil, "development build")
	st := s.Status()
	if st.Enabled || st.Disabled != "development build" || !st.AutoCheck {
		t.Fatalf("Status = %+v", st)
	}
	if _, err := s.Check(); err == nil {
		t.Error("Check worked with updates off")
	}
	if err := s.Install(); err == nil {
		t.Error("Install worked with updates off")
	}
}

func TestUpdateAutoCheckSetting(t *testing.T) {
	c, _ := newCore(t, nil)
	s := NewUpdateService(c)
	if err := s.SetAutoCheck(false); err != nil {
		t.Fatal(err)
	}
	if s.Status().AutoCheck {
		t.Error("auto check still on")
	}
	// the General page saves the whole settings object; the switch survives it
	app := NewAppService(c)
	v, _ := app.Settings()
	if err := app.SaveSettings(v.AppSettings); err != nil {
		t.Fatal(err)
	}
	if s.Status().AutoCheck {
		t.Error("saving other settings turned auto check back on")
	}
}

func TestUpdateCheckAndInstall(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	mcp := []byte("theseus-mcp 1.1.0")
	digest, sig, size, err := update.Sign(priv, strings.NewReader(string(mcp)))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(mcp) }))
	defer srv.Close()

	bundle := t.TempDir()
	var events int
	c, _ := newCore(t, func(o *Options) {
		o.Version = "1.0.0"
		o.BundleDir = bundle
		o.Emit = func(name string, _ any) {
			if name == EventUpdate {
				events++
			}
		}
	})
	s := NewUpdateService(c)
	s.platform, s.arch = "linux", "amd64"

	// nothing newer
	fu := &fakeUpdater{}
	AttachUpdater(s, fu, pub, "")
	st, err := s.Check()
	if err != nil || st.Available != nil || st.LastChecked == "" || st.Checking {
		t.Fatalf("Check = %+v, %v", st, err)
	}
	if err := s.Install(); err == nil {
		t.Error("Install without an update worked")
	}

	// a failing feed shows its error
	fu.checkErr = errors.New("offline")
	if st, err := s.Check(); err == nil || !strings.Contains(st.Error, "offline") {
		t.Fatalf("Check with a failing feed = %+v, %v", st, err)
	}
	// a release without a package for this platform is no update, not an error
	fu.checkErr = errors.New("endpoint: manifest 1.1.0 has no artifact for linux/arm64")
	if st, err := s.Check(); err != nil || st.Error != "" || st.Available != nil {
		t.Fatalf("Check without a package for this platform = %+v, %v", st, err)
	}

	fu.checkErr = nil
	fu.rel = &updater.Release{Version: "1.1.0", Notes: "what's new", Metadata: map[string]any{"files": []any{
		map[string]any{"path": "theseus-mcp", "platform": "linux", "arch": "amd64", "url": srv.URL + "/theseus-mcp", "size": size, "digest": digest, "signature": sig},
		map[string]any{"path": "theseus-mcp.exe", "platform": "windows", "url": srv.URL + "/x", "digest": digest, "signature": sig},
	}}}
	st, err = s.Check()
	if err != nil || st.Available == nil || st.Available.Version != "1.1.0" || st.Available.Notes != "what's new" {
		t.Fatalf("Check = %+v, %v", st, err)
	}

	// a failed download leaves Theseus as it was
	fu.dlErr = errors.New("disk full")
	fu.calls = nil
	if err := s.Install(); err == nil || s.Status().Installing {
		t.Fatalf("Install with a failing download: %v, %+v", err, s.Status())
	}
	if strings.Join(fu.calls, ",") != "download" {
		t.Errorf("calls = %v", fu.calls)
	}

	fu.dlErr = nil
	fu.calls = nil
	if err := s.Install(); err != nil {
		t.Fatal(err)
	}
	if strings.Join(fu.calls, ",") != "download,restart" {
		t.Errorf("calls = %v", fu.calls)
	}
	if got, err := os.ReadFile(filepath.Join(bundle, "theseus-mcp")); err != nil || string(got) != string(mcp) {
		t.Errorf("theseus-mcp next to the executable = %q, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(bundle, "theseus-mcp.exe")); err == nil {
		t.Error("the Windows file was installed on Linux")
	}
	if st := s.Status(); !st.Installing || st.Stage != "restart" {
		t.Errorf("Status after Install = %+v", st)
	}
	if events == 0 {
		t.Error("no update events")
	}
}

// Theseus up to v0.11.0 updates itself without theseus-tun: the new version
// fetches what is missing, and nothing that is there.
func TestCompleteFiles(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	var srv *httptest.Server
	file := func(path, platform, content string) update.File {
		digest, sig, size, err := update.Sign(priv, strings.NewReader(content))
		if err != nil {
			t.Fatal(err)
		}
		return update.File{Path: path, URL: srv.URL + "/" + platform + "/" + path, Size: size, Platform: platform, Arch: "amd64", Digest: digest, Signature: sig}
	}
	var requests []string
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.URL.Path)
		switch r.URL.Path {
		case "/v1.1.0/theseus-update.json":
			_ = json.NewEncoder(w).Encode(update.Manifest{SchemaVersion: 1, Version: "1.1.0", Metadata: update.Metadata{
				Files:     []update.File{file("theseus-mcp.exe", "windows", "new theseus-mcp"), file("theseus-mcp", "linux", "linux theseus-mcp")},
				MoreFiles: []update.File{file("theseus-tun.exe", "windows", "theseus-tun"), file("wintun.dll", "windows", "wintun"), file("theseus-tun", "linux", "linux theseus-tun")},
			}})
		case "/windows/theseus-tun.exe":
			_, _ = w.Write([]byte("theseus-tun"))
		case "/windows/wintun.dll":
			_, _ = w.Write([]byte("wintun"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	bundle := t.TempDir()
	if err := os.WriteFile(filepath.Join(bundle, "theseus-mcp.exe"), []byte("theseus-mcp as it is"), 0o755); err != nil {
		t.Fatal(err)
	}
	var told int
	c, _ := newCore(t, func(o *Options) {
		o.Version = "1.1.0"
		o.BundleDir = bundle
		o.Emit = func(name string, _ any) {
			if name == EventDevNetwork {
				told++
			}
		}
	})
	s := NewUpdateService(c)
	s.platform, s.arch = "windows", "amd64"
	s.manifest = func(version string) string { return srv.URL + "/v" + version + "/theseus-update.json" }

	// a copy that does not update itself cannot fetch them either, and says what to do
	AttachUpdater(s, nil, nil, "development build")
	if err := s.CompleteFiles(); err == nil || !strings.Contains(err.Error(), "theseus-tun.exe") || !strings.Contains(err.Error(), "development build") {
		t.Fatalf("CompleteFiles with updates off = %v", err)
	}
	if len(requests) != 0 {
		t.Fatalf("requests with updates off: %v", requests)
	}

	AttachUpdater(s, &fakeUpdater{}, pub, "")
	if err := s.CompleteFiles(); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"theseus-tun.exe": "theseus-tun", "wintun.dll": "wintun", "theseus-mcp.exe": "theseus-mcp as it is"} {
		if got, err := os.ReadFile(filepath.Join(bundle, name)); err != nil || string(got) != want {
			t.Errorf("%s = %q, %v; want %q", name, got, err, want)
		}
	}
	if told != 1 {
		t.Errorf("told the cluster network panel %d times", told)
	}

	if i, j := slices.Index(requests, "/windows/wintun.dll"), slices.Index(requests, "/windows/theseus-tun.exe"); i < 0 || j < i {
		t.Errorf("theseus-tun.exe was not fetched last: %v", requests)
	}

	// with everything there, Theseus asks nobody
	requests = nil
	if err := s.CompleteFiles(); err != nil || len(requests) != 0 {
		t.Errorf("CompleteFiles again = %v, requests %v", err, requests)
	}

	// the manifest of another version is not this copy's
	if err := os.Remove(filepath.Join(bundle, "wintun.dll")); err != nil {
		t.Fatal(err)
	}
	s.manifest = func(string) string { return srv.URL + "/v1.1.0/theseus-update.json" }
	c.opts.Version = "1.2.0"
	if err := s.CompleteFiles(); err == nil || !strings.Contains(err.Error(), "1.1.0") {
		t.Errorf("CompleteFiles with another version's manifest = %v", err)
	}
	if _, err := os.Stat(filepath.Join(bundle, "wintun.dll")); err == nil {
		t.Error("installed a file of another version")
	}

	// macOS carries them inside the app
	s.platform = "darwin"
	requests = nil
	if err := s.CompleteFiles(); err != nil || len(requests) != 0 {
		t.Errorf("CompleteFiles on macOS = %v, requests %v", err, requests)
	}
}

// Restarting would cancel file transfers, and Theseus asks before it does that.
func TestUpdateWaitsForTransfers(t *testing.T) {
	c, _ := newCore(t, nil)
	s := NewUpdateService(c)
	s.platform = "darwin"
	fu := &fakeUpdater{rel: &updater.Release{Version: "1.1.0"}}
	AttachUpdater(s, fu, nil, "")
	running := 1
	HoldUpdates(s, func() int { return running })
	if _, err := s.Check(); err != nil {
		t.Fatal(err)
	}
	fu.calls = nil
	if err := s.Install(); err == nil || !strings.Contains(err.Error(), "transferred") || len(fu.calls) != 0 || s.Status().Installing {
		t.Fatalf("Install = %v, calls %v, %+v", err, fu.calls, s.Status())
	}
	// one that starts during the download
	checks := 0
	HoldUpdates(s, func() int { checks++; return checks - 1 })
	if err := s.Install(); err == nil || strings.Join(fu.calls, ",") != "download" || s.Status().Installing {
		t.Fatalf("Install = %v, calls %v", err, fu.calls)
	}
	running = 0
	HoldUpdates(s, func() int { return running })
	fu.calls = nil
	if err := s.Install(); err != nil || strings.Join(fu.calls, ",") != "download,restart" {
		t.Fatalf("Install = %v, calls %v", err, fu.calls)
	}
}

func TestRemoveReplaced(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"theseus.exe", "theseus.exe.old.1798214794663489500", "theseus.exe.old.1", "theseus-mcp.exe", "theseus.exe.older", ".theseus-tun.exe.update-123", ".hidden"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "theseus.exe.old.dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	RemoveReplaced(filepath.Join(dir, "theseus.exe"))
	entries, _ := os.ReadDir(dir)
	var left []string
	for _, e := range entries {
		left = append(left, e.Name())
	}
	if got, want := strings.Join(left, " "), ".hidden theseus-mcp.exe theseus.exe theseus.exe.old.dir theseus.exe.older"; got != want {
		t.Errorf("left %q, want %q", got, want)
	}
}

func TestInstallTarget(t *testing.T) {
	for exe, want := range map[string]string{
		"/Applications/theseus.app/Contents/MacOS/theseus": "/Applications/theseus.app",
		"/opt/theseus/theseus":                             "/opt/theseus/theseus",
		`C:\theseus\theseus.exe`:                           `C:\theseus\theseus.exe`,
	} {
		if got := installTarget(filepath.FromSlash(exe)); got != filepath.FromSlash(want) {
			t.Errorf("installTarget(%s) = %s", exe, got)
		}
	}
}

func TestPendingUpdate(t *testing.T) {
	dir := t.TempDir()
	c, _ := newCore(t, func(o *Options) { o.Version = "1.0.0" })
	s := NewUpdateService(c)
	CheckPendingUpdate(s, dir)
	s.writePending("1.1.0")
	// the swap failed: the old version starts again
	s2 := NewUpdateService(c)
	CheckPendingUpdate(s2, dir)
	if e := s2.Status().Failed; !strings.Contains(e, "Theseus 1.1.0 was not installed") || !strings.Contains(e, "wails-update-") {
		t.Fatalf("Failed = %q", e)
	}
	// a later (automatic) check keeps the notice
	AttachUpdater(s2, &fakeUpdater{}, nil, "")
	if _, err := s2.Check(); err != nil || s2.Status().Failed == "" {
		t.Errorf("after a check: Failed = %q, %v", s2.Status().Failed, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "update-pending.json")); err == nil {
		t.Error("the note was not removed")
	}
	// the swap worked: the new version starts
	s2.writePending("1.1.0")
	c3, _ := newCore(t, func(o *Options) { o.Version = "1.1.0" })
	s3 := NewUpdateService(c3)
	CheckPendingUpdate(s3, dir)
	if e := s3.Status().Failed; e != "" {
		t.Errorf("Failed after a good update = %q", e)
	}
}

// The GUI reads the theseus-mcp status while Theseus, just updated, brings the
// installed theseus-mcp along: it must not see the old version and offer an update.
func TestMCPStatusWaitsForRefresh(t *testing.T) {
	bundle := t.TempDir()
	home := t.TempDir()
	installed := filepath.Join(home, ".theseus", "bin", exeName("theseus-mcp"))
	refreshing, goOn := make(chan struct{}), make(chan struct{})
	var once sync.Once
	core, _ := newCore(t, func(o *Options) {
		o.BundleDir, o.Home = bundle, home
		o.RunCommand = func(string, ...string) ([]byte, error) { // the test binaries hold their version
			v, err := os.ReadFile(installed)
			once.Do(func() {
				close(refreshing)
				<-goOn
			})
			return v, err
		}
	})
	for p, content := range map[string]string{
		installed: "v0",
		filepath.Join(bundle, exeName("theseus-mcp")): "v1",
	} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	svc := NewMCPService(core)
	refreshed := make(chan error, 1)
	go func() { refreshed <- RefreshInstalledMCP(svc) }()
	<-refreshing
	status := make(chan MCPStatus, 1)
	go func() { status <- svc.Status() }()
	select {
	case st := <-status:
		t.Fatalf("Status should wait for the refresh, got %+v", st)
	case <-time.After(100 * time.Millisecond):
	}
	close(goOn)
	if err := <-refreshed; err != nil {
		t.Fatal(err)
	}
	if st := <-status; !st.VersionMatches {
		t.Fatalf("status after the refresh: %+v", st)
	}
}
