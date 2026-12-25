package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// elevate runs a program as root, after the user has typed an administrator's
// password in the desktop's dialog.
func elevate(ctx context.Context, program string, args ...string) error {
	pkexec, err := exec.LookPath("pkexec")
	if err != nil {
		return fmt.Errorf("pkexec, which asks for an administrator's password, is not installed; run this in a terminal instead: sudo '%s' %s",
			program, strings.Join(args, " "))
	}
	out, err := exec.CommandContext(ctx, pkexec, append([]string{program}, args...)...).CombinedOutput()
	if err == nil {
		return nil
	}
	if e, ok := errors.AsType[*exec.ExitError](err); ok && e.ExitCode() == 126 { // see pkexec(1)
		return errors.New("cancelled") // which the frontend knows
	}
	return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
}

// systemProxy reports whether programs are told to use a proxy: by the
// environment, or by the settings of GNOME, which other desktops use too.
func systemProxy() bool {
	for _, k := range []string{"http_proxy", "https_proxy", "all_proxy", "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY"} {
		if os.Getenv(k) != "" {
			return true
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "gsettings", "get", "org.gnome.system.proxy", "mode").Output()
	mode := strings.Trim(strings.TrimSpace(string(out)), "'")
	return err == nil && mode != "" && mode != "none"
}
