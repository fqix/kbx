package main

import (
	endian "encoding/binary"
	"fmt"
	"log"
	"net"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/xjasonlyu/tun2socks/v2/core/adapter"
	"github.com/xjasonlyu/tun2socks/v2/core/device"
	"github.com/xjasonlyu/tun2socks/v2/core/device/tun"
	"gvisor.dev/gvisor/pkg/tcpip/stack"

	"github.com/fqix/theseus/internal/tunctl"
)

const (
	mtu           = 1500
	interfaceName = "theseus0"
	// maxDomains is how many domains systemd-resolved takes for an interface.
	maxDomains = 256
)

// linuxNetwork is a TUN interface with its routes, and the settings by which
// systemd-resolved sends the DNS queries for some domains to Theseus. All of
// them belong to the interface, which goes when this process closes it or
// ends. Nothing else on the computer is changed.
type linuxNetwork struct {
	dev    device.Device
	stack  *stack.Stack
	search string // see tunctl.Config
	extra  *sparingRoutes
}

func setUp(cfg tunctl.Config, h adapter.TransportHandler) (_ network, err error) {
	conf, err := os.ReadFile("/etc/resolv.conf")
	if err != nil {
		return nil, err
	}
	if server := nameserver(string(conf)); !isResolved(server) {
		return nil, fmt.Errorf("programs on this computer ask the DNS server %q, not systemd-resolved, which is needed to send only the cluster's names to Theseus: "+
			"enable the systemd-resolved service and make /etc/resolv.conf a link to /run/systemd/resolve/stub-resolv.conf", server)
	}
	existing, err := routes(0)
	if err != nil {
		return nil, err
	}
	if err := conflict(existing, append([]netip.Prefix{cfg.CIDR}, cfg.Routes...)); err != nil {
		return nil, err
	}
	if exists() { // opening it would take it over
		return nil, fmt.Errorf("there is already a network interface %s", interfaceName)
	}
	dev, err := tun.Open(interfaceName, mtu)
	if err != nil {
		return nil, err
	}
	route := func(command string) func(netip.Prefix) error {
		return func(p netip.Prefix) error { return run("ip", "route", command, p.String(), "dev", interfaceName) }
	}
	n := &linuxNetwork{dev: dev, search: cfg.Search,
		extra: &sparingRoutes{others: func() ([]netip.Prefix, error) { return othersRoutes(interfaceName) }, add: route("add"), remove: route("del")}}
	defer func() {
		if err != nil {
			n.Close()
		}
	}()
	if n.stack, err = newStack(dev, h); err != nil {
		return nil, fmt.Errorf("create the network stack: %w", err)
	}
	// no IPv6 address; it fails where the kernel has no IPv6, and none is needed
	_ = run("ip", "link", "set", "dev", interfaceName, "addrgenmode", "none")
	commands := [][]string{
		// the route to the virtual addresses comes with the address
		{"ip", "address", "add", netip.PrefixFrom(cfg.CIDR.Addr().Next(), cfg.CIDR.Bits()).String(), "dev", interfaceName},
		{"ip", "link", "set", "dev", interfaceName, "up"},
	}
	for _, c := range commands {
		if err := run(c[0], c[1:]...); err != nil {
			return nil, err
		}
	}
	for _, p := range cfg.Routes {
		if err := route("add")(p); err != nil {
			return nil, err
		}
	}
	if err := whenKnown("dns", interfaceName, net.JoinHostPort("127.0.0.1", strconv.Itoa(cfg.DNSPort))); err != nil {
		return nil, err
	}
	for _, setting := range []string{"default-route", "dnssec", "dnsovertls", "llmnr", "mdns"} {
		if err := run("resolvectl", setting, interfaceName, "no"); err != nil {
			return nil, err
		}
	}
	return n, nil
}

