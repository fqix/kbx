//go:build linux

package main

import (
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestResolvConf(t *testing.T) {
	for conf, want := range map[string][2]bool{
		"nameserver 127.0.0.53\noptions edns0 trust-ad\nsearch dev.svc.cluster.local corp.test\n": {true, true},
		"# nameserver 127.0.0.53\nnameserver 10.0.0.1\nnameserver 127.0.0.53\nsearch corp.test\n": {false, false},
		"search lan\nnameserver 127.0.0.54": {true, false},
		"":                                  {false, false},
	} {
		if got := [2]bool{isResolved(nameserver(conf)), searchesCluster(conf)}; got != want {
			t.Errorf("%q: got %v, want %v", conf, got, want)
		}
	}
}

func TestResolvedDomains(t *testing.T) {
	d, skipped := resolvedDomains("dev.svc.cluster.local", []string{"com", "prod", "svc"})
	if !slices.Equal(d, []string{"dev.svc.cluster.local", "~svc", "~prod"}) || !slices.Equal(skipped, []string{"com"}) {
		t.Errorf("%q, skipped %q", d, skipped)
	}
	many := []string{"svc", "cluster.local"}
	for i := range 300 {
		many = append([]string{fmt.Sprintf("a%d", i)}, many...)
	}
	d, skipped = resolvedDomains("dev.svc.cluster.local", many)
	if len(d) != maxDomains || len(d)+len(skipped) != len(many)+1 || !slices.Contains(d, "~svc") || !slices.Contains(d, "~cluster.local") {
		t.Errorf("%d domains, skipped %d: %q", len(d), len(skipped), d[:4])
	}
}

func TestRoutes(t *testing.T) {
	l, err := routes(0)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(l, netip.MustParsePrefix("127.0.0.0/8")) || !slices.Contains(l, netip.MustParsePrefix("127.0.0.1/32")) {
		t.Errorf("the loopback network is missing: %v", l)
	}
}

func TestUnit(t *testing.T) {
	if !strings.Contains(string(unitFor(1000)), "\nExecStart="+binary+" serve --uid 1000\n") {
		t.Errorf("%s", unitFor(1000))
	}
	analyze, err := exec.LookPath("systemd-analyze")
	if err != nil {
		t.Skip("systemd is not installed")
	}
	// with a program that exists, and by itself
	body := strings.NewReplacer(binary, "/bin/true", "After=systemd-resolved.service\n", "").Replace(string(unitFor(1000)))
	f := filepath.Join(t.TempDir(), "x.service")
	if err := os.WriteFile(f, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(analyze, "verify", "--man=no", f).CombinedOutput(); err != nil || strings.Contains(string(out), "x.service") {
		t.Errorf("%v: %s", err, out)
	}
}
