package remote

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Tunnel reaches one address through an SSH host with the system ssh's port
// forwarding (ssh -N -L); nothing runs on the host. It is offered to clients as
// an HTTP proxy on 127.0.0.1 that only this process has the password of: unlike
// a custom dialer, every client-go transport supports a proxy, so exec and
// port-forward work too, and the address, TLS name and Host header stay as they are.
//
// ssh starts with the first connection and again after it ends. If the user's
// ssh config has a ControlMaster running, it does the forwarding.
type Tunnel struct {
	ssh      *SSHLauncher
	target   string // host:port, as the SSH host resolves it
	progress Progress
	srv      *http.Server
	addr     string
	auth     string // Proxy-Authorization header of this tunnel
	password string

	ctx    context.Context // done on Close
	cancel context.CancelFunc
	active atomic.Int32 // connections open
	used   atomic.Int64 // when the last one was opened or closed, in Unix nanoseconds

	mu     sync.Mutex // held while ssh connects
	fwd    *forwarder
	closed bool
}

// NewTunnel creates a Tunnel to target (host:port); ssh is not started yet. progress may be nil.
func NewTunnel(l *SSHLauncher, target string, progress Progress) (*Tunnel, error) {
	if progress == nil {
		progress = func(string) {}
	}
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("open the ssh tunnel: %w", err)
	}
	t := &Tunnel{ssh: l, target: target, progress: progress, addr: ln.Addr().String(), password: base64.RawURLEncoding.EncodeToString(b)}
	t.auth = "Basic " + base64.StdEncoding.EncodeToString([]byte("kbx:"+t.password))
	t.ctx, t.cancel = context.WithCancel(context.Background())
	t.used.Store(time.Now().UnixNano())
	t.srv = &http.Server{Handler: http.HandlerFunc(t.serve), ReadHeaderTimeout: 30 * time.Second}
	go func() { _ = t.srv.Serve(ln) }()
	return t, nil
}

// ProxyURL is the proxy that leads through the tunnel, whatever address it is asked for.
func (t *Tunnel) ProxyURL() *url.URL {
	return &url.URL{Scheme: "http", Host: t.addr, User: url.UserPassword("kbx", t.password)}
}

// serve answers CONNECT requests of this process's clients.
func (t *Tunnel) serve(w http.ResponseWriter, r *http.Request) {
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("Proxy-Authorization")), []byte(t.auth)) != 1 {
		w.Header().Set("Proxy-Authenticate", "Basic")
		http.Error(w, "wrong or missing password", http.StatusProxyAuthRequired)
		return
	}
	if r.Method != http.MethodConnect {
		http.Error(w, "the ssh tunnel only carries TLS connections", http.StatusMethodNotAllowed)
		return
	}
	t.active.Add(1)
	defer func() {
		t.used.Store(time.Now().UnixNano())
		t.active.Add(-1)
	}()
	up, err := t.dial(r.Context())
	conn, buf, herr := w.(http.Hijacker).Hijack()
	if herr != nil {
		if up != nil {
			up.Close()
		}
		return
	}
	defer conn.Close()
	if err != nil {
		// clients show the status text as the error
		fmt.Fprintf(conn, "HTTP/1.1 502 %s\r\nContent-Length: 0\r\nConnection: close\r\n\r\n", statusText(err))
		return
	}
	defer up.Close()
	if _, err := io.WriteString(conn, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		return
	}
	go func() {
		_, _ = io.Copy(up, buf)
		if c, ok := up.(interface{ CloseWrite() error }); ok {
			_ = c.CloseWrite()
		}
	}()
	_, _ = io.Copy(conn, up)
}

// statusText makes an error fit for an HTTP status line.
func statusText(err error) string {
	s := strings.Join(strings.Fields(err.Error()), " ")
	if len(s) > 500 {
		s = s[:500]
	}
	return s
}

// Ensure makes sure ssh is connected; it returns at once if it already is.
func (t *Tunnel) Ensure(ctx context.Context) error {
	_, err := t.forwarder(ctx, nil)
	return err
}

func (t *Tunnel) dial(ctx context.Context) (net.Conn, error) {
	f, err := t.forwarder(ctx, nil)
	if err != nil {
		return nil, err
	}
	c, err := f.dial(ctx)
	if err == nil || ctx.Err() != nil {
		return c, err
	}
	// the ControlMaster that did the forwarding is gone
	if f, err = t.forwarder(ctx, f); err != nil {
		return nil, err
	}
	return f.dial(ctx)
}

