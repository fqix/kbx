//go:build windows

package chat

import (
	"os/exec"
	"strconv"

	"github.com/fqix/theseus/internal/remote"
)

// killTree makes cancelling cmd also end the processes it started: agents are
// often scripts that run the real program.
func killTree(cmd *exec.Cmd) {
	cmd.Cancel = func() error {
		kill := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid))
		remote.HideWindow(kill)
		return kill.Run()
	}
}
