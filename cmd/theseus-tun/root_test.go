//go:build !windows

package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func TestCommandLine(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("as root, these commands would do what they say")
	}
	for _, x := range []struct {
		args  string
		env   string // THESEUS_TUN_UID
		out   string // in the output
		fails bool
		usage bool // whether the usage is shown
	}{
		{args: "", out: "Available Commands", usage: true},
		{args: "--help", out: "Available Commands", usage: true},
		{args: "--version", out: "theseus-tun version "},
		{args: "install --help", out: "--uid int", usage: true},
		{args: "install", out: "--uid is required", fails: true, usage: true},
		{args: "serve", out: "--uid is required", fails: true, usage: true},
		{args: "install --uid x", out: "invalid argument", fails: true, usage: true},
		{args: "install --uid 0", env: "501", out: "--uid is required", fails: true, usage: true}, // the flag goes first
		{args: "install --uid -1", out: "--uid is required", fails: true, usage: true},
		{args: "install", env: "501.9", out: `parsing "501.9"`, fails: true, usage: true},
		{args: "install", env: "501", out: "needs root", fails: true},
		{args: "serve", env: "501", out: "needs root", fails: true},
		{args: "install --uid 501", out: "needs root", fails: true},
		{args: "serve --uid=501", out: "needs root", fails: true},
		{args: "uninstall", out: "needs root", fails: true},
		{args: "uninstall now", out: "unknown command", fails: true, usage: true},
		{args: "nonsense", out: "unknown command", fails: true},
	} {
		t.Setenv("THESEUS_TUN_UID", x.env)
		var out bytes.Buffer
		cmd := newRootCommand()
		cmd.SetArgs(strings.Fields(x.args))
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		err := cmd.Execute()
		if (err != nil) != x.fails || !strings.Contains(out.String(), x.out) || strings.Contains(out.String(), "Usage:") != x.usage {
			t.Errorf("%q with %q: %v\n%s", x.args, x.env, err, &out)
		}
	}
}
