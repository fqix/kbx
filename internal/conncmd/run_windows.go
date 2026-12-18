//go:build windows

package conncmd

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"syscall"
)

const (
	createNoWindow        = 0x08000000          // Win32 CREATE_NO_WINDOW
	errorSharingViolation = syscall.Errno(0x20) // Win32 ERROR_SHARING_VIOLATION
)

func shell(ctx context.Context, command string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "cmd.exe")
	// cmd.exe does not read arguments the way Go quotes them
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd.exe /D /S /C "` + command + `"`, HideWindow: true, CreationFlags: createNoWindow}
	return cmd
}

// tryLock returns nil without an error while another process holds the lock:
// the file is opened without sharing it.
func tryLock(path string) (*os.File, error) {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := syscall.CreateFile(p, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil, syscall.OPEN_ALWAYS, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if errors.Is(err, errorSharingViolation) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(h), path), nil
}
