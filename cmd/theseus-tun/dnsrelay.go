package main

import (
	"net"
	"net/netip"
	"strconv"
	"sync"
	"time"

	"github.com/xjasonlyu/tun2socks/v2/core/adapter"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
)

// dnsRelay makes Theseus's DNS server, which listens on a port of its own,
// reachable on port 53 of an address on the interface: Windows asks DNS
// servers only there. Everything else goes to the TransportHandler.
type dnsRelay struct {
	adapter.TransportHandler
	addr   netip.Addr
	target string // where Theseus answers
}

func newDNSRelay(h adapter.TransportHandler, cidr netip.Prefix, port int) *dnsRelay {
	return &dnsRelay{TransportHandler: h, addr: dnsAddress(cidr), target: net.JoinHostPort("127.0.0.1", strconv.Itoa(port))}
}

// dnsAddress is one of the virtual addresses that devnet.Addresses leaves
// free, after those of the interface and of devnet.CheckName.
func dnsAddress(cidr netip.Prefix) netip.Addr { return cidr.Addr().Next().Next().Next() }

// dnsIdle is how long a conversation may pause. It is longer than Theseus
// takes to answer.
const dnsIdle = 15 * time.Second

func (r *dnsRelay) wants(id stack.TransportEndpointID) bool {
	ip, _ := netip.AddrFromSlice(id.LocalAddress.AsSlice())
	return ip == r.addr
}

// HandleTCP implements adapter.TransportHandler.
func (r *dnsRelay) HandleTCP(c adapter.TCPConn) {
	if !r.wants(c.ID()) {
		r.TransportHandler.HandleTCP(c)
		return
	}
	go r.relay("tcp4", c, c.ID().LocalPort)
}

// HandleUDP implements adapter.TransportHandler.
func (r *dnsRelay) HandleUDP(c adapter.UDPConn) {
	if !r.wants(c.ID()) {
		r.TransportHandler.HandleUDP(c)
		return
	}
	go r.relay("udp4", c, c.ID().LocalPort)
}

func (r *dnsRelay) relay(network string, c net.Conn, port uint16) {
	defer c.Close()
	if port != 53 {
		return
	}
	theirs, err := net.DialTimeout(network, r.target, dnsIdle)
	if err != nil {
		return
	}
	defer theirs.Close()
	var wg sync.WaitGroup
	carry := func(dst, src net.Conn) {
		// either end closes both, as a DNS client that has its answer is done
		defer c.Close()
		defer theirs.Close()
		buf := make([]byte, 64<<10) // for the largest datagram, which must not be split
		for {
			_ = src.SetReadDeadline(time.Now().Add(dnsIdle))
			n, err := src.Read(buf)
			if n > 0 {
				if _, err := dst.Write(buf[:n]); err != nil {
					return
				}
			}
			if err != nil {
				return
			}
		}
	}
	wg.Go(func() { carry(theirs, c) })
	wg.Go(func() { carry(c, theirs) })
	wg.Wait()
}
