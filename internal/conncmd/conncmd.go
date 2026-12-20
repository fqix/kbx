// Package conncmd runs the shell commands a user sets for a connection: one
// before Theseus connects, typically a login, and one after disconnecting.
package conncmd

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	// A failed login is not repeated for a while, not even by other processes:
	// one-time passwords that fail again and again can lock the account.
	failureWait = time.Minute
	lockPoll    = 200 * time.Millisecond
	outputTail  = 2000
)

// Error is a failed command. It leaves the command itself out, since MCP clients see it.
type Error struct {
	What   string // which command, e.g. "connect command"
	Err    error
	Output string // the end of what it printed
}

func (e *Error) Error() string {
	msg := fmt.Sprintf("the %s of this connection failed: %v", e.What, e.Err)
	if e.Output != "" {
		msg += "\n" + e.Output
	}
	return msg
}

func (e *Error) Unwrap() error { return e.Err }

// Connect runs a connection's connect command when it is needed.
type Connect struct {
	// Interval is how soon after a run that worked Again runs the command once
	// more: a request that still fails right after a login has another reason.
	Interval time.Duration

	command  string
	lockDir  string
	progress func(string)

	sem  chan struct{} // guards the fields below; a channel, to give up waiting when a context ends
	runs int           // that worked
	last time.Time     // the end of the latest of them
}

// New creates a Connect. lockDir holds the lock files that keep several Theseus
// processes from logging in at the same time; progress may be nil.
func New(command, lockDir string, progress func(string)) *Connect {
	if progress == nil {
		progress = func(string) {}
	}
	return &Connect{Interval: time.Minute, command: command, lockDir: lockDir, progress: progress, sem: make(chan struct{}, 1)}
}

func (c *Connect) lock(ctx context.Context) error {
	select {
	case c.sem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Ensure runs the command unless it has worked before. It returns how often it has.
func (c *Connect) Ensure(ctx context.Context) (runs int, err error) {
	if err := c.lock(ctx); err != nil {
		return 0, err
	}
	defer func() { <-c.sem }()
	if c.runs == 0 {
		err = c.run(ctx)
	}
	return c.runs, err
}

// Again runs the command once more, after something failed that a login may
// repair; seen is what Ensure returned before. It reports whether trying again
// makes sense: not if the command has only just run.
func (c *Connect) Again(ctx context.Context, seen int) (bool, error) {
	if err := c.lock(ctx); err != nil {
		return false, err
	}
	defer func() { <-c.sem }()
	if c.runs != seen { // by another request, in the meantime
		return true, nil
	}
	if time.Since(c.last) < c.Interval {
		return false, nil
	}
	if err := c.run(ctx); err != nil {
		return false, err
	}
	return true, nil
}

func (c *Connect) run(ctx context.Context) error {
	const what = "connect command"
	if err := os.MkdirAll(c.lockDir, 0o700); err != nil {
		return &Error{What: what, Err: err}
	}
	name := fmt.Sprintf("connect-%x.lock", sha256.Sum256([]byte(c.command)))
	f, err := lockFile(ctx, filepath.Join(c.lockDir, name))
	if err != nil {
		return &Error{What: what, Err: fmt.Errorf("wait for another Theseus process that runs it: %w", err)}
	}
	defer f.Close() // also unlocks it

	data, _ := io.ReadAll(f)
	if sec, err := strconv.ParseInt(string(data), 10, 64); err == nil {
		if wait := failureWait - time.Since(time.Unix(sec, 0)); wait > 0 && wait <= failureWait {
			return &Error{What: what, Err: fmt.Errorf("it failed moments ago; Theseus does not run it again for %d seconds, as failed logins can lock an account", int(wait.Seconds())+1)}
		}
	}
	record := func(s string) {
		_ = f.Truncate(0)
		_, _ = f.WriteAt([]byte(s), 0)
	}
	c.progress("running the connect command")
	if err := Run(ctx, what, c.command); err != nil {
		if !errors.Is(err, context.Canceled) { // the user stopped it
			record(strconv.FormatInt(time.Now().Unix(), 10))
		}
		return err
	}
	record("")
	c.progress("the connect command is done")
	c.runs, c.last = c.runs+1, time.Now()
	return nil
}

// Run runs a command line in the system's shell until it ends. What it leaves
// running in the background, such as an ssh ControlMaster, is not waited for.
func Run(ctx context.Context, what, command string) error {
	// a file, not a pipe: a background process that inherits a pipe would keep Wait from returning
	out, err := os.CreateTemp("", "theseus-command-")
	if err != nil {
		return &Error{What: what, Err: err}
	}
	defer os.Remove(out.Name())
	defer out.Close()
	cmd := shell(ctx, command)
	cmd.Env = append(os.Environ(), "PATH="+searchPath())
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return &Error{What: what, Err: err, Output: tail(out)}
	}
	return nil
}

func tail(f *os.File) string {
	size, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return ""
	}
	data, _ := io.ReadAll(io.NewSectionReader(f, max(0, size-outputTail), outputTail))
	return strings.TrimSpace(strings.ToValidUTF8(string(data), ""))
}

// searchPath is PATH with the folders users install tools to: a GUI app
// started from the Finder gets a minimal one.
func searchPath() string {
	var dirs []string
	if p := os.Getenv("PATH"); p != "" { // an empty entry would mean the current directory
		dirs = append(dirs, p)
	}
	if home, err := os.UserHomeDir(); err == nil {
		dirs = append(dirs, filepath.Join(home, ".local", "bin"), filepath.Join(home, "bin"), filepath.Join(home, "go", "bin"))
	}
	if filepath.Separator == '/' {
		dirs = append(dirs, "/opt/homebrew/bin", "/usr/local/bin")
	}
	return strings.Join(dirs, string(os.PathListSeparator))
}

// lockFile opens path and locks it against other processes, waiting until ctx ends.
func lockFile(ctx context.Context, path string) (*os.File, error) {
	tick := time.NewTicker(lockPoll)
	defer tick.Stop()
	for {
		f, err := tryLock(path)
		if f != nil || err != nil {
			return f, err
		}
		select {
		case <-tick.C:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}
