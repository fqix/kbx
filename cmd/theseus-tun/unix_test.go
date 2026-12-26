//go:build darwin || linux

package main

import (
	"net"
	"os"
	"path/filepath"
	"testing"
)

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

// noLocalPort and portState are for Windows.
func noLocalPort(error) bool { return false }

func portState() string { return "" }
