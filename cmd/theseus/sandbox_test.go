package main

import (
	"strings"
	"testing"
)

func TestSandboxBlocked(t *testing.T) {
	for _, c := range []struct {
		restrict, label string
		want            bool
	}{
		{"1\n", "unconfined\n", true},                      // Ubuntu 24.04, a copy without a profile
		{"1\n", "theseus-desktop (unconfined)\n", false},   // the .deb's profile
		{"1\n", "theseus-uid1000 (unconfined)\x00", false}, // one the user added
		{"0\n", "unconfined\n", false},                     // the restriction is off
		{"", "unconfined\n", false},                        // no such restriction (Debian, Fedora)
		{"1\n", "", false},                                 // AppArmor is off
	} {
		if got := sandboxBlocked(c.restrict, c.label); got != c.want {
			t.Errorf("sandboxBlocked(%q, %q) = %v, want %v", c.restrict, c.label, got, c.want)
		}
	}
}

// The commands are pasted into a shell as root: only for paths that mean
// themselves there and in the profile.
func TestSandboxHelp(t *testing.T) {
	help := sandboxHelp("/home/dana/.local/share/theseus/theseus", 1000)
	for _, want := range []string{
		`'profile theseus-uid1000 "/home/dana/.local/share/theseus/theseus" flags=(unconfined) {'`,
		"sudo tee /etc/apparmor.d/theseus-uid1000\n",
		"sudo apparmor_parser -r /etc/apparmor.d/theseus-uid1000\n",
	} {
		if !strings.Contains(help, want) {
			t.Errorf("help lacks %q:\n%s", want, help)
		}
	}
	for _, exe := range []string{"/home/dana/Bob's apps/theseus", "/opt/the*/theseus", `/opt/a"b/theseus`, "/opt/$(id)/theseus", "/opt/{a,b}/theseus", "/opt/a\nb/theseus"} {
		help := sandboxHelp(exe, 1000)
		if strings.Contains(help, "sudo") || !strings.Contains(help, exe) {
			t.Errorf("help for %q gives commands or leaves the path out:\n%s", exe, help)
		}
	}
}
