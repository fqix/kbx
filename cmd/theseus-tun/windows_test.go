//go:build windows

package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func TestCommandLine(t *testing.T) {
	if windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("as administrator, these commands would do what they say")
	}
	const sid = "S-1-5-21-1004336348-1177238915-682003330-1001"
	for args, want := range map[string]string{
		"install":                 "--sid is required",
		"serve --sid S-1-1-0":     "--sid is required", // everyone
		"serve --sid x":           "--sid is required",
		"install --sid " + sid:    "needs an administrator",
		"uninstall":               "needs an administrator",
		"install --uid 501":       "unknown flag",
		"install --sid S-1-5-18 ": "--sid is required", // the system
	} {
		var out bytes.Buffer
		cmd := newRootCommand()
		cmd.SetArgs(strings.Fields(args))
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		if err := cmd.Execute(); err == nil || !strings.Contains(out.String(), want) {
			t.Errorf("%q: %v\n%s", args, err, &out)
		}
	}
}

func TestPersonalSID(t *testing.T) {
	for sid, want := range map[string]bool{
		"S-1-5-21-1004336348-1177238915-682003330-1001":  true,
		"S-1-12-1-1444141121-1190612345-1234567890-4321": true, // Entra ID
		"S-1-1-0": false, "S-1-5-18": false, "S-1-5-32-544": false, "S-1-5-21-1-2-3-1001)(A;;FA;;;WD": false,
	} {
		if personalSID.MatchString(sid) != want {
			t.Errorf("%s: want %v", sid, want)
		}
	}
}

func TestDNSRules(t *testing.T) {
	path := fmt.Sprintf(`Software\theseus-tun-test-%d`, os.Getpid())
	root := registry.Key(registry.CURRENT_USER)
	state := func() (out []string) {
		if err := eachRule(root, path, func(_ string, k registry.Key) {
			names, _, _ := k.GetStringsValue("Name")
			servers, _, _ := k.GetStringValue("GenericDNSServers")
			options, _, _ := k.GetIntegerValue("ConfigOptions")
			out = append(out, fmt.Sprint(names, servers, options))
		}); err != nil {
			t.Fatal(err)
		}
		slices.Sort(out)
		return out
	}
	r := &dnsRules{root: root, path: path, server: "198.19.0.3"}
	defer r.remove()
	if skipped, err := r.set([]string{"cluster.local", "com", "dev"}); err != nil || !slices.Equal(skipped, []string{"com"}) || !slices.Equal(state(), []string{"[.cluster.local .dev]198.19.0.38"}) {
		t.Fatalf("%q %v: %q", skipped, err, state())
	}
	var many []string
	for i := range 120 {
		many = append(many, fmt.Sprintf("ns-%d", i))
	}
	if _, err := r.set(many); err != nil || len(state()) != 3 {
		t.Errorf("%v: %q", err, state())
	}
	if _, err := r.set([]string{"dev"}); err != nil || !slices.Equal(state(), []string{"[.dev]198.19.0.38"}) {
		t.Errorf("%v: %q", err, state())
	}
	r.remove()
	if k, err := registry.OpenKey(root, path, registry.QUERY_VALUE); !errors.Is(err, registry.ErrNotExist) {
		k.Close()
		t.Error("our key was left behind")
	}

	if err := checkPolicy(root, path); err != nil {
		t.Errorf("without a policy: %v", err)
	}
	// rules of others stay, and their domains with them
	k, _, err := registry.CreateKey(root, path+`\{theirs}`, registry.SET_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	err = errors.Join(k.SetStringsValue("Name", []string{".dev"}), k.SetStringValue("GenericDNSServers", "10.0.0.1"), k.SetDWordValue("ConfigOptions", 8))
	k.Close()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := checkPolicy(root, path); err == nil || !strings.Contains(err.Error(), "decides which DNS servers") {
			t.Errorf("with a policy: %v", err)
		}
		_ = registry.DeleteKey(root, path+`\{theirs}`)
		if err := checkPolicy(root, path); err == nil || !strings.Contains(err.Error(), "empty registry key") {
			t.Errorf("with an empty policy: %v", err)
		}
		_ = registry.DeleteKey(root, path)
	}()
	if skipped, err := r.set([]string{"dev", "svc"}); err != nil || !slices.Equal(skipped, []string{"dev"}) || len(state()) != 2 {
		t.Errorf("%q %v: %q", skipped, err, state())
	}
	cleanUp(root, path) // killed, so that nothing was removed: the next one does it
	if !slices.Equal(state(), []string{"[.dev]10.0.0.18"}) {
		t.Errorf("after the clean-up: %q", state())
	}
}

