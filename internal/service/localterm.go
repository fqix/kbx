package service

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	gopty "github.com/aymanbagabas/go-pty"
)

// StartLocalTerminal opens a shell on this computer whose KUBECONFIG points
// at the connection through kbx's local proxy, so kubectl, helm and other
// tools work on it without credentials on disk. Its output arrives as
// EventTerm events, like StartExec; ExecInput, ExecResize and StopStream
// drive it.
func (s *BrowseService) StartLocalTerminal(ctx context.Context, streamID, connID string, cols, rows int) error {
	cfg, err := s.core.load()
	if err != nil {
		return err
	}
	c, ok := cfg.Connection(connID)
	if !ok {
		return fmt.Errorf("connection %s not found", connID)
	}
	// registered before connecting, so that StopStream and Disconnect reach it
	st := s.startStream(streamID, connID)
	kc, err := s.toolKubeconfig(st.ctx, connID)
	if err != nil {
		s.endStream(streamID, st)
		return err
	}
	pty, err := gopty.New()
	if err != nil {
		s.endStream(streamID, st)
		return fmt.Errorf("open a terminal: %w", err)
	}
	shell, args := localShell()
	cmd := pty.CommandContext(st.ctx, shell, args...)
	cmd.Dir = s.core.opts.Home
	cmd.Env = append(os.Environ(), "KUBECONFIG="+kc, "KBX_CONNECTION="+c.Name, "TERM=xterm-256color")
	if cols > 0 && rows > 0 {
		_ = pty.Resize(cols, rows)
	}
	if err := cmd.Start(); err != nil {
		pty.Close()
		s.endStream(streamID, st)
		return fmt.Errorf("start %s: %w", shell, err)
	}
	stdinR, stdinW := io.Pipe()
	st.stdin, st.resize = stdinW, nil
	resize := make(chan [2]int, 8)
	s.mu.Lock()
	s.localResize[streamID] = resize
	s.mu.Unlock()
	out := &termOutput{emit: func(data []byte) {
		s.core.opts.Emit(EventTerm, TermEvent{Stream: streamID, Data: base64.StdEncoding.EncodeToString(data)})
	}}
	note := fmt.Sprintf("\x1b[90mkbx: KUBECONFIG points at %s through kbx's local proxy", c.Name)
	if c.Production {
		note += " (production: read-only)"
	}
	if c.IsRemote() {
		note += "; kubectl exec and port-forward need kbx's own Shell and Forward"
	}
	_, _ = out.Write([]byte(note + "\x1b[0m\r\n"))
	go func() { _, _ = io.Copy(pty, stdinR) }()
	go func() {
		for {
			select {
			case sz := <-resize:
				_ = pty.Resize(sz[0], sz[1])
			case <-st.ctx.Done():
				return
			}
		}
	}()
	go func() {
		defer s.endStream(streamID, st)
		stop := out.start()
		copied := make(chan struct{})
		go func() {
			_, _ = io.Copy(out, pty)
			close(copied)
		}()
		werr := cmd.Wait()
		// on Linux the pty stays readable after the shell exits (the parent
		// holds the other end), so after a moment for the last output, close it
		select {
		case <-copied:
		case <-time.After(200 * time.Millisecond):
		}
		pty.Close()
		<-copied
		stop()
		stdinR.Close()
		s.mu.Lock()
		delete(s.localResize, streamID)
		s.mu.Unlock()
		ev := TermEvent{Stream: streamID, Done: true}
		var ee *exec.ExitError
		switch {
		case errors.As(werr, &ee):
			ev.Code = ee.ExitCode()
		case werr != nil && st.ctx.Err() == nil:
			ev.Error = werr.Error()
		}
		s.core.opts.Emit(EventTerm, ev)
	}()
	return nil
}

// localShell is the user's shell, as a login shell so its PATH is set up.
func localShell() (string, []string) {
	if runtime.GOOS == "windows" {
		if p, err := exec.LookPath("pwsh.exe"); err == nil {
			return p, []string{"-NoLogo"}
		}
		return "powershell.exe", []string{"-NoLogo"}
	}
	if sh := os.Getenv("SHELL"); sh != "" {
		return sh, []string{"-l"}
	}
	for _, sh := range []string{"/bin/zsh", "/bin/bash", "/bin/sh"} {
		if _, err := os.Stat(sh); err == nil {
			return sh, []string{"-l"}
		}
	}
	return filepath.Join("/bin", "sh"), nil
}