// whenKnown runs resolvectl for a new interface, which systemd-resolved takes
// a moment to notice.
func whenKnown(args ...string) error {
	var err error
	for range 20 {
		if err = run("resolvectl", args...); err == nil {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return err
}

func (n *linuxNetwork) Name() string { return interfaceName }

func (n *linuxNetwork) SetZones(zones []string) ([]string, error) {
	domains, skipped := resolvedDomains(n.search, zones)
	set := func() error { return run("resolvectl", append([]string{"domain", interfaceName}, domains...)...) }
	err := set()
	if err != nil {
		// the domains from before count for the limit as well until the new ones are set
		if err = run("resolvectl", "domain", interfaceName, ""); err == nil {
			err = set()
		}
	}
	return skipped, err
}

func (n *linuxNetwork) SetRoutes(l []netip.Prefix) []tunctl.SkippedRoute { return n.extra.set(l) }

// resolvedDomains returns the arguments of resolvectl domain for DNS domains,
// and those of them that are left out. A ~ says that a domain is only for
// choosing the DNS server. Without one it also completes bare names, which
// systemd-resolved never asks a DNS server for as they are.
func resolvedDomains(search string, zones []string) (domains, skipped []string) {
	if search != "" {
		domains = append(domains, search)
	}
	add := func(z string) {
		if !allowedZone(z) || len(domains) == maxDomains {
			skipped = append(skipped, z)
			return
		}
		domains = append(domains, "~"+z)
	}
	isMain := func(z string) bool { return z == "cluster.local" || z == "svc" }
	for _, z := range zones { // these work for every namespace, so they must not be left out
		if isMain(z) {
			add(z)
		}
	}
	for _, z := range zones {
		if !isMain(z) {
			add(z)
		}
	}
	return domains, skipped
}

func (n *linuxNetwork) Close() {
	if exists() { // see cleanUpAll
		if err := run("resolvectl", "revert", interfaceName); err != nil {
			log.Print("clean up: ", err)
		}
	}
	if n.stack == nil {
		n.dev.Close()
	} else {
		n.stack.Close()
		// This also closes the device, whose routes and DNS settings go with it.
		// It must come from here, after the stack has stopped waiting for
		// packets: until then, the kernel keeps the interface.
		for id := range n.stack.NICInfo() {
			if err := n.stack.RemoveNIC(id); err != nil {
				log.Print("clean up: ", err)
			}
		}
	}
	for range 50 {
		if !exists() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	log.Printf("clean up: %s is still there", interfaceName)
}

func exists() bool {
	_, err := net.InterfaceByName(interfaceName)
	return err == nil
}

// isResolved reports whether a DNS server is systemd-resolved.
func isResolved(server string) bool {
	return slices.Contains([]string{"127.0.0.53", "127.0.0.54"}, server)
}

// nameserver returns the DNS server that programs ask first, by the contents
// of /etc/resolv.conf, or "".
func nameserver(resolvConf string) string {
	for line := range strings.Lines(resolvConf) {
		if f := strings.Fields(line); len(f) >= 2 && f[0] == "nameserver" {
			return f[1]
		}
	}
	return ""
}

// routes returns the networks in the computer's IPv4 routing tables, also in
// those that VPNs have for themselves, without those that lead to the
// interface with the index except.
func routes(except int) ([]netip.Prefix, error) {
	rib, err := syscall.NetlinkRIB(syscall.RTM_GETROUTE, syscall.AF_INET)
	if err != nil {
		return nil, fmt.Errorf("read the routing table: %w", err)
	}
	msgs, err := syscall.ParseNetlinkMessage(rib)
	if err != nil {
		return nil, fmt.Errorf("read the routing table: %w", err)
	}
	var out []netip.Prefix
	for _, m := range msgs {
		if m.Header.Type != syscall.RTM_NEWROUTE || len(m.Data) < syscall.SizeofRtMsg {
			continue
		}
		attrs, err := syscall.ParseNetlinkRouteAttr(&m)
		if err != nil {
			return nil, fmt.Errorf("read the routing table: %w", err)
		}
		bits := int(m.Data[1]) // rtm_dst_len
		if except != 0 && slices.ContainsFunc(attrs, func(a syscall.NetlinkRouteAttr) bool {
			return a.Attr.Type == syscall.RTA_OIF && len(a.Value) == 4 && int(endian.NativeEndian.Uint32(a.Value)) == except
		}) {
			continue
		}
		for _, a := range attrs {
			if a.Attr.Type == syscall.RTA_DST && len(a.Value) == 4 {
				out = append(out, netip.PrefixFrom(netip.AddrFrom4([4]byte(a.Value)), bits).Masked())
			}
		}
	}
	return out, nil
}

const resolvedConf = "/run/systemd/resolve/stub-resolv.conf"

// cleanUpAll removes what a service that was killed left behind. Its interface
// went with it, but systemd-resolved does not write its resolv.conf again then,
// which still has our search domain. It does so when the settings of an
// interface are reverted.
func cleanUpAll() {
	b, err := os.ReadFile(resolvedConf)
	if err != nil || !searchesCluster(string(b)) || exists() {
		return
	}
	dev, err := tun.Open(interfaceName, mtu)
	if err == nil {
		err = whenKnown("revert", interfaceName)
		dev.Close()
	}
	if err != nil {
		log.Print("clean up: ", err)
	}
}

// searchesCluster reports whether a resolv.conf completes names with the
// domain of a namespace.
func searchesCluster(resolvConf string) bool {
	for line := range strings.Lines(resolvConf) {
		if f := strings.Fields(line); len(f) > 0 && f[0] == "search" && slices.ContainsFunc(f[1:], searchRE.MatchString) {
			return true
		}
	}
	return false
}
