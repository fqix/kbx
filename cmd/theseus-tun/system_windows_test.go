package main

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/fqix/theseus/internal/tunctl"
)

func testUser(t *testing.T) []string {
	t.Helper()
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	return []string{"--sid", u.User.Sid.String()}
}

func asAdmin(program string, args ...string) *exec.Cmd { return exec.Command(program, args...) }

// systemState returns everything that the service may change on the computer.
func systemState(t *testing.T) string {
	t.Helper()
	var b strings.Builder
	ifs, err := net.Interfaces()
	if err != nil {
		t.Fatal(err)
	}
	for _, i := range ifs {
		fmt.Fprintln(&b, "interface", i.Name)
	}
	r, err := routes(0)
	if err != nil {
		t.Fatal(err)
	}
	var list []string
	for _, p := range r {
		list = append(list, p.String())
	}
	slices.Sort(list)
	fmt.Fprintln(&b, "routes", list)
	if err := eachRule(registry.LOCAL_MACHINE, rulesKey, func(name string, k registry.Key) {
		names, _, _ := k.GetStringsValue("Name")
		fmt.Fprintln(&b, "rule", name, names)
	}); err != nil {
		t.Fatal(err)
	}
	_, err = os.Stat(tunctl.Dir)
	fmt.Fprintln(&b, "installed", err == nil)
	fmt.Fprintln(&b, "service", exec.Command("sc.exe", "query", serviceName).Run() == nil)
	return b.String()
}

func killService(t *testing.T) {
	t.Helper()
	// not only by name, which this test's copy of the program has as well
	if out, err := exec.Command("taskkill.exe", "/F", "/FI", "SERVICES eq "+serviceName).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}

func serviceLog() string {
	b, _ := os.ReadFile(logFile)
	why, _ := os.ReadFile(tunctl.InstallLog)
	return fmt.Sprintf("%s\n%s", b, why)
}

// otherPrograms resolves names as programs that use .NET do.
func otherPrograms(names ...string) error {
	for _, n := range names {
		out, err := exec.Command("powershell.exe", "-NoProfile", "-Command", "[Net.Dns]::GetHostAddresses('"+n+"')[0].ToString()").CombinedOutput()
		if err != nil || !strings.HasPrefix(string(out), "198.19.") {
			return fmt.Errorf("%s: %s %w", n, out, err)
		}
	}
	return nil
}

// noLocalPort reports whether a connection failed because Windows had no
// local port to give it: Go binds a socket before it connects, and Windows
// refuses that now and then when many connections begin at once.
func noLocalPort(err error) bool {
	var call *os.SyscallError
	return errors.As(err, &call) && call.Syscall == "bind" && errors.Is(err, windows.WSAENOBUFS)
}

// portState tells how the computer's ports are used.
func portState() string {
	out, nerr := exec.Command("netstat.exe", "-anoq", "-p", "tcp").Output()
	if nerr != nil {
		return nerr.Error()
	}
	all, cluster := map[string]int{}, map[string]int{}
	for _, l := range strings.Split(string(out), "\n") {
		f := strings.Fields(l) // TCP, local address, remote address, state, process
		if len(f) < 4 || f[0] != "TCP" {
			continue
		}
		all[f[3]]++
		if strings.HasPrefix(f[2], "10.213.") || strings.HasPrefix(f[2], "198.19.") {
			cluster[f[3]]++
		}
	}
	dynamic, _ := exec.Command("netsh.exe", "interface", "ipv4", "show", "dynamicport", "tcp").Output()
	excluded, _ := exec.Command("netsh.exe", "interface", "ipv4", "show", "excludedportrange", "tcp").Output()
	return fmt.Sprintf("connections by state: %v\nof them to the cluster: %v\n%s\n%s", all, cluster, bytes.TrimSpace(dynamic), bytes.TrimSpace(excluded))
}
