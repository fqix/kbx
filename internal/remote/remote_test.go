package remote

import (
	"compress/gzip"
	"context"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fqix/kbx/internal/agent"
	"github.com/fqix/kbx/internal/model"
)

func TestSSHArgs(t *testing.T) {
	l := &SSHLauncher{Target: model.SSHTarget{Host: "jump", Port: 2222, ExtraArgs: []string{"-J", "bastion"}}}
	got := l.Args("CMD")
	want := []string{"-T", "-o", "RequestTTY=no", "-o", "RemoteCommand=none", "-o", "ServerAliveInterval=15",
		"-o", "ServerAliveCountMax=3", "-o", "ConnectTimeout=15", "-o", "BatchMode=yes",
		"-p", "2222", "-J", "bastion", "--", "jump", "CMD"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("wrong non-interactive args:\n%v\n%v", got, want)
	}
	l.Interactive = true
	for _, a := range l.Args("CMD") {
		if a == "BatchMode=yes" {
			t.Fatal("interactive mode should not pass BatchMode=yes")
		}
	}
}

func TestTshArgs(t *testing.T) {
	l := &TshLauncher{Target: model.TshTarget{Node: "node-1", Login: "root", Proxy: "tp.corp:443", Cluster: "leaf"}}
	want := []string{"ssh", "--no-tty", "--no-relogin", "--proxy", "tp.corp:443", "--cluster", "leaf", "--login", "root", "node-1", "CMD"}
	if got := l.Args("CMD"); !reflect.DeepEqual(got, want) {
		t.Fatalf("wrong args:\n%v\n%v", got, want)
	}
	l.Interactive = true
	if got := l.Args("CMD"); got[2] == "--no-relogin" {
		t.Fatal("interactive mode should not pass --no-relogin")
	}
}

