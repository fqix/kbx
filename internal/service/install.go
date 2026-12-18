package service

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
)

// exeName adds .exe on Windows.
func exeName(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

// bundledMCP returns the kbx-mcp shipped with the app, or "" if there is none
// (development builds).
func (c *Core) bundledMCP() string {
	if c.opts.BundleDir == "" {
		return ""
	}
	p := filepath.Join(c.opts.BundleDir, exeName("kbx-mcp"))
	if _, err := os.Stat(p); err != nil {
		return ""
	}
	return p
}

// Install copies the bundled kbx-mcp to ~/.kbx/bin and the bundled agent
// packages to ~/.kbx/agent, replacing older versions, and returns the new
// status. Registering kbx-mcp with an AI agent is left to the user.
func (s *MCPService) Install() (MCPStatus, error) {
	s.install.Lock()
	defer s.install.Unlock()
	return s.installLocked()
}

func (s *MCPService) installLocked() (MCPStatus, error) {
	src := s.core.bundledMCP()
	if src == "" {
		return MCPStatus{}, errors.New("this build of kbx does not include kbx-mcp (development build); package it with scripts/package-macos.sh")
	}
	pkgs, _ := filepath.Glob(filepath.Join(s.core.opts.BundleDir, "agent", "kbx-agent-*-linux-*.gz"))
	if len(pkgs) == 0 {
		return MCPStatus{}, errors.New("this build of kbx does not include agent packages")
	}
	home := s.core.opts.Home
	if err := copyFile(src, filepath.Join(home, ".kbx", "bin", exeName("kbx-mcp")), 0o755); err != nil {
		return MCPStatus{}, fmt.Errorf("install kbx-mcp: %w", err)
	}
	agentDst := filepath.Join(home, ".kbx", "agent")
	keep := map[string]bool{}
	for _, p := range pkgs {
		name := filepath.Base(p)
		keep[name] = true
		if err := copyFile(p, filepath.Join(agentDst, name), 0o644); err != nil {
			return MCPStatus{}, fmt.Errorf("install agent package: %w", err)
		}
	}
	// drop packages of other versions
	old, _ := filepath.Glob(filepath.Join(agentDst, "kbx-agent-*-linux-*.gz"))
	for _, p := range old {
		if !keep[filepath.Base(p)] {
			_ = os.Remove(p) // a leftover package is harmless
		}
	}
	return s.statusLocked(), nil
}

// copyFile copies src to dst through a temp file in dst's directory, so a
// running kbx-mcp is never left with a half-written binary.
func copyFile(src, dst string, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp, err := os.CreateTemp(filepath.Dir(dst), "."+filepath.Base(dst)+".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // gone after a successful rename
	if _, err := io.Copy(tmp, in); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), mode); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), dst); err != nil {
		// Windows refuses to replace a running executable (access denied)
		if runtime.GOOS == "windows" && errors.Is(err, fs.ErrPermission) {
			return fmt.Errorf("%w (quit the AI agents that run kbx-mcp, and try again)", err)
		}
		return err
	}
	return nil
}
