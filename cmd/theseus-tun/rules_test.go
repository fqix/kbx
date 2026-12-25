package main

import (
	"net/netip"
	"strings"
	"testing"

	"github.com/fqix/theseus/internal/tunctl"
)

func prefixes(s string) []netip.Prefix {
	var out []netip.Prefix
	for f := range strings.FieldsSeq(s) {
		out = append(out, netip.MustParsePrefix(f))
	}
	return out
}

func TestValidate(t *testing.T) {
	for cidr, ok := range map[string]bool{
		"198.19.0.0/16": true, "10.96.0.0/12": true, "10.244.0.0/16": true, "172.20.0.0/16": true, "100.64.0.0/16": true, "192.168.8.0/24": true,
		"0.0.0.0/0": false, "0.0.0.0/1": false, "10.0.0.0/8": false, "8.8.8.0/24": false, "172.0.0.0/12": false, "198.0.0.0/12": false,
		"127.0.0.0/16": false, "169.254.0.0/16": false, "224.0.0.0/16": false, "10.1.2.3/16": false, "10.1.2.3/32": false, "fd00::/16": false,
	} {
		cfg := tunctl.Config{CIDR: netip.MustParsePrefix("198.19.0.0/16"), Routes: prefixes(cidr), DNSPort: 5353}
		if err := validate(cfg); (err == nil) != ok {
			t.Errorf("%s: %v", cidr, err)
		}
	}
	if validate(tunctl.Config{DNSPort: 5353}) == nil {
		t.Error("no CIDR was allowed")
	}
	if validate(tunctl.Config{CIDR: netip.MustParsePrefix("198.19.0.0/16"), DNSPort: 53}) == nil {
		t.Error("DNS port 53 was allowed")
	}
	for search, ok := range map[string]bool{"": true, "team-a.svc.cluster.local": true, "example.com": false, "svc.cluster.local": false,
		"a.b.svc.cluster.local": false, "a.svc.cluster.local ~.": false, "-a.svc.cluster.local": false} {
		if err := validate(tunctl.Config{CIDR: netip.MustParsePrefix("198.19.0.0/16"), DNSPort: 5353, Search: search}); (err == nil) != ok {
			t.Errorf("search %q: %v", search, err)
		}
	}
}

func TestConflict(t *testing.T) {
	// with Clash's TUN on: it splits the internet into large networks
	existing := prefixes("0.0.0.0/0 1.0.0.0/8 2.0.0.0/7 64.0.0.0/2 128.0.0.0/1 198.18.0.0/16 127.0.0.0/8 192.168.1.0/24 192.168.1.7/32")
	for want, ok := range map[string]bool{"198.19.0.0/16": true, "10.244.0.0/16": true, "198.18.0.0/16": false, "198.18.0.0/15": false, "192.168.0.0/16": false, "192.168.1.0/28": false} {
		if err := conflict(existing, prefixes(want)); (err == nil) != ok {
			t.Errorf("%s: %v", want, err)
		}
	}
	// a company VPN with all of 10.0.0.0/8, and Clash with a larger range
	if conflict(prefixes("10.0.0.0/8"), prefixes("10.244.0.0/16")) == nil || conflict(prefixes("198.18.0.0/15"), prefixes("198.19.0.0/16")) == nil {
		t.Error("a network inside a routed one was allowed")
	}
}

func TestAllowedZone(t *testing.T) {
	for z, ok := range map[string]bool{"dev": true, "svc": true, "cluster.local": true, "order-api": true, "0a": true,
		"com": false, "local": false, "github.com": false, "": false, ".": false, "..": false, "../x": false, "a/b": false, "a.b.c": false, "-a": false, "A": false, strings.Repeat("a", 64): false} {
		if allowedZone(z) != ok {
			t.Errorf("%q: %v", z, !ok)
		}
	}
}

func TestToMany(t *testing.T) {
	cidr := netip.MustParsePrefix("198.19.0.0/16")
	for ip, want := range map[string]bool{
		"198.19.255.255": true, "255.255.255.255": true, "224.0.0.251": true, "239.255.255.250": true,
		"198.19.0.10": false, "198.19.1.255": false, "10.213.0.6": false,
	} {
		if toMany(netip.MustParseAddr(ip), cidr) != want {
			t.Errorf("%s: want %v", ip, want)
		}
	}
	if !toMany(netip.MustParseAddr("198.19.0.127"), netip.MustParsePrefix("198.19.0.0/25")) {
		t.Error("the broadcast address of a smaller network was not recognized")
	}
}
