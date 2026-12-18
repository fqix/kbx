package remote

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fqix/kbx/internal/agent"
	"golang.org/x/net/http2"
)

// Progress receives bootstrap progress messages.
type Progress func(step string)

// SessionError is a session setup or runtime error, with the tail of ssh's stderr.
type SessionError struct {
	Kind   string // the launcher's
	Stage  string
	Err    error
	Stderr string
}

func (e *SessionError) Error() string {
	msg := fmt.Sprintf("%s session: %s failed: %v", e.Kind, e.Stage, e.Err)
	if e.Stderr != "" {
		msg += "\n" + e.Stderr
	}
	return msg
}

func (e *SessionError) Unwrap() error { return e.Err }

// Session is a session with a remote agent.
type Session struct {
	cmd    *exec.Cmd
	stdin  *os.File
	stderr *tailBuffer
	cc     *http2.ClientConn
	done   chan struct{} // closed when the process exits
	once   sync.Once
}

// Start starts the remote agent and sets up the h2 channel. ctx bounds only the setup.
func Start(ctx context.Context, l Launcher, d *Dist, cfg agent.SessionConfig, progress Progress) (*Session, error) {
	cfg.Protocol = agent.ProtocolVersion
	line, err := json.Marshal(cfg)
	if err != nil {
		return nil, fmt.Errorf("marshal session config: %w", err)
	}
	s, br, err := spawn(l, d, progress, "serve", "--stdio")
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, s.kill)
	defer stop()

	sendConfig := func() error {
		_, err := s.stdin.Write(append(line, '\n'))
		return err
	}
	if _, err := s.handshake(br, l, d, progress, sendConfig, agent.ReadyPrefix); err != nil {
		s.Close()
		return nil, ctxErr(ctx, err)
	}
	conn := agent.NewStreamConn(br, s.stdin, s.stdin.Close)
	tr := &http2.Transport{AllowHTTP: true, ReadIdleTimeout: 30 * time.Second, PingTimeout: 15 * time.Second}
	cc, err := tr.NewClientConn(conn)
	if err != nil {
		s.Close()
		return nil, &SessionError{Kind: l.Kind(), Stage: "HTTP/2 setup", Err: err, Stderr: s.stderr.String()}
	}
	s.cc = cc
	progress("session ready")
	return s, nil
}

// ListContexts runs kbx-agent contexts remotely to list the contexts in the remote kubeconfig.
func ListContexts(ctx context.Context, l Launcher, d *Dist, kubeconfig string, progress Progress) ([]agent.ContextInfo, error) {
	args := []string{"contexts"}
	if kubeconfig != "" {
		args = append(args, "--kubeconfig", kubeconfig)
	}
	s, br, err := spawn(l, d, progress, args...)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	stop := context.AfterFunc(ctx, s.kill)
	defer stop()
	payload, err := s.handshake(br, l, d, progress, nil, agent.ContextsPrefix)
	if err != nil {
		return nil, ctxErr(ctx, err)
	}
	var infos []agent.ContextInfo
	if err := json.Unmarshal([]byte(payload), &infos); err != nil {
		return nil, fmt.Errorf("parse remote context list: %w", err)
	}
	return infos, nil
}

func spawn(l Launcher, d *Dist, progress Progress, agentArgs ...string) (*Session, *bufio.Reader, error) {
	cmd := l.Command(remoteCommand(d, agentArgs...))
	inR, inW, err := os.Pipe()
	if err != nil {
		return nil, nil, err
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		inR.Close()
		inW.Close()
		return nil, nil, err
	}
	// stderr gets its own pipe too: if exec.Cmd collected it, Wait would block until every process
	// holding it (such as an ssh ProxyCommand child) exits, and a dead session would go unnoticed.
	errR, errW, err := os.Pipe()
	if err != nil {
		inR.Close()
		inW.Close()
		outR.Close()
		outW.Close()
		return nil, nil, err
	}
	s := &Session{cmd: cmd, stdin: inW, stderr: newTailBuffer(4096), done: make(chan struct{})}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = inR, outW, errW
	progress("starting " + l.Kind() + " session")
	err = cmd.Start()
	// The child has inherited these ends; close ours so the read ends see EOF when it exits.
	inR.Close()
	outW.Close()
	errW.Close()
	if err != nil {
		inW.Close()
		outR.Close()
		errR.Close()
		return nil, nil, &SessionError{Kind: l.Kind(), Stage: "start", Err: err}
	}
	go func() {
		_, _ = io.Copy(s.stderr, errR)
		errR.Close()
	}()
	go func() {
		_ = cmd.Wait()
		outR.Close()
		close(s.done)
	}()
	return s, bufio.NewReader(outR), nil
}

