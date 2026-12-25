package main

import (
	"fmt"
	"log"
	"net"
	"net/netip"
	"path/filepath"
	"runtime"
	"time"
	"unsafe"

	"github.com/xjasonlyu/tun2socks/v2/core/adapter"
	"github.com/xjasonlyu/tun2socks/v2/core/device"
	"github.com/xjasonlyu/tun2socks/v2/core/device/tun"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	wgtun "golang.zx2c4.com/wireguard/tun"
	"gvisor.dev/gvisor/pkg/tcpip/stack"

	"github.com/fqix/theseus/internal/tunctl"
)

const (
	mtu           = 1500
	interfaceName = "Theseus"
)

// interfaceID is tunctl.InterfaceID.
var interfaceID = windows.GUID{Data1: 0x6f0c1b52, Data2: 0x7d0e, Data3: 0x4c39, Data4: [8]byte{0x9d, 0x55, 0x7e, 0x5e, 0x05, 0xff, 0xff, 0xff}}

// interfaceMetric puts the interface behind every other when Windows chooses
// whose DNS server to believe: it asks them all and waits for that of the
// interface with the lowest metric, and Windows gives a new interface like
// this one 5. Every name would then wait for Theseus (2 to 5 seconds for
// public ones, tried on Windows 11). The routes are not affected: no other
// interface has routes to these networks. The metric is that for IPv4 only:
// with the one for IPv6 raised as well, bare names take 2.7 seconds again.
const interfaceMetric = 9000

// windowsNetwork is a Wintun interface with its routes, and the rules that
// send the DNS queries for some domains to Theseus. Windows removes the
// interface when this process ends, however it does; the rules stay until the
// service starts again.
type windowsNetwork struct {
	dev   device.Device
	stack *stack.Stack
	dns   *dnsRules
	extra *sparingRoutes
}

func setUp(cfg tunctl.Config, h adapter.TransportHandler) (_ network, err error) {
	if err := checkPolicy(registry.LOCAL_MACHINE, policyKey); err != nil {
		return nil, err
	}
	existing, err := routes(0)
	if err != nil {
		return nil, err
	}
	if err := conflict(existing, append([]netip.Prefix{cfg.CIDR}, cfg.Routes...)); err != nil {
		return nil, err
	}
	if _, err := net.InterfaceByName(interfaceName); err == nil {
		return nil, fmt.Errorf("there is already a network interface %s", interfaceName)
	}
	wgtun.WintunTunnelType, wgtun.WintunStaticRequestedGUID = interfaceName, &interfaceID
	dev, err := tun.Open(interfaceName, mtu)
	if err != nil {
		return nil, err
	}
	route := func(command string) func(netip.Prefix) error {
		return func(p netip.Prefix) error {
			return netsh(command, "route", "prefix="+p.String(), "interface="+interfaceName, "store=active")
		}
	}
	n := &windowsNetwork{dev: dev, dns: &dnsRules{root: registry.LOCAL_MACHINE, path: rulesKey, server: dnsAddress(cfg.CIDR).String()},
		extra: &sparingRoutes{others: func() ([]netip.Prefix, error) { return othersRoutes(interfaceName) }, add: route("add"), remove: route("delete")}}
	defer func() {
		if err != nil {
			n.Close()
		}
	}()
	if n.stack, err = newStack(dev, newDNSRelay(h, cfg.CIDR, cfg.DNSPort)); err != nil {
		return nil, fmt.Errorf("create the network stack: %w", err)
	}
	for try := 0; ; try++ { // Windows takes a moment to bring IPv4 to the interface
		if err = netsh("set", "interface", "interface="+interfaceName, fmt.Sprintf("mtu=%d", mtu), fmt.Sprintf("metric=%d", interfaceMetric), "dadtransmits=0", "store=active"); err == nil {
			break
		}
		if try == 20 {
			return nil, err
		}
		time.Sleep(250 * time.Millisecond)
	}
	mask := net.IP(net.CIDRMask(cfg.CIDR.Bits(), 32)).String()
	// the route to the virtual addresses comes with the address
	if err := netsh("set", "address", "name="+interfaceName, "source=static", "address="+cfg.CIDR.Addr().Next().String(), "mask="+mask, "store=active"); err != nil {
		return nil, err
	}
	for _, p := range cfg.Routes {
		if err := route("add")(p); err != nil {
			return nil, err
		}
	}
	if cfg.Search != "" {
		if err := setDNSSuffix(interfaceID, cfg.Search, dnsAddress(cfg.CIDR).String()); err != nil {
			// only bare names need it, and it takes Windows 10 2004
			log.Print("bare names will not work: ", err)
		}
	}
	return n, nil
}

