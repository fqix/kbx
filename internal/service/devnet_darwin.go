package service

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// elevate runs a program as root, after the user has typed an administrator's
// password in the system's dialog.
func elevate(ctx context.Context, program string, args ...string) error {
	const script = `on run argv
	set cmd to ""
	repeat with a in argv
		set cmd to cmd & quoted form of (a as text) & " "
	end repeat
	do shell script cmd with prompt "Theseus wants to change its background service, which connects this computer to cluster networks." with administrator privileges
end run`
	out, err := exec.CommandContext(ctx, "/usr/bin/osascript", append([]string{"-e", script, program}, args...)...).CombinedOutput()
	if err == nil {
		return nil
	}
	msg := strings.TrimSpace(string(out))
	if strings.Contains(msg, "(-128)") {
		return errors.New("cancelled") // which the frontend knows
	}
	return fmt.Errorf("%w: %s", err, msg)
}

// systemProxy reports whether macOS tells programs to use a proxy.
func systemProxy() bool {
	out, err := exec.Command("/usr/sbin/scutil", "--proxy").Output()
	return err == nil && proxyEnabled(string(out))
}

func proxyEnabled(scutil string) bool {
	for line := range strings.Lines(scutil) {
		k, v, _ := strings.Cut(strings.TrimSpace(line), " : ")
		switch k {
		case "HTTPEnable", "HTTPSEnable", "SOCKSEnable", "ProxyAutoConfigEnable":
			if v == "1" {
				return true
			}
		}
	}
	return false
}
