//go:build !windows

package conncmd

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// counting returns a command that adds a line to a file, and a function that counts them.
func counting(t *testing.T, rest string) (string, func() int) {
	file := filepath.Join(t.TempDir(), "runs")
	return "echo x >> '" + file + "'; " + rest, func() int {
		data, _ := os.ReadFile(file)
		return strings.Count(string(data), "x")
	}
}

func TestConnectRunsOnce(t *testing.T) {
	command, runs := counting(t, "true")
	c := New(command, t.TempDir(), nil)
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() {
			if n, err := c.Ensure(t.Context()); n != 1 || err != nil {
				t.Errorf("Ensure: %d %v", n, err)
			}
		})
	}
	wg.Wait()
	if runs() != 1 {
		t.Fatalf("ran %d times", runs())
	}
	// it has only just worked, so a failure now has another reason
	if retry, err := c.Again(t.Context(), 1); retry || err != nil || runs() != 1 {
		t.Errorf("right after a login: %v %v, %d runs", retry, err, runs())
	}
	c.Interval = 0
	if retry, err := c.Again(t.Context(), 1); !retry || err != nil || runs() != 2 {
		t.Errorf("later: %v %v, %d runs", retry, err, runs())
	}
	// a request that started before that run only has to try again
	if retry, err := c.Again(t.Context(), 1); !retry || err != nil || runs() != 2 {
		t.Errorf("another request: %v %v, %d runs", retry, err, runs())
	}
}

// A failed login must not be repeated, not even by another process (another Connect).
func TestConnectFailure(t *testing.T) {
	command, runs := counting(t, "echo wrong code; exit 4")
	dir := t.TempDir()
	_, err := New(command, dir, nil).Ensure(t.Context())
	if ce, ok := errors.AsType[*Error](err); !ok || ce.Output != "wrong code" || !strings.Contains(err.Error(), "exit status 4") {
		t.Fatalf("got %v", err)
	}
	if strings.Contains(err.Error(), "echo") {
		t.Errorf("the error shows the command: %v", err)
	}
	if _, err := New(command, dir, nil).Ensure(t.Context()); err == nil || !strings.Contains(err.Error(), "failed moments ago") || runs() != 1 {
		t.Errorf("want no second run: %v, %d runs", err, runs())
	}
}

func TestConnectLocksOutOthers(t *testing.T) {
	file := filepath.Join(t.TempDir(), "busy")
	command := "mkdir '" + file + "' || exit 9; sleep 0.3; rmdir '" + file + "'" // fails if two run at once
	dir := t.TempDir()
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			if _, err := New(command, dir, nil).Ensure(t.Context()); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
}

func TestRunStopsWithContext(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := Run(ctx, "connect command", "sleep 30; true"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("got %v", err)
	}
	// a background process neither holds Run up nor is it stopped
	if err := Run(t.Context(), "connect command", "sleep 20 & true"); err != nil {
		t.Error(err)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("took %s", d)
	}
}

func TestSearchPathWithoutPATH(t *testing.T) {
	t.Setenv("PATH", "")
	for _, dir := range filepath.SplitList(searchPath()) {
		if !filepath.IsAbs(dir) {
			t.Errorf("commands would be looked for in %q", dir)
		}
	}
}
