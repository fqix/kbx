//go:build windows

package remote

import "os/exec"

func setPgid(*exec.Cmd) {}

func killGroup(cmd *exec.Cmd) error { return cmd.Process.Kill() }
