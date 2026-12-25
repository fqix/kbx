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

	"github.com/fqix/theseus/internal/tunctl"
)

// Theseus knows the interface by tunctl.InterfaceID, to keep its DNS server
// out of those it forwards other names to.
func TestInterfaceID(t *testing.T) {
	if id, err := windows.GUIDFromString(tunctl.InterfaceID); err != nil || id != interfaceID {
		t.Errorf("tunctl.InterfaceID = %s (%v), the interface has %s", tunctl.InterfaceID, err, interfaceID)
	}
}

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