// handshake processes bootstrap output until a line starting with until, and returns the rest of that line.
// afterInstall is called once the agent is in place (PRESENT / INSTALLED).
func (s *Session) handshake(br *bufio.Reader, l Launcher, d *Dist, progress Progress, afterInstall func() error, until string) (string, error) {
	fail := func(stage string, err error) (string, error) {
		// Give the process a moment to exit so stderr is complete.
		select {
		case <-s.done:
		case <-time.After(2 * time.Second):
		}
		return "", &SessionError{Kind: l.Kind(), Stage: stage, Err: err, Stderr: s.stderr.String()}
	}
	for {
		raw, err := br.ReadString('\n')
		if err != nil {
			return fail("setup", errors.New("remote side disconnected before it was ready"))
		}
		line := strings.TrimRight(raw, "\r\n")
		if !strings.HasPrefix(line, "KBX_") {
			continue // noise from remote rc files and the like
		}
		tag, arg, _ := strings.Cut(line, " ")
		switch tag {
		case until:
			return arg, nil
		case "KBX_PLATFORM":
			progress("remote platform " + arg)
		case "KBX_DOWNLOADING":
			progress("remote host downloading agent")
		case "KBX_NEED_UPLOAD":
			progress("uploading agent (linux/" + arg + "）")
			if err := s.upload(d, arg); err != nil {
				return fail("uploading agent", err)
			}
		case "KBX_PRESENT", "KBX_INSTALLED":
			if tag == "KBX_PRESENT" {
				progress("reusing installed agent " + d.Version)
			} else {
				progress("agent " + d.Version + " installed")
			}
			if afterInstall != nil {
				if err := afterInstall(); err != nil {
					return fail("send session config", err)
				}
			}
		case "KBX_UNSUPPORTED":
			return fail("install agent", fmt.Errorf("unsupported remote platform: %s", arg))
		case "KBX_MISSING_TOOL":
			return fail("install agent", fmt.Errorf("remote host is missing a command: %s", arg))
		case "KBX_CHECKSUM_MISMATCH":
			return fail("install agent", errors.New("agent checksum mismatch"))
		case "KBX_INSTALL_FAILED":
			return fail("install agent", fmt.Errorf("install failed (%s)", arg))
		case agent.ErrorPrefix:
			return fail("start agent", errors.New(arg))
		case agent.ReadyPrefix:
			// not expected when until is something else (e.g. contexts); ignore
		}
	}
}

func (s *Session) upload(d *Dist, arch string) error {
	f, size, err := d.openPackage(arch)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := io.WriteString(s.stdin, strconv.FormatInt(size, 10)+"\n"); err != nil {
		return err
	}
	_, err = io.Copy(s.stdin, f)
	return err
}

// RoundTrip sends a request over the session.
func (s *Session) RoundTrip(req *http.Request) (*http.Response, error) {
	return s.cc.RoundTrip(req)
}

// Alive reports whether the session can take new requests.
func (s *Session) Alive() bool {
	select {
	case <-s.done:
		return false
	default:
	}
	return s.cc != nil && s.cc.CanTakeNewRequest()
}

// Close closes the session: closing stdin lets the remote agent exit; the local process is killed after a timeout.
func (s *Session) Close() error {
	s.once.Do(func() {
		if s.cc != nil {
			s.cc.Close()
		}
		s.stdin.Close()
		select {
		case <-s.done:
		case <-time.After(3 * time.Second):
			s.kill()
			<-s.done
		}
	})
	return nil
}

func (s *Session) kill() {
	if s.cmd.Process != nil {
		_ = s.cmd.Process.Kill()
	}
}

func ctxErr(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return fmt.Errorf("%w（%v）", ctx.Err(), err)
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
