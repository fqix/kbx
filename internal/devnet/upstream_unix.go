//go:build !windows

package devnet

import (
	"os"
	"runtime"
	"strings"
)

// systemServers returns the addresses of the computer's DNS servers.
func systemServers() ([]string, error) {
	if runtime.GOOS == "linux" {
		// what systemd-resolved asks itself: asking systemd-resolved would bring
		// queries for the cluster's domains back here
		if b, err := os.ReadFile("/run/systemd/resolve/resolv.conf"); err == nil {
			return nameServers(string(b)), nil
		}
	}
	b, err := os.ReadFile("/etc/resolv.conf")
	if err != nil {
		return nil, err
	}
	return nameServers(string(b)), nil
}

func nameServers(resolvConf string) []string {
	var out []string
	for line := range strings.Lines(resolvConf) {
		if f := strings.Fields(line); len(f) == 2 && f[0] == "nameserver" {
			out = append(out, f[1])
		}
	}
	return out
}
