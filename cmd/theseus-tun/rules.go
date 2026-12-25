package main

import (
	"fmt"
	"log"
	"net/netip"
	"regexp"
	"slices"

	"github.com/fqix/theseus/internal/tunctl"
)

// conflict returns an error when one of the networks overlaps with a route
// that something else on the computer has.
func conflict(existing, want []netip.Prefix) error {
	for _, w := range want {
		if e, ok := usedBy(existing, w); ok {
			return fmt.Errorf("the network %s is already in use on this computer: there is a route to %s", w, e)
		}
	}
	return nil
}

// usedBy returns the route that a network overlaps with. Very large ones do
// not count: they are how VPNs take over all traffic, and a smaller network
// goes first.
func usedBy(existing []netip.Prefix, w netip.Prefix) (netip.Prefix, bool) {
	i := slices.IndexFunc(existing, func(e netip.Prefix) bool { return e.Bits() >= 8 && e.Overlaps(w) })
	if i < 0 {
		return netip.Prefix{}, false
	}
	return existing[i], true
}

// sparingRoutes are routes to the interface that are there only as long as
// nothing else on the computer uses their networks.
type sparingRoutes struct {
	others      func() ([]netip.Prefix, error) // the routes to other interfaces
	add, remove func(netip.Prefix) error
	have        map[netip.Prefix]bool
}

func (r *sparingRoutes) set(want []netip.Prefix) (skipped []tunctl.SkippedRoute) {
	others, err := r.others()
	keep := map[netip.Prefix]bool{}
	for _, p := range want {
		if err != nil {
			skipped = append(skipped, tunctl.SkippedRoute{Network: p, Error: err.Error()})
		} else if e, ok := usedBy(others, p); ok {
			skipped = append(skipped, tunctl.SkippedRoute{Network: p, Used: e})
		} else {
			keep[p] = true
		}
	}
	for p := range r.have {
		if keep[p] {
			continue
		}
		if err := r.remove(p); err != nil {
			log.Print("remove a route: ", err) // it goes with the interface, or did already
		}
		delete(r.have, p)
	}
	if r.have == nil {
		r.have = map[netip.Prefix]bool{}
	}
	for _, p := range want {
		if !keep[p] || r.have[p] {
			continue
		}
		if err := r.add(p); err != nil {
			skipped = append(skipped, tunctl.SkippedRoute{Network: p, Error: err.Error()})
			continue
		}
		r.have[p] = true
	}
	return skipped
}

var zoneRE = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)

// neverZones are domains that programs depend on outside of any cluster.
var neverZones = []string{"arpa", "cn", "com", "edu", "gov", "io", "lan", "local", "localhost", "net", "org"}

// clusterZone is the cluster's own DNS domain.
const clusterZone = "cluster.local"

// allowedZone reports whether a DNS domain can be the cluster's: its own, or
// the name of a namespace or Service, which have no dots.
func allowedZone(z string) bool {
	return z == clusterZone || zoneRE.MatchString(z) && !slices.Contains(neverZones, z)
}

// searchRE matches the domain of a namespace's Services.
var searchRE = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?\.svc\.cluster\.local$`)
