package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/fqix/theseus/internal/kstream"
	"github.com/fqix/theseus/internal/localproxy"
)

// EventTerm carries terminal output and its end: TermEvent.
const EventTerm = "theseus:term"

// TermEvent is output of a terminal (base64, as it may split UTF-8
// sequences), or its end with the exit code or the error that stopped it.
type TermEvent struct {
	Stream string `json:"stream"`
	Data   string `json:"data,omitempty"` // base64
	Done   bool   `json:"done,omitempty"`
	Code   int    `json:"code,omitempty"`
	Error  string `json:"error,omitempty"`
}

// ExecRequest opens a terminal in a container. An empty command starts a
// shell: bash if the image has it, else sh. Attach connects to the
// container's running process instead, with the TTY and stdin it has (it
// needs both to take input).
type ExecRequest struct {
	ConnID    string   `json:"conn_id"`
	Namespace string   `json:"namespace"`
	Pod       string   `json:"pod"`
	Container string   `json:"container"`
	Command   []string `json:"command"`
	Attach    bool     `json:"attach"`
	Cols      int      `json:"cols"`
	Rows      int      `json:"rows"`

	// an attach uses the TTY and stdin the container was started with
	attachTTY, attachStdin bool
}

var defaultShell = []string{"/bin/sh", "-c", "if command -v bash >/dev/null 2>&1; then exec bash; else exec sh; fi"}

const termFlushInterval = 20 * time.Millisecond

// StartExec opens a terminal (a TTY) in a container and streams its output as
// EventTerm events with the given stream ID; ExecInput and ExecResize drive
// it, StopStream ends it. It returns once the terminal is set up; the
// connection's errors arrive as the final event.
func (s *BrowseService) StartExec(ctx context.Context, streamID string, r ExecRequest) error {
	if err := s.checkWritable(r.ConnID); err != nil {
		return err
	}
	// registered before connecting, so that StopStream and Disconnect reach it
	st := s.startStream(streamID, r.ConnID)
	cl, err := s.clients(st.ctx, r.ConnID)
	if err != nil {
		s.endStream(streamID, st)
		return err
	}
	if r.Attach {
		pod, err := cl.Kube.CoreV1().Pods(r.Namespace).Get(st.ctx, r.Pod, metav1.GetOptions{})
		if err != nil {
			s.endStream(streamID, st)
			return err
		}
		var ok bool
		if r.attachTTY, r.attachStdin, ok = containerTerminal(pod, r.Container); !ok {
			s.endStream(streamID, st)
			return fmt.Errorf("pod %s has no container %s", r.Pod, r.Container)
		}
	}
	s.startTerminal(streamID, st, cl, r, nil)
	return nil
}

// containerTerminal reports whether a container was started with a TTY and
// with stdin open; ok is false when the pod has no such container.
func containerTerminal(pod *corev1.Pod, name string) (tty, stdin, ok bool) {
	for _, c := range pod.Spec.Containers {
		if c.Name == name {
			return c.TTY, c.Stdin, true
		}
	}
	for _, c := range pod.Spec.InitContainers {
		if c.Name == name {
			return c.TTY, c.Stdin, true
		}
	}
	for _, c := range pod.Spec.EphemeralContainers {
		if c.Name == name {
			return c.TTY, c.Stdin, true
		}
	}
	return false, false, false
}

// execOptions are the options of a terminal: a TTY for a command, and for
// an attach the TTY and stdin the container has. Asking for a TTY a container
// was not started with makes the kubelet wait until it times out; kubectl
// attach likewise asks only for what the container has.
func execOptions(r ExecRequest, cmd []string) (o kstream.ExecOptions, stdin bool) {
	o = kstream.ExecOptions{Namespace: r.Namespace, Pod: r.Pod, Container: r.Container, Command: cmd, TTY: true, Attach: r.Attach}
	if !r.Attach {
		return o, true
	}
	o.Command = nil
	o.TTY = r.attachTTY
	return o, r.attachStdin
}

