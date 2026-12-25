package main

import (
	"fmt"
	"net/netip"
	"regexp"
	"slices"
)

// privateNetworks are those that no public site has an address in.
var privateNetworks = []netip.Prefix{
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("100.64.0.0/10"), // shared by carriers, and by some clusters
	netip.MustParsePrefix("198.18.0.0/15"), // for benchmarks
}

func validateNetwork(p netip.Prefix) error {
	if !p.IsValid() || !p.Addr().Is4() || p != p.Masked() {
		return fmt.Errorf("%s is not an IPv4 network", p)
	}
	if p.Bits() < 12 || p.Bits() > 28 {
		return fmt.Errorf("the network %s is too large or too small: it needs a prefix of 12 to 28 bits", p)
	}
	if !slices.ContainsFunc(privateNetworks, func(n netip.Prefix) bool { return n.Contains(p.Addr()) && n.Bits() <= p.Bits() }) {
		return fmt.Errorf("%s is not a private network", p)
	}
	return nil
}

// conflict returns an error when one of the networks overlaps with a route
// that something else on the computer has. Very large ones do not count: they
// are how VPNs take over all traffic, and a smaller network goes first.
func conflict(existing, want []netip.Prefix) error {
	for _, w := range want {
		for _, e := range existing {
			if e.Bits() >= 8 && e.Overlaps(w) {
				return fmt.Errorf("the network %s is already in use on this computer: there is a route to %s", w, e)
			}
		}
	}
	return nil
}

var zoneRE = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)

// neverZones are domains that programs depend on outside of any cluster.
var neverZones = []string{"arpa", "cn", "com", "edu", "gov", "io", "lan", "local", "localhost", "net", "org"}

// allowedZone reports whether a DNS domain can be the cluster's: its own, or
// the name of a namespace or Service, which have no dots.
func allowedZone(z string) bool {
	return z == "cluster.local" || zoneRE.MatchString(z) && !slices.Contains(neverZones, z)
}

// searchRE matches the domain of a namespace's Services.
var searchRE = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?\.svc\.cluster\.local$`)
