//go:build !windows

package remote

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/fqix/theseus/internal/model"
)

// TestMain lets the test binary stand in for ssh (see fakeSSH).
func TestMain(m *testing.M) {
	if mode := os.Getenv("THESEUS_TEST_SSH"); mode != "" {
		fakeSSHMain(mode)
		return
	}
	os.Exit(m.Run())
}

// fakeSSH returns a launcher whose ssh is this test binary: "forward" forwards
// like ssh -N -L, "config" prints the settings for a host, "refuse" closes each connection, "fail" does not log in, "run" runs the command.
// Every run writes its process ID to a file in the returned folder.
func fakeSSH(t *testing.T, mode string) (*SSHLauncher, string) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	pids := t.TempDir()
	return &SSHLauncher{Target: model.SSHTarget{Host: "bastion"}, Binary: exe, Env: []string{"THESEUS_TEST_SSH=" + mode, "THESEUS_TEST_PIDS=" + pids}}, pids
}

func fakeSSHMain(mode string) {
	_ = os.WriteFile(filepath.Join(os.Getenv("THESEUS_TEST_PIDS"), strconv.Itoa(os.Getpid())), nil, 0o600)
	if mode == "fail" {
		fmt.Fprintln(os.Stderr, "bastion: Permission denied (publickey).")
		os.Exit(255)
	}
	if mode == "run" { // the host's shell, with the fake kubectl of fakeKubectl
		cmd := exec.Command("/bin/sh", "-c", os.Args[len(os.Args)-1])
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			os.Exit(cmd.ProcessState.ExitCode())
		}
		os.Exit(0)
	}
	if mode == "config" { // -G [args] -- host
		fmt.Println(map[string]string{
			"bastion": "user me\nhostname 10.1.0.5\nproxyjump me@outer:2222,inner",
			"outer":   "hostname outer.example.com\nproxycommand none",
		}[os.Args[len(os.Args)-1]])
		os.Exit(0)
	}
	var spec string
	for i, a := range os.Args {
		if a == "-L" {
			spec = os.Args[i+1]
		}
	}
	sock, target, _ := strings.Cut(spec, ":")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	for {
		c, err := ln.Accept()
		if err != nil {
			os.Exit(1)
		}
		go func() {
			defer c.Close()
			if mode == "refuse" {
				if _, err := c.Read(make([]byte, 1)); err == nil { // not the probe
					fmt.Fprintln(os.Stderr, "channel 2: open failed: connect failed: Connection refused")
				}
				return
			}
			up, err := net.Dial("tcp", target)
			if err != nil {
				return
			}
			defer up.Close()
			go func() { _, _ = io.Copy(up, c); up.Close() }()
			_, _ = io.Copy(c, up)
		}()
	}
}

// sshPIDs returns the fake ssh processes that were started, and those still running.
func sshPIDs(t *testing.T, dir string) (started, running []int) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		pid, _ := strconv.Atoi(e.Name())
		started = append(started, pid)
		if syscall.Kill(pid, 0) == nil {
			running = append(running, pid)
		}
	}
	return started, running
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("timed out: " + what)
		}
	}
}

func tunnelClient(t *testing.T, tn *Tunnel, api *httptest.Server) *http.Client {
	t.Helper()
	tr := api.Client().Transport.(*http.Transport).Clone()
	tr.Proxy = http.ProxyURL(tn.ProxyURL())
	tr.DisableKeepAlives = true // each request connects through the tunnel
	return &http.Client{Transport: tr}
}

func TestReaches(t *testing.T) {
	for mode, want := range map[string]string{"config": "10.1.0.5 outer.example.com", "fail": ""} {
		l, _ := fakeSSH(t, mode)
		if got := strings.Join(l.Reaches(context.Background()), " "); got != want {
			t.Errorf("%s: got %q, want %q", mode, got, want)
		}
	}
}

func testAPI(t *testing.T) *httptest.Server {
	api := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "host "+r.Host) }))
	t.Cleanup(api.Close)
	return api
}

