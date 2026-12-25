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

// systemState returns everything that the service may change on the computer,
// but for empty directories: a service that was killed leaves /etc/resolver.
func systemState(t *testing.T) string {
	t.Helper()
	out, err := exec.Command("sh", "-c", `ifconfig -l; netstat -rnf inet | awk '$4 ~ /^utun/ {print $1, $4}'; ls -A /etc/resolver 2>/dev/null
ls /Library/PrivilegedHelperTools /Library/LaunchDaemons 2>/dev/null | grep theseus; ls /var/run/theseus-tun.sock 2>/dev/null; true`).CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	return string(out)
}

func killService(t *testing.T) {
	t.Helper()
	if out, err := exec.Command("sudo", "-n", "/bin/launchctl", "kill", "SIGKILL", "system/"+label).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}

func serviceLog() string {
	out, err := exec.Command("sudo", "-n", "tail", "-n", "40", logFile).CombinedOutput()
	return fmt.Sprintf("%s %v", out, err)
}

// otherPrograms resolves names as programs that ask the system's directory service do.
func otherPrograms(names ...string) error {
	for _, n := range names {
		out, err := exec.Command("dscacheutil", "-q", "host", "-a", "name", n).CombinedOutput()
		if err != nil || !strings.Contains(string(out), "ip_address: 198.19.") {
			return fmt.Errorf("%s: %s %v", n, out, err)
		}
	}
	return nil
}