// The search list is the computer's: after us it has to be as it was, and a
// computer where it means more than ours is left alone.
func TestSearchList(t *testing.T) {
	root := registry.Key(registry.CURRENT_USER)
	base := fmt.Sprintf(`Software\theseus-tun-test-%d`, os.Getpid())
	l := &searchList{root: root, tcpip: base + `\tcpip`, policy: base + `\policy`, state: base + `\service\SearchList`}
	for _, p := range []string{l.tcpip, l.policy} {
		k, _, err := registry.CreateKey(root, p, registry.SET_VALUE)
		if err != nil {
			t.Fatal(err)
		}
		k.Close()
	}
	defer func() {
		for _, p := range []string{l.state, base + `\service`, l.tcpip, l.policy, base} {
			_ = registry.DeleteKey(root, p)
		}
	}()
	list := func() string { return registryString(root, l.tcpip, "SearchList") }
	set := func(path, name, value string) {
		t.Helper()
		if err := setRegistryString(root, path, name, value); err != nil {
			t.Fatal(err)
		}
	}
	gone := func(when string) {
		t.Helper()
		if k, err := registry.OpenKey(root, l.state, registry.QUERY_VALUE); !errors.Is(err, registry.ErrNotExist) {
			k.Close()
			t.Errorf("%s: our note of what to remove was left behind", when)
		}
	}
	const domain = "team-a.svc.cluster.local"

	// no list: ours and the interfaces' suffixes, and nothing afterwards
	if err := l.add(domain, []string{"lan", domain, "LAN", "home.arpa"}); err != nil || list() != domain+",lan,home.arpa" {
		t.Fatalf("add without a list: %v, %q", err, list())
	}
	if err := l.remove(); err != nil || list() != "" {
		t.Errorf("after removing, the list is %q: %v", list(), err)
	}
	gone("after removing")

	// their list stays behind ours, and is theirs again afterwards
	set(l.tcpip, "SearchList", "corp.example.com,example.com")
	if err := l.add(domain, []string{"lan"}); err != nil || list() != domain+",corp.example.com,example.com" {
		t.Fatalf("add to their list: %v, %q", err, list())
	}
	// one that was killed leaves the list; the next one puts it right first
	if err := (&searchList{root: root, tcpip: l.tcpip, policy: l.policy, state: l.state}).add("team-b.svc.cluster.local", nil); err != nil || list() != "team-b.svc.cluster.local,corp.example.com,example.com" {
		t.Fatalf("add after a killed one: %v, %q", err, list())
	}
	// changed meanwhile: only ours goes
	set(l.tcpip, "SearchList", "team-b.svc.cluster.local,corp.example.com,new.example.com")
	if err := l.remove(); err != nil || list() != "corp.example.com,new.example.com" {
		t.Errorf("after removing from a changed list: %q, %v", list(), err)
	}
	gone("after removing from a changed list")
	set(l.tcpip, "SearchList", "")

	// changed where there was none: what we copied from the interfaces goes too
	if err := l.add(domain, []string{"lan", "home.arpa"}); err != nil {
		t.Fatal(err)
	}
	set(l.tcpip, "SearchList", domain+",lan,home.arpa,vpn.example.com")
	if err := l.remove(); err != nil || list() != "vpn.example.com" {
		t.Errorf("after removing where there was no list: %q, %v", list(), err)
	}
	set(l.tcpip, "SearchList", "")

	// a computer in a domain keeps completing names with its own domain
	set(l.tcpip, "Domain", "corp.example.com")
	if err := l.add(domain, nil); err == nil || list() != "" {
		t.Errorf("add on a computer in a domain: %v, %q", err, list())
	}
	gone("in a domain")
	set(l.tcpip, "Domain", "")

	// a group policy's list is the one Windows uses
	set(l.policy, "SearchList", "corp.example.com")
	if err := l.add(domain, nil); err == nil || list() != "" {
		t.Errorf("add with a group policy: %v, %q", err, list())
	}
	gone("with a group policy")
}

func TestWindowsRoutes(t *testing.T) {
	l, err := routes(0)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(l, netip.MustParsePrefix("127.0.0.0/8")) {
		t.Errorf("the loopback network is missing: %v", l)
	}
}

// Only the user may connect, whoever else finds the socket.
func TestSocket(t *testing.T) {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "run")
	if err := makeSocketDir(dir, u.User.Sid); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("unix", filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	out, err := exec.Command("icacls.exe", dir).CombinedOutput()
	if err != nil || strings.Contains(string(out), "Everyone") || strings.Contains(string(out), `BUILTIN\Users`) {
		t.Errorf("permissions: %s %v", out, err)
	}
	c, err := net.Dial("unix", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	s, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := checkUser(s, u.User.Sid); err != nil {
		t.Error(err)
	}
	other, err := windows.StringToSid("S-1-5-21-1-2-3-1001")
	if err != nil {
		t.Fatal(err)
	}
	if err := checkUser(s, other); err == nil || !strings.Contains(err.Error(), "it is from user") {
		t.Errorf("another user: %v", err)
	}
}

// Theseus closes a connection as soon as the cluster's side has: what it sent
// must arrive all the same, and the check must still find out who it was.
func TestSocketBurst(t *testing.T) {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("unix", filepath.Join(t.TempDir(), "s"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	const count = 500
	results := make(chan error, 2*count)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				if err := checkUser(c, u.User.Sid); err != nil {
					results <- err
					return
				}
				if b, err := io.ReadAll(c); err != nil || string(b) != "hello" {
					results <- fmt.Errorf("got %q: %w", b, err)
					return
				}
				results <- nil
			}()
		}
	}()
	for range count {
		go func() {
			c, err := net.Dial("unix", l.Addr().String())
			if err == nil {
				_, err = io.WriteString(c, "hello")
				c.Close()
			}
			if err != nil {
				results <- fmt.Errorf("connect: %w", err)
			}
		}()
	}
	for range count {
		select {
		case err := <-results:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("a connection never arrived")
		}
	}
}