func TestTunnel(t *testing.T) {
	api := testAPI(t)
	target := api.Listener.Addr().String()
	l, pids := fakeSSH(t, "forward")
	tn, err := NewTunnel(l, target, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tn.Close()
	if started, _ := sshPIDs(t, pids); len(started) != 0 {
		t.Fatal("ssh should start with the first connection")
	}
	hc := tunnelClient(t, tn, api)
	get := func() {
		t.Helper()
		resp, err := hc.Get(api.URL)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if b, _ := io.ReadAll(resp.Body); string(b) != "host "+target {
			t.Fatalf("got %q", b)
		}
	}
	get()
	get()
	started, running := sshPIDs(t, pids)
	if len(started) != 1 || len(running) != 1 {
		t.Fatalf("want one ssh for both requests: %v, %v", started, running)
	}

	// only this process may use the proxy
	open := *tn.ProxyURL()
	open.User = nil
	other := api.Client().Transport.(*http.Transport).Clone()
	other.Proxy = http.ProxyURL(&open)
	if _, err := (&http.Client{Transport: other}).Get(api.URL); err == nil || !strings.Contains(err.Error(), "Proxy Authentication Required") {
		t.Fatalf("without the password: %v", err)
	}

	// ssh starts again after it ended
	_ = syscall.Kill(running[0], syscall.SIGKILL)
	eventually(t, "the tunnel notices that ssh ended", func() bool { tn.mu.Lock(); defer tn.mu.Unlock(); return !tn.fwd.up() })
	get()
	if started, running = sshPIDs(t, pids); len(started) != 2 || len(running) != 1 {
		t.Fatalf("want a new ssh: %v, %v", started, running)
	}

	dir := tn.fwd.dir
	tn.Close()
	eventually(t, "ssh ends with the tunnel", func() bool { _, running := sshPIDs(t, pids); return len(running) == 0 })
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("the socket's folder is left behind: %v", err)
	}
	if err := tn.Ensure(context.Background()); err == nil {
		t.Fatal("a closed tunnel should not open again")
	}
}

// ssh must not outlive Theseus, however Theseus ends: then only the pipe closes.
func TestTunnelEndsWithTheseus(t *testing.T) {
	api := testAPI(t)
	l, pids := fakeSSH(t, "forward")
	f, err := startForwarder(context.Background(), l, api.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer f.removeDir()
	f.stdin.Close()
	eventually(t, "ssh ends when the pipe closes", func() bool { _, running := sshPIDs(t, pids); return len(running) == 0 })
}

func TestTunnelErrors(t *testing.T) {
	api := testAPI(t)
	l, _ := fakeSSH(t, "fail")
	tn, err := NewTunnel(l, "api:6443", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tn.Close()
	if err := tn.Ensure(context.Background()); err == nil || !strings.Contains(err.Error(), "Permission denied (publickey)") {
		t.Fatalf("want what ssh said, got %v", err)
	}
	// requests say it too
	if _, err := tunnelClient(t, tn, api).Get(api.URL); err == nil || !strings.Contains(err.Error(), "Permission denied (publickey)") {
		t.Fatalf("want what ssh said, got %v", err)
	}

	l, _ = fakeSSH(t, "refuse")
	tn, err = NewTunnel(l, "api:6443", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tn.Close()
	if _, err := tunnelClient(t, tn, api).Get(api.URL); err == nil {
		t.Fatal("want an error")
	}
	var msg string
	eventually(t, "ssh says why", func() bool { msg = tn.OpenError(); return msg != "" })
	if msg != "connect failed: Connection refused" || tn.OpenError() != "" {
		t.Fatalf("got %q", msg)
	}
}

func TestForwardArgs(t *testing.T) {
	l := &SSHLauncher{Target: model.SSHTarget{Host: "jump", Port: 2222, ExtraArgs: []string{"-J", "bastion"}}}
	got := strings.Join(l.forwardArgs("/tmp/s:api:6443"), " ")
	want := "-N -T -o RequestTTY=no -o RemoteCommand=none -o ControlMaster=no -o ExitOnForwardFailure=no -o ServerAliveInterval=15 " +
		"-o ServerAliveCountMax=3 -o ConnectTimeout=15 -o BatchMode=yes -L /tmp/s:api:6443 -p 2222 -J bastion -- jump"
	if got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
	l.Interactive = true
	l.Target.ProxyCommand = "nc -X 5 -x 127.0.0.1:1080 %h %p"
	got = strings.Join(l.forwardArgs("/tmp/s:api:6443"), "|")
	if strings.Contains(got, "BatchMode") || !strings.HasSuffix(got, "|-p|2222|-o|ProxyCommand=nc -X 5 -x 127.0.0.1:1080 %h %p|-J|bastion|--|jump") {
		t.Fatalf("interactive, with a ProxyCommand: %s", got)
	}
}