// forwarder returns the running ssh, starting one if there is none or only the stale one.
func (t *Tunnel) forwarder(ctx context.Context, stale *forwarder) (*forwarder, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(t.ctx, cancel)()
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil, errClosed
	}
	if t.fwd != nil {
		if t.fwd != stale && t.fwd.up() {
			return t.fwd, nil
		}
		go t.fwd.stop()
		t.fwd = nil
	}
	t.progress("starting ssh port forwarding")
	f, err := startForwarder(ctx, t.ssh, t.target)
	if err != nil {
		return nil, err
	}
	t.progress("ssh port forwarding is ready")
	t.fwd = f
	return f, nil
}

// OpenError returns and forgets what ssh said about a connection the SSH host
// could not make (refused, unknown host); the client only sees it closed.
func (t *Tunnel) OpenError() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.fwd == nil {
		return ""
	}
	last := ""
	for line := range strings.Lines(t.fwd.stderr.take()) {
		if _, msg, ok := strings.Cut(line, "open failed: "); ok {
			last = strings.TrimSpace(msg)
		}
	}
	return last
}

// Close ends ssh and every connection through it.
func (t *Tunnel) Close() {
	t.cancel()
	_ = t.srv.Close()
	t.mu.Lock()
	t.closed = true
	f := t.fwd
	t.fwd = nil
	t.mu.Unlock()
	if f != nil {
		f.stop()
	}
}

// retireIdle is how long a retired tunnel stays without connections.
const retireIdle = 2 * time.Minute

// Retire closes the tunnel once nothing has used it for a while: its
// connection was edited, but terminals opened before still run through it.
func (t *Tunnel) Retire() {
	tick := time.NewTicker(retireIdle / 4)
	defer tick.Stop()
	for {
		select {
		case <-t.ctx.Done():
			return
		case <-tick.C:
			if t.active.Load() == 0 && time.Since(time.Unix(0, t.used.Load())) > retireIdle {
				t.Close()
				return
			}
		}
	}
}

// forwarder is one run of ssh -N -L.
type forwarder struct {
	ssh           *SSHLauncher
	dir           string // of the socket
	network, addr string // where ssh listens
	spec          string // the -L argument
	cmd           *exec.Cmd
	stdin         *os.File // the process ends when it closes, also if kbx dies
	stderr        *tailBuffer
	done          chan struct{} // closed when the process has exited
	exit          error         // set before done is closed
}

func startForwarder(ctx context.Context, l *SSHLauncher, target string) (*forwarder, error) {
	f := &forwarder{ssh: l, stderr: newTailBuffer(4096), done: make(chan struct{})}
	if err := f.listenAddr(); err != nil {
		return nil, err
	}
	f.spec = f.addr + ":" + target
	inR, inW, err := os.Pipe()
	if err != nil {
		f.removeDir()
		return nil, err
	}
	// a pipe of our own, see spawn
	errR, errW, err := os.Pipe()
	if err != nil {
		inR.Close()
		inW.Close()
		f.removeDir()
		return nil, err
	}
	f.cmd = tiedCmd(l.binary(), l.forwardArgs(f.spec), l.Env)
	f.cmd.Stdin, f.cmd.Stderr, f.stdin = inR, errW, inW
	err = f.cmd.Start()
	inR.Close()
	errW.Close()
	if err != nil {
		inW.Close()
		errR.Close()
		f.removeDir()
		return nil, &SessionError{Kind: l.Kind(), Stage: "start", Err: err}
	}
	copied := make(chan struct{})
	go func() {
		_, _ = io.Copy(f.stderr, errR)
		errR.Close()
		close(copied)
	}()
	go func() {
		f.exit = f.cmd.Wait()
		close(f.done)
	}()

	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		exited := false
		select {
		case <-f.done:
			exited = true
		case <-tick.C:
		case <-ctx.Done():
			f.stop()
			return nil, ctxErr(ctx, &SessionError{Kind: l.Kind(), Stage: "port forwarding", Err: errors.New("not ready yet"), Stderr: f.stderr.String()})
		}
		if c, err := f.dial(ctx); err == nil {
			c.Close()
			return f, nil
		}
		if exited {
			select { // the rest of what it said
			case <-copied:
			case <-time.After(time.Second):
			}
			err := f.exit
			if err == nil {
				err = errors.New("ssh exited")
			}
			f.stop()
			return nil, &SessionError{Kind: l.Kind(), Stage: "port forwarding", Err: err, Stderr: f.stderr.String()}
		}
	}
}

