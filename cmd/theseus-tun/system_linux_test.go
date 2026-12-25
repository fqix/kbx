package main

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
)

func testUser(*testing.T) []string { return []string{"--uid", strconv.Itoa(os.Getuid())} }

func asAdmin(program string, args ...string) *exec.Cmd {
	return exec.Command("sudo", append([]string{"-n", program}, args...)...)
}

// systemState returns everything that the service may change on the computer.
func systemState(t *testing.T) string {
	t.Helper()
	out, err := exec.Command("sh", "-c", `ip -brief link | awk '{print $1}'; ip rule; ip route show table all | grep -v '^fe80\|^ff00\|^multicast'
resolvectl dns; resolvectl domain; cat /etc/resolv.conf
ls /etc/systemd/system /etc/systemd/system/multi-user.target.wants /usr/local/sbin 2>/dev/null; ls /run/theseus-tun.sock 2>/dev/null; true`).CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	return string(out)
}

func killService(t *testing.T) {
	t.Helper()
	if out, err := exec.Command("sudo", "-n", "systemctl", "kill", "--signal=KILL", unit).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}

func serviceLog() string {
	out, err := exec.Command("sudo", "-n", "journalctl", "--no-pager", "-n", "40", "-u", unit).CombinedOutput()
	return fmt.Sprintf("%s %v", out, err)
}

// otherPrograms resolves names as programs in C do.
func otherPrograms(names ...string) error {
	for _, n := range names {
		if out, err := exec.Command("getent", "ahostsv4", n).CombinedOutput(); err != nil || !strings.HasPrefix(string(out), "198.19.") {
			return fmt.Errorf("%s: %s %w", n, out, err)
		}
	}
	return nil
}
