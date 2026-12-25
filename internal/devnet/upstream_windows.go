package devnet

import (
	"fmt"
	"slices"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/fqix/theseus/internal/tunctl"
)

// systemServers returns the addresses of the computer's DNS servers, those of
// the network that Windows prefers first.
func systemServers() ([]string, error) {
	size := uint32(16 << 10)
	var buf []byte
	for {
		buf = make([]byte, size)
		err := windows.GetAdaptersAddresses(windows.AF_UNSPEC,
			windows.GAA_FLAG_SKIP_UNICAST|windows.GAA_FLAG_SKIP_ANYCAST|windows.GAA_FLAG_SKIP_MULTICAST|windows.GAA_FLAG_SKIP_FRIENDLY_NAME,
			0, (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])), &size)
		if err == nil {
			break
		}
		if err != windows.ERROR_BUFFER_OVERFLOW {
			return nil, fmt.Errorf("find the DNS servers: %w", err)
		}
	}
	type server struct {
		addr   string
		metric uint32
	}
	var found []server
	for a := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])); a != nil; a = a.Next {
		// not the cluster network's own interface, whose DNS server is Theseus
		if a.OperStatus != windows.IfOperStatusUp || strings.EqualFold(windows.BytePtrToString(a.AdapterName), tunctl.InterfaceID) {
			continue
		}
		for d := a.FirstDnsServerAddress; d != nil; d = d.Next {
			ip := d.Address.IP()
			// fec0::/10 are what Windows makes up for networks without a server
			if ip == nil || ip.To4() == nil && ip[0] == 0xfe {
				continue
			}
			metric := a.Ipv4Metric
			if ip.To4() == nil {
				metric = a.Ipv6Metric
			}
			found = append(found, server{ip.String(), metric})
		}
	}
	slices.SortStableFunc(found, func(a, b server) int { return int(a.metric) - int(b.metric) })
	var out []string
	for _, s := range found {
		if !slices.Contains(out, s.addr) {
			out = append(out, s.addr)
		}
	}
	return out, nil
}
