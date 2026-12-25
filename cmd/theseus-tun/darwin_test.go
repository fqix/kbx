//go:build darwin

package main

import (
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestResolverFiles(t *testing.T) {
	list := func(dir string) string {
		var names []string
		l, _ := os.ReadDir(dir)
		for _, e := range l {
			names = append(names, e.Name())
		}
		return strings.Join(names, " ")
	}
	dir := filepath.Join(t.TempDir(), "resolver")
	r := &resolverFiles{dir: dir, port: 5353}
	if skipped, err := r.set([]string{"dev", "com", "svc"}); err != nil || !slices.Equal(skipped, []string{"com"}) || list(dir) != "dev svc" {
		t.Fatalf("%v %v: %s", skipped, err, list(dir))
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "dev")); string(b) != marker+"nameserver 127.0.0.1\nport 5353\n" {
		t.Errorf("dev: %s", b)
	}
	if _, err := r.set([]string{"svc", "prod"}); err != nil || list(dir) != "prod svc" {
		t.Errorf("%v: %s", err, list(dir))
	}
	r.remove()
	if _, err := os.Stat(dir); err == nil {
		t.Error("our directory was left behind")
	}

	// a directory and files that were there before stay as they are
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	r = &resolverFiles{dir: dir, port: 5353}
	if _, err := r.set([]string{"dev"}); err != nil {
		t.Fatal(err)
	}
	r.remove()
	if _, err := os.Stat(dir); err != nil {
		t.Error("the user's empty directory was removed")
	}
	theirs := filepath.Join(dir, "dev")
	if err := os.WriteFile(theirs, []byte("nameserver 10.0.0.1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if skipped, err := r.set([]string{"dev", "svc"}); err != nil || !slices.Equal(skipped, []string{"dev"}) {
		t.Errorf("%v %v", skipped, err)
	}
	// killed, so that nothing was removed: the next one does it
	cleanUp(dir)
	if b, err := os.ReadFile(theirs); err != nil || string(b) != "nameserver 10.0.0.1\n" || list(dir) != "dev" {
		t.Errorf("after the clean-up: %s %v: %s", b, err, list(dir))
	}
}

func TestRoutes(t *testing.T) {
	l, err := routes()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(l, netip.MustParsePrefix("127.0.0.0/8")) || !slices.Contains(l, netip.MustParsePrefix("127.0.0.1/32")) {
		t.Errorf("the loopback network is missing: %v", l)
	}
}

func TestPlist(t *testing.T) {
	f := filepath.Join(t.TempDir(), "x.plist")
	if err := os.WriteFile(f, plistFor(501), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("/usr/bin/plutil", "-lint", f).CombinedOutput(); err != nil {
		t.Errorf("%v: %s", err, out)
	}
}

func TestCheckUser(t *testing.T) {
	dir, err := os.MkdirTemp("", "tun")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	l, err := net.Listen("unix", filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	c, err := net.Dial("unix", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	s, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := checkUser(s, os.Getuid()); err != nil {
		t.Error(err)
	}
	if err := checkUser(s, os.Getuid()+1); err == nil {
		t.Error("another user was let in")
	}
}