func TestBootstrapScriptCharset(t *testing.T) {
	if strings.ContainsAny(bootstrapScript, `'\`) {
		t.Fatal("the bootstrap script body must not contain single quotes or backslashes")
	}
}

func TestShellQuote(t *testing.T) {
	for _, s := range []string{"", "a b", "it's", `a\b`, "$HOME", "x;rm -rf /"} {
		out, err := exec.Command("sh", "-c", "printf %s "+shellQuote(s)).Output()
		if err != nil || string(out) != s {
			t.Errorf("shellQuote(%q) round trip gave %q (%v)", s, out, err)
		}
	}
}

// localLauncher runs the remote command with the local sh and HOME set to a temp dir, simulating a remote host.
type localLauncher struct {
	home  string
	mu    sync.Mutex
	procs []*exec.Cmd
}

func (l *localLauncher) Command(remoteCmd string) *exec.Cmd {
	cmd := exec.Command("sh", "-c", remoteCmd)
	cmd.Env = append(os.Environ(), "HOME="+l.home)
	setPgid(cmd)
	l.mu.Lock()
	l.procs = append(l.procs, cmd)
	l.mu.Unlock()
	return cmd
}

func (l *localLauncher) Key() string  { return "local:" + l.home }
func (l *localLauncher) Kind() string { return "ssh" }

func TestUnsupportedPlatform(t *testing.T) {
	if runtime.GOOS == "linux" {
		t.Skip("this test checks the error for non-Linux remotes")
	}
	d := &Dist{Version: "test", sha: map[string]string{"amd64": "x"}}
	_, err := Start(context.Background(), &localLauncher{home: t.TempDir()}, d, agent.SessionConfig{}, func(string) {})
	if err == nil || !strings.Contains(err.Error(), "unsupported remote platform") {
		t.Fatalf("want an unsupported platform error, got %v", err)
	}
}

// buildDist builds the agent for the local architecture and packages it as a Dist.
func buildDist(t *testing.T) *Dist {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "kbx-agent")
	build := exec.Command("go", "build", "-o", bin, "../../cmd/kbx-agent")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("building the agent failed: %v\n%s", err, out)
	}
	d := &Dist{Version: "test"}
	gzPath := filepath.Join(dir, d.FileName(runtime.GOARCH))
	src, _ := os.Open(bin)
	defer src.Close()
	dst, _ := os.Create(gzPath)
	zw := gzip.NewWriter(dst)
	if _, err := io.Copy(zw, src); err != nil {
		t.Fatal(err)
	}
	zw.Close()
	dst.Close()
	loaded, err := LoadDist("test", "", dir)
	if err != nil {
		t.Fatal(err)
	}
	return loaded
}

func fakeAPI(t *testing.T) (*httptest.Server, []byte) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		fmt.Fprintf(w, `{"kind":"NamespaceList","path":%q}`, r.URL.Path)
	}))
	t.Cleanup(srv.Close)
	return srv, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
}

func get(t *testing.T, rt http.RoundTripper, path string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest("GET", "http://kbx-agent"+path, nil)
	resp, err := rt.RoundTrip(req)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

type progressLog struct {
	mu    sync.Mutex
	steps []string
}

func (p *progressLog) add(s string) { p.mu.Lock(); p.steps = append(p.steps, s); p.mu.Unlock() }
func (p *progressLog) has(sub string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, s := range p.steps {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

func TestSessionEndToEnd(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("requires Linux: the agent runs locally as the \"remote\" side")
	}
	d := buildDist(t)
	srv, ca := fakeAPI(t)
	cfg := agent.SessionConfig{Contexts: []agent.ContextConfig{
		{ID: "c1", Source: model.CredKbx, Server: srv.URL, CAData: ca, Token: "tok", ReadOnly: true},
	}}
	l := &localLauncher{home: t.TempDir()}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// 1. First run: no download URL, so the agent is uploaded.
	p1 := &progressLog{}
	s, err := Start(ctx, l, d, cfg, p1.add)
	if err != nil {
		t.Fatal(err)
	}
	if !p1.has("uploading agent") || !p1.has("installed") {
		t.Fatalf("the first run should upload the agent; progress: %v", p1.steps)
	}
	if code, body := get(t, s, "/k8s/c1/api/v1/namespaces"); code != 200 || !strings.Contains(body, `"/api/v1/namespaces"`) {
		t.Fatalf("request failed: %d %s", code, body)
	}
	s.Close()

	// 2. Second run: the installed agent is reused.
	p2 := &progressLog{}
	s2, err := Start(ctx, l, d, cfg, p2.add)
	if err != nil {
		t.Fatal(err)
	}
	if !p2.has("reusing installed") || p2.has("uploading") {
		t.Fatalf("the second run should reuse the agent; progress: %v", p2.steps)
	}
	s2.Close()

	// 3. The remote host downloads the agent.
	files := http.FileServer(http.Dir(d.Dir))
	dl := httptest.NewServer(files)
	defer dl.Close()
	d3 := *d
	d3.URLBase = dl.URL
	p3 := &progressLog{}
	s3, err := Start(ctx, &localLauncher{home: t.TempDir()}, &d3, cfg, p3.add)
	if err != nil {
		t.Fatal(err)
	}
	if !p3.has("downloading agent") || p3.has("uploading") {
		t.Fatalf("the remote host should download the agent; progress: %v", p3.steps)
	}
	s3.Close()

	// 4. Checksum mismatch.
	d4 := *d
	d4.sha = map[string]string{runtime.GOARCH: strings.Repeat("0", 64)}
	if _, err := Start(ctx, &localLauncher{home: t.TempDir()}, &d4, cfg, func(string) {}); err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("want a checksum mismatch error, got %v", err)
	}
}

func TestClientReconnect(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("requires Linux")
	}
	d := buildDist(t)
	srv, ca := fakeAPI(t)
	l := &localLauncher{home: t.TempDir()}
	c := NewClient(l, d, agent.SessionConfig{Contexts: []agent.ContextConfig{
		{ID: "c1", Source: model.CredKbx, Server: srv.URL, CAData: ca, Token: "tok"},
	}}, nil)
	defer c.Close()
	if code, _ := get(t, c, "/k8s/c1/version"); code != 200 {
		t.Fatalf("first request failed: %d", code)
	}
	// Simulate a dropped session.
	l.mu.Lock()
	_ = killGroup(l.procs[len(l.procs)-1])
	l.mu.Unlock()
	deadline := time.Now().Add(5 * time.Second)
	alive := func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.sess != nil && c.sess.Alive()
	}
	for alive() && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if code, _ := get(t, c, "/k8s/c1/version"); code != 200 {
		t.Fatalf("the session should be reopened after a drop: %d", code)
	}
	if len(l.procs) != 2 {
		t.Fatalf("want 2 sessions started, got %d", len(l.procs))
	}
}

// A session closed because the host's connections changed can still be reopened
// by what holds the old client, e.g. to delete a node shell's pod.
func TestClientReopensAfterClose(t *testing.T) {
	l := &localLauncher{home: t.TempDir()}
	c := NewClient(l, &Dist{Version: "test", sha: map[string]string{}}, agent.SessionConfig{}, nil)
	_ = c.Close()
	if err := c.Ensure(context.Background()); err == nil || len(l.procs) == 0 {
		t.Fatalf("want an attempt to connect, got %v", err)
	}
}

func TestListContextsRemote(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("requires Linux")
	}
	d := buildDist(t)
	home := t.TempDir()
	kc := filepath.Join(home, "kc")
	if err := os.WriteFile(kc, []byte(`apiVersion: v1
kind: Config
current-context: a
clusters: [{name: c, cluster: {server: "https://1.2.3.4"}}]
contexts: [{name: a, context: {cluster: c, user: u}}]
users: [{name: u, user: {token: t}}]
`), 0o600); err != nil {
		t.Fatal(err)
	}
	infos, err := ListContexts(context.Background(), &localLauncher{home: home}, d, kc, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	if len(infos) != 1 || infos[0].Name != "a" || !infos[0].Current {
		t.Fatalf("wrong result: %+v", infos)
	}
}

func TestReleaseURLBase(t *testing.T) {
	cases := map[string]string{
		"0.1.0":       "https://github.com/fqix/kbx/releases/download/v0.1.0",
		"1.2.3-rc.1":  "https://github.com/fqix/kbx/releases/download/v1.2.3-rc.1",
		"dev":         "",
		"it":          "",
		"v0.1.0":      "",
		"0.1.0;rm -f": "",
	}
	for v, want := range cases {
		if got := ReleaseURLBase(v); got != want {
			t.Errorf("ReleaseURLBase(%q) = %q, want %q", v, got, want)
		}
	}
}
