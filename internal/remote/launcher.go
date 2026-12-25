// Package remote reaches API servers through SSH hosts with the system ssh.
package remote

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fqix/theseus/internal/model"
)

// Progress receives messages while ssh connects.
type Progress func(step string)

// SSHLauncher runs the system ssh, reusing ProxyJump, ProxyCommand, ControlMaster and the rest of ~/.ssh/config.
type SSHLauncher struct {
	Target      model.SSHTarget
	Interactive bool     // false: ssh fails instead of asking (theseus-mcp)
	Binary      string   // default "ssh"
	Env         []string // extra environment, e.g. SSH_ASKPASS from the GUI
}

// SSHError is a failure of ssh, with the tail of its stderr.
type SSHError struct {
	Stage  string
	Err    error
	Stderr string
}

func (e *SSHError) Error() string {
	msg := fmt.Sprintf("ssh: %s failed: %v", e.Stage, e.Err)
	if e.Stderr != "" {
		msg += "\n" + e.Stderr
	}
	return msg
}

func (e *SSHError) Unwrap() error { return e.Err }

// Unreachable reports whether ssh could not reach the host at all, rather than
// being turned away by it. Only lines that start with "ssh: " tell: a stale
// ControlMaster socket is "Connection refused" too, and ssh then logs in anew.
func (e *SSHError) Unreachable() bool {
	for line := range strings.Lines(e.Stderr) {
		if strings.HasPrefix(line, "ssh: ") && slices.ContainsFunc([]string{
			"Could not resolve hostname", "Network is unreachable", "Network is down", "No route to host",
			"Host is down", "Operation timed out", "Connection timed out", "Connection refused",
		}, func(s string) bool { return strings.Contains(line, s) }) {
			return true
		}
	}
	return false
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

// commandArgs returns the ssh arguments that run a command line on the host.
// Like a tunnel, the session may use a running ControlMaster but does not
// become one: as a background process it would keep the command's output open.
func (l *SSHLauncher) commandArgs(command string) []string {
	args := append([]string{"-T", "-o", "RequestTTY=no", "-o", "RemoteCommand=none", "-o", "ControlMaster=no", "-o", "ClearAllForwardings=yes"}, l.options()...)
	return append(append(args, l.target()...), "--", l.Target.Host, command)
}

// Reaches returns the hosts that ssh connects to for the target, as the
// user's configuration has them: that behind an alias, and those to jump
// over. It asks ssh, which does not connect for this.
func (l *SSHLauncher) Reaches(ctx context.Context) []string {
	var out []string
	host, args := l.Target.Host, l.target()
	for range 5 {
		cmd := exec.CommandContext(ctx, l.binary(), append(append([]string{"-G"}, args...), "--", host)...)
		cmd.Env = append(os.Environ(), l.Env...)
		cmd.WaitDelay = time.Second // for what "Match exec" in the configuration may have started
		HideWindow(cmd)
		b, err := cmd.Output()
		if err != nil {
			return out
		}
		var jump string
		for line := range strings.Lines(string(b)) {
			switch k, v, _ := strings.Cut(strings.TrimSpace(line), " "); k {
			case "hostname":
				out = append(out, v)
			case "proxyjump":
				jump, _, _ = strings.Cut(v, ",") // the first is the one that this computer connects to
			}
		}
		if jump == "" || jump == "none" {
			return out
		}
		// [user@]host[:port] or a URI, whose host may be an alias as well
		jump = strings.TrimPrefix(jump, "ssh://")
		jump = jump[strings.LastIndex(jump, "@")+1:]
		if h, _, err := net.SplitHostPort(jump); err == nil {
			jump = h
		}
		host, args = strings.Trim(jump, "[]"), nil
	}
	return out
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

func newCmd(bin string, args, env []string) *exec.Cmd {
	cmd := exec.Command(bin, args...)
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}
	HideWindow(cmd)
	return cmd
}

func ctxErr(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return fmt.Errorf("%w (%v)", ctx.Err(), err)
	}
	return err
}

// tailBuffer keeps only the last n bytes; used to collect stderr.
type tailBuffer struct {
	mu  sync.Mutex
	n   int
	buf []byte
}

func newTailBuffer(n int) *tailBuffer { return &tailBuffer{n: n} }

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if len(t.buf) > t.n {
		t.buf = t.buf[len(t.buf)-t.n:]
	}
	return len(p), nil
}

// take returns the content and empties the buffer.
func (t *tailBuffer) take() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	s := string(t.buf)
	t.buf = nil
	return s
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.TrimSpace(string(t.buf))
}
