package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/fqix/theseus/internal/tunctl"
)

// tunUser returns the options that tell theseus-tun who may use it. The
// administrator who allows its installation can be someone else.
func tunUser() ([]string, error) {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, fmt.Errorf("find the current user: %w", err)
	}
	return []string{"--sid", u.User.Sid.String()}, nil
}

// shellExecuteInfo is SHELLEXECUTEINFOW.
type shellExecuteInfo struct {
	size       uint32
	mask       uint32
	hwnd       windows.HWND
	verb       *uint16
	file       *uint16
	parameters *uint16
	directory  *uint16
	show       int32
	instApp    windows.Handle
	idList     uintptr
	class      *uint16
	keyClass   windows.Handle
	hotKey     uint32
	icon       windows.Handle
	process    windows.Handle
}

const seeMaskNoCloseProcess = 0x40

var shellExecuteEx = windows.NewLazySystemDLL("shell32.dll").NewProc("ShellExecuteExW")

// elevate runs a program as an administrator, after the user has agreed in
// the system's dialog.
func elevate(ctx context.Context, program string, args ...string) error {
	verb, _ := windows.UTF16PtrFromString("runas")
	file, err := windows.UTF16PtrFromString(program)
	if err != nil {
		return err
	}
	params, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(args))
	if err != nil {
		return err
	}
	info := shellExecuteInfo{mask: seeMaskNoCloseProcess, verb: verb, file: file, parameters: params, show: windows.SW_HIDE}
	info.size = uint32(unsafe.Sizeof(info))
	if ok, _, err := shellExecuteEx.Call(uintptr(unsafe.Pointer(&info))); ok == 0 {
		if errors.Is(err, windows.ERROR_CANCELLED) {
			return errors.New("cancelled") // which the frontend knows
		}
		return fmt.Errorf("run theseus-tun as an administrator: %w", err)
	}
	defer windows.CloseHandle(info.process)
	for {
		switch e, err := windows.WaitForSingleObject(info.process, 200); {
		case err != nil:
			return err
		case e == windows.WAIT_OBJECT_0:
			var code uint32
			if err := windows.GetExitCodeProcess(info.process, &code); err != nil {
				return err
			}
			if code == 0 {
				return nil
			}
			// an elevated program cannot write to us
			why, _ := os.ReadFile(tunctl.InstallLog)
			return fmt.Errorf("theseus-tun failed with exit code %d: %s", code, strings.TrimSpace(string(why)))
		case ctx.Err() != nil:
			return ctx.Err()
		}
	}
}

// systemProxy reports whether Windows tells programs to use a proxy.
func systemProxy() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Internet Settings`, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	on, _, _ := k.GetIntegerValue("ProxyEnable")
	script, _, _ := k.GetStringValue("AutoConfigURL")
	return on != 0 || script != ""
}
