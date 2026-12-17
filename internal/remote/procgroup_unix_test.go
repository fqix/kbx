//go:build !windows

package remote

import (
	"os/exec"
	"syscall"
)

// setPgid runs the command in its own process group so the whole tree can be killed at once.
func setPgid(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// killGroup kills the whole process group to simulate a dropped session.
func killGroup(cmd *exec.Cmd) error {
	return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
}
