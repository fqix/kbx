package service

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/fqix/kbx/internal/kstream"
)

// EventTerm carries terminal output and its end: TermEvent.
const EventTerm = "kbx:term"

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
// container's running process instead (it needs stdin and a TTY to be useful).
type ExecRequest struct {
	ConnID    string   `json:"conn_id"`
	Namespace string   `json:"namespace"`
	Pod       string   `json:"pod"`
	Container string   `json:"container"`
	Command   []string `json:"command"`
	Attach    bool     `json:"attach"`
	Cols      int      `json:"cols"`
	Rows      int      `json:"rows"`
}

var defaultShell = []string{"/bin/sh", "-c", "if command -v bash >/dev/null 2>&1; then exec bash; else exec sh; fi"}

const termFlushInterval = 20 * time.Millisecond

// StartExec opens a terminal (a TTY) in a container and streams its output as
// EventTerm events with the given stream ID; ExecInput and ExecResize drive
// it, StopStream ends it. It returns once the terminal is set up; the
// connection's errors arrive as the final event.
func (s *BrowseService) StartExec(ctx context.Context, streamID string, r ExecRequest) error {
	if err := s.notProduction(r.ConnID); err != nil {
		return err
	}
	// registered before connecting, so that StopStream and Disconnect reach it
	st := s.startStream(streamID, r.ConnID)
	cl, err := s.clients(st.ctx, r.ConnID)
	if err != nil {
		s.endStream(streamID, st)
		return err
	}
	s.startTerminal(streamID, st, cl, r, nil)
	return nil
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
		err := cl.Exec(st.ctx, kstream.ExecOptions{Namespace: r.Namespace, Pod: r.Pod, Container: r.Container, Command: cmd, TTY: true, Attach: r.Attach}, stdinR, out, nil, resize)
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

// notProduction refuses exec and port-forward on production connections,
// which are read-only everywhere (remote agents refuse them too).
func (s *BrowseService) notProduction(connID string) error {
	cfg, err := s.core.load()
	if err != nil {
		return err
	}
	c, ok := cfg.Connection(connID)
	if !ok {
		return fmt.Errorf("connection %s not found", connID)
	}
	if c.Production {
		return productionError(c)
	}
	return nil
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