// startTerminal runs the terminal of StartExec on st, the stream registered
// under streamID; onEnd, if set, runs after it ends.
func (s *BrowseService) startTerminal(streamID string, st *stream, cl execer, r ExecRequest, onEnd func()) {
	cmd := r.Command
	if len(cmd) == 0 {
		cmd = defaultShell
	}
	stdinR, stdinW := io.Pipe()
	resize := make(chan kstream.Size, 8)
	if r.Cols > 0 && r.Rows > 0 {
		resize <- kstream.Size{Width: uint16(r.Cols), Height: uint16(r.Rows)}
	}
	s.mu.Lock()
	st.stdin, st.resize = stdinW, resize
	s.mu.Unlock()
	out := &termOutput{emit: func(data []byte) {
		s.core.opts.Emit(EventTerm, TermEvent{Stream: streamID, Data: base64.StdEncoding.EncodeToString(data)})
	}}
	go func() {
		defer s.endStream(streamID, st)
		if onEnd != nil {
			defer onEnd()
		}
		stop := out.start()
		o, withStdin := execOptions(r, cmd)
		var in io.Reader = stdinR
		if !withStdin {
			in = nil
			go func() { _, _ = io.Copy(io.Discard, stdinR) }() // the container reads no input: keystrokes are dropped
		}
		var stdout, stderr io.Writer = out, nil
		if !o.TTY {
			// without a TTY lines end in a bare \n and stderr comes apart: show
			// both in the terminal, with the carriage returns a TTY would add
			stdout = crlfWriter{out}
			stderr = stdout
		}
		err := cl.Exec(st.ctx, o, in, stdout, stderr, resize)
		stop()
		stdinR.Close()
		ev := TermEvent{Stream: streamID, Done: true}
		var ee *kstream.ExitError
		switch {
		case errors.As(err, &ee):
			ev.Code = ee.Code
		case err != nil && st.ctx.Err() == nil:
			ev.Error = err.Error()
		}
		s.core.opts.Emit(EventTerm, ev)
	}()
}

// execer runs a command in a container; *cluster.Clients is one.
type execer interface {
	Exec(ctx context.Context, o kstream.ExecOptions, stdin io.Reader, stdout, stderr io.Writer, resize <-chan kstream.Size) error
}

// ExecInput sends keystrokes to a terminal.
func (s *BrowseService) ExecInput(streamID, data string) error {
	st, err := s.terminal(streamID)
	if err != nil {
		return err
	}
	_, err = st.stdin.Write([]byte(data))
	return err
}

// ExecResize tells a terminal its new size in characters.
func (s *BrowseService) ExecResize(streamID string, cols, rows int) error {
	st, err := s.terminal(streamID)
	if err != nil {
		return err
	}
	if cols <= 0 || rows <= 0 {
		return nil
	}
	if st.resize == nil { // a local terminal
		s.mu.Lock()
		ch := s.localResize[streamID]
		s.mu.Unlock()
		if ch != nil {
			select {
			case ch <- [2]int{cols, rows}:
			default:
			}
		}
		return nil
	}
	select {
	case st.resize <- kstream.Size{Width: uint16(cols), Height: uint16(rows)}:
	default: // a burst of resizes: the next one will catch up
	}
	return nil
}

func (s *BrowseService) terminal(id string) (*stream, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.streams[id]
	if !ok || st.stdin == nil {
		return nil, fmt.Errorf("terminal %s is closed", id)
	}
	return st, nil
}

// checkWritable refuses exec, port-forward and file transfers on read-only connections.
func (s *BrowseService) checkWritable(connID string) error {
	cfg, err := s.core.load()
	if err != nil {
		return err
	}
	c, ok := cfg.Connection(connID)
	if !ok {
		return fmt.Errorf("connection %s not found", connID)
	}
	if c.ReadOnly() {
		return localproxy.ReadOnlyError(c)
	}
	return nil
}

// crlfWriter turns each \n into \r\n, as a TTY's output processing does.
type crlfWriter struct{ w io.Writer }

func (c crlfWriter) Write(p []byte) (int, error) {
	if _, err := c.w.Write(bytes.ReplaceAll(p, []byte("\n"), []byte("\r\n"))); err != nil {
		return 0, err
	}
	return len(p), nil
}

// termOutput batches terminal output into one event per termFlushInterval.
type termOutput struct {
	emit func([]byte)
	mu   sync.Mutex
	buf  []byte
}

const maxTermBuffer = 1 << 20

func (o *termOutput) Write(p []byte) (int, error) {
	o.mu.Lock()
	o.buf = append(o.buf, p...)
	full := len(o.buf) >= maxTermBuffer
	o.mu.Unlock()
	if full {
		o.flush()
	}
	return len(p), nil
}

func (o *termOutput) flush() {
	o.mu.Lock()
	b := o.buf
	o.buf = nil
	o.mu.Unlock()
	if len(b) > 0 {
		o.emit(b)
	}
}

// start flushes every termFlushInterval until the returned stop, which flushes the rest.
func (o *termOutput) start() (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(termFlushInterval)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				o.flush()
			case <-ctx.Done():
				return
			}
		}
	}()
	return func() {
		cancel()
		<-done
		o.flush()
	}
}
