package tunctl

import (
	"fmt"
	"net/netip"
	"slices"
)

// MinBits is how long the prefix of a network must be at least.
const MinBits = 12

// privateNetworks are those that no public site has an address in.
var privateNetworks = []netip.Prefix{
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("100.64.0.0/10"), // shared by carriers, and by some clusters
	netip.MustParsePrefix("198.18.0.0/15"), // for benchmarks
}

// ValidateNetwork returns an error if theseus-tun does not take a network over:
// one that is not private, or too large to be that of a cluster. It can be as
// small as a single address.
func ValidateNetwork(p netip.Prefix) error {
	if !p.IsValid() || !p.Addr().Is4() || p != p.Masked() {
		return fmt.Errorf("%s is not an IPv4 network", p)
	}
	if p.Bits() < MinBits {
		return fmt.Errorf("the network %s is too large: it needs a prefix of at least %d bits", p, MinBits)
	}
	if !slices.ContainsFunc(privateNetworks, func(n netip.Prefix) bool { return n.Contains(p.Addr()) && n.Bits() <= p.Bits() }) {
		return fmt.Errorf("%s is not a private network", p)
	}
	return nil
}
