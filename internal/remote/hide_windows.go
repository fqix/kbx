//go:build windows

package remote

import (
	"os/exec"
	"syscall"
)

// createNoWindow is Win32 CREATE_NO_WINDOW: no console window pops up when the GUI starts ssh.exe / tsh.exe.
const createNoWindow = 0x08000000

// HideWindow keeps a GUI-started command from opening a console window.
func HideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
}
