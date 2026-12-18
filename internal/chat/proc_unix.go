//go:build !windows

package chat

import (
	"os/exec"
	"syscall"
	"time"
)

const killGrace = 2 * time.Second

// killTree makes cancelling cmd also end the processes it started: agents are
// often scripts that run the real program.
func killTree(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		group := -cmd.Process.Pid
		// one that ignores SIGTERM would keep the output open, and the answer running
		time.AfterFunc(killGrace, func() { _ = syscall.Kill(group, syscall.SIGKILL) })
		return syscall.Kill(group, syscall.SIGTERM)
	}
}