func netsh(args ...string) error {
	dir, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	return run(filepath.Join(dir, "netsh.exe"), append([]string{"interface", "ipv4"}, args...)...)
}

func (n *windowsNetwork) Name() string { return interfaceName }

func (n *windowsNetwork) SetZones(zones []string) ([]string, error) {
	defer reloadDNS()
	return n.dns.set(zones)
}

func (n *windowsNetwork) SetRoutes(l []netip.Prefix) []tunctl.SkippedRoute { return n.extra.set(l) }

func (n *windowsNetwork) Close() {
	n.dns.remove()
	n.dev.Close() // the routes and the DNS suffix go with it
	if n.stack != nil {
		n.stack.Close()
	}
	reloadDNS()
	for range 100 { // Theseus may connect to the next cluster right after this
		if _, err := net.InterfaceByName(interfaceName); err != nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	log.Printf("clean up: %s is still there", interfaceName)
}

// routes returns the networks in the computer's IPv4 routing table, without
// those that lead to the interface with the index except.
func routes(except int) ([]netip.Prefix, error) {
	var table *windows.MibIpForwardTable2
	if err := windows.GetIpForwardTable2(windows.AF_INET, &table); err != nil {
		return nil, fmt.Errorf("read the routing table: %w", err)
	}
	defer windows.FreeMibTable(unsafe.Pointer(table))
	var out []netip.Prefix
	for _, r := range table.Rows() {
		if r.DestinationPrefix.Prefix.Family != windows.AF_INET || except != 0 && int(r.InterfaceIndex) == except {
			continue
		}
		dst := (*windows.RawSockaddrInet4)(unsafe.Pointer(&r.DestinationPrefix.Prefix))
		out = append(out, netip.PrefixFrom(netip.AddrFrom4(dst.Addr), int(r.DestinationPrefix.PrefixLength)).Masked())
	}
	return out, nil
}

// dnsInterfaceSettings is DNS_INTERFACE_SETTINGS.
type dnsInterfaceSettings struct {
	version             uint32
	flags               uint64
	domain              *uint16
	nameServer          *uint16
	searchList          *uint16
	registrationEnabled uint32
	registerAdapterName uint32
	enableLLMNR         uint32
	queryAdapterName    uint32
	profileNameServer   *uint16
}

const (
	dnsSettingNameServer   = 0x02
	dnsSettingRegistration = 0x08 // that registrationEnabled is set
	dnsSettingDomain       = 0x20
)

var setInterfaceDNS = windows.NewLazySystemDLL("iphlpapi.dll").NewProc("SetInterfaceDnsSettings")

// setDNSSuffix sets the domain that completes bare names, and the DNS server
// to ask for the completed name. The rules send it there anyway, but Windows
// only completes a name at once with the domain of an interface that has a
// DNS server: without one it first waits for the answers it will not get by
// broadcast, 2.7 seconds for every name that is not in its cache (Windows 11).
func setDNSSuffix(id windows.GUID, domain, server string) error {
	if err := setInterfaceDNS.Find(); err != nil {
		return err
	}
	d, err := windows.UTF16PtrFromString(domain)
	if err != nil {
		return err
	}
	ns, err := windows.UTF16PtrFromString(server)
	if err != nil {
		return err
	}
	// registrationEnabled stays 0: with a DNS server, Windows would otherwise
	// tell the computer's own domain that it has the interface's address
	s := dnsInterfaceSettings{version: 1, flags: dnsSettingDomain | dnsSettingNameServer | dnsSettingRegistration, domain: d, nameServer: ns}
	// the GUID is passed by value: in two registers on ARM, by a pointer to it on x64
	var code uintptr
	if runtime.GOARCH == "arm64" {
		words := *(*[2]uintptr)(unsafe.Pointer(&id))
		code, _, _ = setInterfaceDNS.Call(words[0], words[1], uintptr(unsafe.Pointer(&s)))
	} else {
		code, _, _ = setInterfaceDNS.Call(uintptr(unsafe.Pointer(&id)), uintptr(unsafe.Pointer(&s)))
	}
	if code != 0 {
		return fmt.Errorf("set the interface's DNS suffix and server: %w", windows.Errno(code))
	}
	return nil
}
