package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func TestCommandLine(t *testing.T) {
	if cobra.MousetrapHelpText != "" {
		t.Error("a double click in Windows would not start Theseus")
	}
	abs := func(dir string) string { // on Windows, /env is on a drive
		if dir != "" {
			dir, _ = filepath.Abs(dir)
		}
		return dir
	}
	for _, x := range []struct {
		args string
		dir  string // what it starts with; empty when it does not start
		out  string
	}{
		{args: "", dir: "/env"},
		{args: "--data-dir /flag", dir: "/flag"},
		// what desktops and debuggers add
		{args: "-psn_0_1234", dir: "/env"},
		{args: "-NSDocumentRevisionsDebugMode YES", dir: "/env"},
		{args: "-AppleLanguages (zh-Hans)", dir: "/env"},
		{args: "theseus://x /some/file", dir: "/env"},
		{args: "-v", out: "theseus version dev"},
		{args: "--version", out: "theseus version dev"},
		{args: "--help", out: "--data-dir string"},
	} {
		t.Setenv("THESEUS_DATA_DIR", "/env")
		var out bytes.Buffer
		started := ""
		cmd := newRootCommand(strings.Fields(x.args), func(dir string) error { started = dir; return nil })
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		if err := cmd.Execute(); err != nil || started != "" && os.Getenv("THESEUS_DATA_DIR") != started || started != abs(x.dir) || !strings.Contains(out.String(), x.out) {
			t.Errorf("%q started with %q, want %q: %v\n%s", x.args, started, x.dir, err, &out)
		}
	}

	// a mistyped option does not start Theseus on the user's real data
	cmd := newRootCommand([]string{"--datadir", "/flag"}, func(string) error { t.Error("started"); return nil })
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	if err := cmd.Execute(); err == nil {
		t.Error("no error for an unknown flag")
	}

	var stdout, stderr bytes.Buffer
	cmd = newRootCommand(nil, func(string) error { return errors.New("no display") })
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	if err := cmd.Execute(); err == nil || stderr.String() != "theseus: no display\n" || stdout.Len() != 0 {
		t.Errorf("%v: %q %q", err, &stdout, &stderr)
	}
}
