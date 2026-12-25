package main

import (
	"errors"
	"fmt"
	"io/fs"
	"log"
	"maps"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/xjasonlyu/tun2socks/v2/core/adapter"
	"github.com/xjasonlyu/tun2socks/v2/core/device"
	"github.com/xjasonlyu/tun2socks/v2/core/device/tun"
	"golang.org/x/net/route"
	"gvisor.dev/gvisor/pkg/tcpip/stack"

	"github.com/fqix/theseus/internal/tunctl"
)

const mtu = 1500

// darwinNetwork is a utun interface with its routes, and the files that send
// the DNS queries for some domains to Theseus.
type darwinNetwork struct {
	name  string
	dev   device.Device
	stack *stack.Stack
	dns   *resolverFiles
	extra *sparingRoutes
}

func setUp(cfg tunctl.Config, h adapter.TransportHandler) (_ network, err error) {
	want := append([]netip.Prefix{cfg.CIDR}, cfg.Routes...)
	existing, err := routes(0)
	if err != nil {
		return nil, err
	}
	if err := conflict(existing, want); err != nil {
		return nil, err
	}
	dev, err := tun.Open("utun", mtu)
	if err != nil {
		return nil, err
	}
	n := &darwinNetwork{name: dev.Name(), dev: dev, dns: &resolverFiles{dir: resolverDir, port: cfg.DNSPort}}
	route := func(command string) func(netip.Prefix) error {
		return func(p netip.Prefix) error {
			return run("/sbin/route", "-n", command, "-net", p.String(), "-interface", n.name)
		}
	}
	n.extra = &sparingRoutes{others: func() ([]netip.Prefix, error) { return othersRoutes(n.name) }, add: route("add"), remove: route("delete")}
	defer func() {
		if err != nil {
			n.Close()
		}
	}()
	if n.stack, err = newStack(dev, h); err != nil {
		return nil, fmt.Errorf("create the network stack: %w", err)
	}
	addr := cfg.CIDR.Addr().Next().String()
	// with the mask of the virtual addresses: left to itself, macOS takes the one of the address's
	// class, and what it sends to all computers of that network would not be recognized as such
	mask := net.IP(net.CIDRMask(cfg.CIDR.Bits(), 32)).String()
	if err := run("/sbin/ifconfig", n.name, "inet", addr, addr, "netmask", mask, "up"); err != nil {
		return nil, err
	}
	for _, p := range want {
		if err := route("add")(p); err != nil {
			return nil, err
		}
	}
	return n, nil
}

func (n *darwinNetwork) Name() string { return n.name }

func (n *darwinNetwork) SetZones(zones []string) ([]string, error) { return n.dns.set(zones) }

func (n *darwinNetwork) SetRoutes(l []netip.Prefix) []tunctl.SkippedRoute { return n.extra.set(l) }

func (n *darwinNetwork) Close() {
	n.dns.remove()
	n.dev.Close() // the routes go with it
	if n.stack != nil {
		n.stack.Close()
	}
}

// routes returns the networks in the computer's IPv4 routing table, without
// those that lead to the interface with the index except.
func routes(except int) ([]netip.Prefix, error) {
	rib, err := route.FetchRIB(syscall.AF_INET, route.RIBTypeRoute, 0)
	if err != nil {
		return nil, fmt.Errorf("read the routing table: %w", err)
	}
	msgs, err := route.ParseRIB(route.RIBTypeRoute, rib)
	if err != nil {
		return nil, fmt.Errorf("read the routing table: %w", err)
	}
	var out []netip.Prefix
	for _, m := range msgs {
		r, ok := m.(*route.RouteMessage)
		if !ok || len(r.Addrs) <= syscall.RTAX_NETMASK || except != 0 && r.Index == except {
			continue
		}
		if r.Flags&syscall.RTF_WASCLONED != 0 {
			// macOS makes one from another route for each address that a program connects to
			continue
		}
		dst, ok := r.Addrs[syscall.RTAX_DST].(*route.Inet4Addr)
		if !ok {
			continue
		}
		bits := 32
		if r.Flags&syscall.RTF_HOST == 0 {
			bits = 0
			if mask, ok := r.Addrs[syscall.RTAX_NETMASK].(*route.Inet4Addr); ok {
				for _, b := range mask.IP {
					for ; b != 0; b <<= 1 {
						bits++
					}
				}
			}
		}
		out = append(out, netip.PrefixFrom(netip.AddrFrom4(dst.IP), bits).Masked())
	}
	return out, nil
}

const (
	resolverDir = "/etc/resolver"
	// marker starts our files, so that no others are ever removed.
	marker = "# Written by theseus-tun, which removes it again.\n"
)

// resolverFiles are the files in /etc/resolver (see resolver(5)), one for each domain.
type resolverFiles struct {
	dir     string
	port    int
	zones   map[string]bool // that have a file
	madeDir bool
}

func (r *resolverFiles) path(zone string) string { return filepath.Join(r.dir, zone) }

func (r *resolverFiles) set(zones []string) (skipped []string, err error) {
	want := map[string]bool{}
	for _, z := range zones {
		if !allowedZone(z) {
			skipped = append(skipped, z)
			continue
		}
		want[z] = true
	}
	for z := range r.zones {
		if !want[z] {
			if err := os.Remove(r.path(z)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return nil, err
			}
			delete(r.zones, z)
		}
	}
	if r.zones == nil {
		r.zones = map[string]bool{}
		err := os.Mkdir(r.dir, 0o755)
		if err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
		r.madeDir = err == nil
	}
	body := fmt.Sprintf("%snameserver 127.0.0.1\nport %d\n", marker, r.port)
	for _, z := range writeOrder(want) {
		if r.zones[z] {
			continue
		}
		// O_EXCL: a file that is there already is someone else's
		f, err := os.OpenFile(r.path(z), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if errors.Is(err, fs.ErrExist) {
			skipped = append(skipped, z)
			continue
		}
		if err != nil {
			return nil, err
		}
		r.zones[z] = true
		_, err = f.WriteString(body)
		if err := errors.Join(err, f.Close()); err != nil {
			return nil, err
		}
	}
	return skipped, nil
}

// writeOrder returns the domains with the cluster's own last. macOS reads the
// directory at the first change and then at most every 0.1 seconds, so also
// when only some of the files are there. Theseus takes a name in the cluster's
// domain (devnet.CheckName) that is found for the sign that all of them are.
func writeOrder(zones map[string]bool) []string {
	l := slices.Sorted(maps.Keys(zones))
	if i := slices.Index(l, clusterZone); i >= 0 {
		l = append(slices.Delete(l, i, i+1), clusterZone)
	}
	return l
}

func (r *resolverFiles) remove() {
	for z := range r.zones {
		if err := os.Remove(r.path(z)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			log.Print("clean up: ", err)
		}
	}
	if r.madeDir {
		_ = os.Remove(r.dir) // fails when something else has put a file there
	}
	r.zones, r.madeDir = nil, false
}

func cleanUpAll() { cleanUp(resolverDir) }

// cleanUp removes the files that a service that was killed left behind. Its
// interface and routes went with it.
func cleanUp(dir string) {
	files, _ := filepath.Glob(filepath.Join(dir, "*"))
	for _, f := range files {
		if b, err := os.ReadFile(f); err == nil && strings.HasPrefix(string(b), marker) {
			if err := os.Remove(f); err != nil {
				log.Print("clean up: ", err)
			}
		}
	}
}
