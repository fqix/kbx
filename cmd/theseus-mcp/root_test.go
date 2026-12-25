package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// TestMain lets the tests run this binary as theseus-mcp, to see what really
// goes to standard output.
func TestMain(m *testing.M) {
	if os.Getenv("THESEUS_MCP_TEST_MAIN") != "" {
		main()
		return
	}
	os.Exit(m.Run())
}

func TestCommandLine(t *testing.T) {
	for _, x := range []struct {
		args   string
		stdout string // begins with
		stderr string // begins with
		fails  bool
	}{
		// as MCP clients start it, here one that goes away at once: nothing but the protocol on standard output
		{args: "", stderr: "theseus-mcp: "},
		// Theseus of any version reads this
		{args: "version", stdout: "dev\n"},
		{args: "--version", stdout: "dev\n"},
		{args: "--help", stdout: "theseus-mcp serves"},
		{args: "nonsense", stderr: "theseus-mcp: unknown command", fails: true},
		{args: "--nonsense", stderr: "theseus-mcp: unknown flag", fails: true},
	} {
		var stdout, stderr bytes.Buffer
		cmd := exec.Command(os.Args[0], strings.Fields(x.args)...)
		cmd.Env = append(os.Environ(), "THESEUS_MCP_TEST_MAIN=1", "THESEUS_DATA_DIR="+t.TempDir())
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		if (err != nil) != x.fails || !strings.HasPrefix(stdout.String(), x.stdout) || !strings.HasPrefix(stderr.String(), x.stderr) ||
			x.stdout == "" && stdout.Len() > 0 || x.stderr == "" && stderr.Len() > 0 {
			t.Errorf("%q: %v\nstdout: %s\nstderr: %s", x.args, err, &stdout, &stderr)
		}
	}
}

func TestDataDir(t *testing.T) {
	t.Setenv("THESEUS_DATA_DIR", "/env")
	for args, want := range map[string]string{"": "/env", "--data-dir /flag": "/flag"} {
		var got string
		cmd := newRootCommand(func(dir string) error { got = dir; return errors.New("stop here") })
		cmd.SetArgs(strings.Fields(args))
		cmd.SetErr(new(bytes.Buffer))
		if err := cmd.Execute(); err == nil || got != want {
			t.Errorf("%q: %q %v, want %q", args, got, err, want)
		}
	}
}
