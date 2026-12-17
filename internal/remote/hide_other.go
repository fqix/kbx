//go:build !windows

package remote

import "os/exec"

// HideWindow keeps a GUI-started command from opening a console window (Windows only).
func HideWindow(*exec.Cmd) {}
