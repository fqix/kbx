package main

import (
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/xjasonlyu/tun2socks/v2/core/adapter"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
)

// others counts the connections that are not for the DNS server.
type others struct {
	tcp, udp chan stack.TransportEndpointID
}

func (o others) HandleTCP(c adapter.TCPConn) { o.tcp <- c.ID(); c.Close() }
func (o others) HandleUDP(c adapter.UDPConn) { o.udp <- c.ID(); c.Close() }

// listenDNS listens on the same port for UDP and TCP, as Theseus's DNS server
// does. Another program may have the TCP port, so it tries a few.
func listenDNS(t *testing.T) (net.PacketConn, net.Listener) {
	t.Helper()
	var err error
	for range 10 {
		var pc net.PacketConn
		if pc, err = net.ListenPacket("udp4", "127.0.0.1:0"); err != nil {
			break
		}
		var l net.Listener
		if l, err = net.Listen("tcp4", pc.LocalAddr().String()); err == nil {
			t.Cleanup(func() { pc.Close(); l.Close() })
			return pc, l
		}
		pc.Close()
	}
	t.Fatal(err)
	return nil, nil
}

func TestDNSRelay(t *testing.T) {
	// a server that answers with the question in capitals
	pc, l := listenDNS(t)
	go func() {
		for buf := make([]byte, 5000); ; {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			_, _ = pc.WriteTo([]byte(strings.ToUpper(string(buf[:n]))), from)
		}
	}()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				buf := make([]byte, 5000)
				for {
					n, err := c.Read(buf)
					if err != nil {
						return
					}
					_, _ = c.Write([]byte(strings.ToUpper(string(buf[:n]))))
				}
			}()
		}
	}()

	o := others{make(chan stack.TransportEndpointID, 1), make(chan stack.TransportEndpointID, 1)}
	n, err := newMemNetwork(newDNSRelay(o, netip.MustParsePrefix("198.19.0.0/16"), pc.LocalAddr().(*net.UDPAddr).Port))
	if err != nil {
		t.Fatal(err)
	}
	defer n.Close()
	udp := func(addr string) net.Conn {
		ap := netip.MustParseAddrPort(addr)
		c, err := gonet.DialUDP(n.programs, nil, &tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFrom4(ap.Addr().As4()), Port: ap.Port()}, ipv4.ProtocolNumber)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		return c
	}
	for network, c := range map[string]net.Conn{"udp": udp("198.19.0.3:53"), "tcp": n.dial(t, "198.19.0.3:53")} {
		for _, q := range []string{"one", "two"} { // on the same connection
			buf := make([]byte, 100)
			if _, err := c.Write([]byte(q)); err != nil {
				t.Fatal(err)
			}
			if size, err := c.Read(buf); err != nil || string(buf[:size]) != strings.ToUpper(q) {
				t.Errorf("%s: %q %v", network, buf[:size], err)
			}
		}
	}

	// everything else goes on, also the same port elsewhere
	n.dial(t, "198.19.0.10:53")
	if id := <-o.tcp; id.LocalAddress.String() != "198.19.0.10" {
		t.Errorf("TCP to %v", id)
	}
	if _, err := udp("198.19.0.10:53").Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	if id := <-o.udp; id.LocalAddress.String() != "198.19.0.10" {
		t.Errorf("UDP to %v", id)
	}
	// and other ports of the address are closed
	c := n.dial(t, "198.19.0.3:80")
	if _, err := c.Read(make([]byte, 1)); err == nil {
		t.Error("port 80 of the DNS server's address answers")
	}
}