// listenAddr picks where ssh listens: a socket in a private folder, or on
// Windows, where ssh has no sockets, a free port on 127.0.0.1.
func (f *forwarder) listenAddr() error {
	if runtime.GOOS == "windows" {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return err
		}
		defer ln.Close()
		f.network, f.addr = "tcp", ln.Addr().String()
		return nil
	}
	dir, err := os.MkdirTemp("", "kbx-ssh-")
	if err != nil {
		return err
	}
	f.dir, f.network, f.addr = dir, "unix", filepath.Join(dir, "s")
	return nil
}

func (f *forwarder) dial(ctx context.Context) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, f.network, f.addr)
}

// up reports whether the forwarding may be in place. ssh exits with 0 after
// handing it to a running ControlMaster; whether that still runs, dialing tells.
func (f *forwarder) up() bool {
	select {
	case <-f.done:
		return f.exit == nil
	default:
		return true
	}
}

// stop ends the forwarding. It is safe to call more than once.
func (f *forwarder) stop() {
	select {
	case <-f.done:
		if f.exit == nil { // a ControlMaster does the forwarding
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, f.ssh.binary(), f.ssh.cancelArgs(f.spec)...)
			HideWindow(cmd)
			_ = cmd.Run() // fails when the master is gone too
		}
	default:
	}
	f.stdin.Close()
	if runtime.GOOS == "windows" {
		_ = f.cmd.Process.Kill()
	}
	select {
	case <-f.done:
	case <-time.After(3 * time.Second):
		_ = f.cmd.Process.Kill()
	}
	f.removeDir()
}

func (f *forwarder) removeDir() {
	if f.dir != "" {
		_ = os.RemoveAll(f.dir)
	}
}

// tiedScript runs a command that ends when stdin closes, which also happens
// when kbx is killed: ssh -N does not read stdin and would stay behind.
const tiedScript = `exec 3<&0
"$@" </dev/null 3<&- &
cmd=$!
{ cat <&3 >/dev/null; kill "$cmd"; } 2>/dev/null &
watch=$!
exec 3<&-
wait "$cmd"
rc=$?
kill "$watch" 2>/dev/null
exit "$rc"`

func tiedCmd(bin string, args, env []string) *exec.Cmd {
	if runtime.GOOS == "windows" {
		return newCmd(bin, args, env)
	}
	return newCmd("/bin/sh", append([]string{"-c", tiedScript, "kbx-ssh", bin}, args...), env)
}

// forwardArgs returns the ssh arguments for a port forwarding. ssh may use a
// running ControlMaster but does not become one: it would outlive the tunnel.
func (l *SSHLauncher) forwardArgs(spec string) []string {
	args := []string{"-N", "-T", "-o", "RequestTTY=no", "-o", "RemoteCommand=none", "-o", "ControlMaster=no",
		// the user's config may forward ports that are already taken
		"-o", "ExitOnForwardFailure=no"}
	args = append(append(args, l.options()...), "-L", spec)
	return append(append(args, l.target()...), "--", l.Target.Host)
}

func (l *SSHLauncher) cancelArgs(spec string) []string {
	args := append([]string{"-O", "cancel", "-L", spec}, l.target()...)
	return append(args, "--", l.Target.Host)
}

// options are the ssh options of every session.
func (l *SSHLauncher) options() []string {
	opts := []string{"-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=3", "-o", "ConnectTimeout=15"}
	if !l.Interactive {
		opts = append(opts, "-o", "BatchMode=yes")
	}
	return opts
}

// target are the arguments that say which host, without its name.
func (l *SSHLauncher) target() []string {
	var args []string
	if l.Target.Port > 0 {
		args = append(args, "-p", strconv.Itoa(l.Target.Port))
	}
	if l.Target.ProxyCommand != "" {
		args = append(args, "-o", "ProxyCommand="+l.Target.ProxyCommand)
	}
	return append(args, l.Target.ExtraArgs...)
}

func (l *SSHLauncher) binary() string {
	if l.Binary != "" {
		return l.Binary
	}
	return "ssh"
}
