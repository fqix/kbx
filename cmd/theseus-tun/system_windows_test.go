package main

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"slices"
	"strconv"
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
	fmt.Fprintln(&b, "search list", registryString(registry.LOCAL_MACHINE, tcpipKey, "SearchList"))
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

// otherPrograms resolves names as programs that use .NET do. A name that
// Windows does not remember has to be found at once: with a setting missing,
// Windows first waits 2.7 seconds for answers by broadcast before it completes
// a bare name with the interface's DNS suffix.
func otherPrograms(names ...string) error {
	for _, n := range names {
		out, err := exec.Command("powershell.exe", "-NoProfile", "-Command",
			"Clear-DnsClientCache; $t = [Diagnostics.Stopwatch]::StartNew(); $a = [Net.Dns]::GetHostAddresses('"+n+"')[0].ToString(); \"$a $($t.ElapsedMilliseconds)\"").CombinedOutput()
		addr, took, _ := strings.Cut(strings.TrimSpace(string(out)), " ")
		if err != nil || !strings.HasPrefix(addr, "198.19.") {
			return fmt.Errorf("%s: %s %w", n, out, err)
		}
		if ms, err := strconv.Atoi(took); err != nil || ms > 1500 {
			// how long it takes depends on the order Windows has the interfaces in
			state, _ := exec.Command("powershell.exe", "-NoProfile", "-Command",
				"Get-NetIPInterface | Where-Object ConnectionState -eq Connected | Sort-Object InterfaceMetric | Format-Table -AutoSize InterfaceAlias,AddressFamily,InterfaceMetric | Out-String -Width 200; Get-DnsClient | Format-Table -AutoSize InterfaceAlias,ConnectionSpecificSuffix,RegisterThisConnectionsAddress | Out-String -Width 200; Get-DnsClientServerAddress | Where-Object ServerAddresses | Format-Table -AutoSize InterfaceAlias,AddressFamily,ServerAddresses | Out-String -Width 200; (Get-DnsClientGlobalSetting | Format-List | Out-String).Trim()").CombinedOutput()
			return fmt.Errorf("%s was found after %s ms; the interfaces:\n%s", n, took, state)
		}
	}
	return nil
}
