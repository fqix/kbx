package main

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xjasonlyu/tun2socks/v2/core/adapter"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/link/pipe"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"

	"github.com/fqix/theseus/internal/packets"
	"github.com/fqix/theseus/internal/tunctl"
)

// memNetwork stands in for the computer: programs is the network stack of the
// programs on it, whose packets reach the service without an interface.
type memNetwork struct {
	service, programs *stack.Stack
	mu                sync.Mutex
	zones             []string
	routes            []netip.Prefix
	closed            bool
}

func newMemNetwork(h adapter.TransportHandler) (*memNetwork, error) {
	ours, theirs := pipe.New("\x02\x00\x00\x00\x00\x01", "\x02\x00\x00\x00\x00\x02", 1500)
	n := &memNetwork{}
	var err error
	if n.service, err = newStack(ours, h); err != nil {
		return nil, err
	}
	n.programs = stack.New(stack.Options{NetworkProtocols: []stack.NetworkProtocolFactory{ipv4.NewProtocol}, TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, udp.NewProtocol}})
	if err := n.programs.CreateNIC(1, theirs); err != nil {
		return nil, errors.New(err.String())
	}
	if err := n.programs.AddProtocolAddress(1, tcpip.ProtocolAddress{Protocol: ipv4.ProtocolNumber, AddressWithPrefix: tcpip.AddrFrom4([4]byte{198, 19, 0, 1}).WithPrefix()}, stack.AddressProperties{}); err != nil {
		return nil, errors.New(err.String())
	}
	n.programs.SetRouteTable([]tcpip.Route{{Destination: header.IPv4EmptySubnet, NIC: 1}})
	return n, nil
}

func (n *memNetwork) Name() string { return "mem0" }

func (n *memNetwork) SetZones(z []string) (skipped []string, err error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.zones = nil
	for _, z := range z {
		if allowedZone(z) {
			n.zones = append(n.zones, z)
		} else {
			skipped = append(skipped, z)
		}
	}
	return skipped, nil
}

func (n *memNetwork) SetRoutes(l []netip.Prefix) []tunctl.SkippedRoute {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.routes = l[1:]
	return []tunctl.SkippedRoute{{Network: l[0], Used: netip.MustParsePrefix("10.0.0.0/8")}}
}

func (n *memNetwork) Close() {
	n.mu.Lock()
	n.closed = true
	n.mu.Unlock()
	n.service.Close()
}

func (n *memNetwork) dial(t *testing.T, addr string) *gonet.TCPConn {
	t.Helper()
	ap := netip.MustParseAddrPort(addr)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := gonet.DialContextTCP(ctx, n.programs, tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFrom4(ap.Addr().As4()), Port: ap.Port()}, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	_ = c.SetDeadline(time.Now().Add(15 * time.Second))
	return c
}

// startServer runs a server on a socket of its own, which refuses connections
// with check. latest returns what the
// latest session has set up.
func startServer(t *testing.T, check error) (s *server, socket string, latest func() *memNetwork) {
	t.Helper()
	dir, err := os.MkdirTemp("", "tun") // t.TempDir is too long for a socket
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	socket = filepath.Join(dir, "s")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var last *memNetwork
	s = &server{check: func(net.Conn) error { return check }, setUp: func(_ tunctl.Config, h adapter.TransportHandler) (network, error) {
		n, err := newMemNetwork(h)
		if err != nil {
			return nil, err
		}
		n.dial(t, "198.19.0.9:80") // a program that is too early
		mu.Lock()
		last = n
		mu.Unlock()
		return n, nil
	}}
	go func() { _ = s.serve(l) }()
	t.Cleanup(func() { l.Close() })
	return s, socket, func() *memNetwork { mu.Lock(); defer mu.Unlock(); return last }
}

var config = tunctl.Config{CIDR: netip.MustParsePrefix("198.19.0.0/16"), Zones: []string{"dev", "com", "svc"}, DNSPort: 5353}

func hangUp(_ tunctl.Open, c net.Conn) { c.Close() }

func TestSession(t *testing.T) {
	s, socket, latest := startServer(t, nil)
	if r, err := tunctl.Status(socket); err != nil || r.Version != tunctl.Version || r.Interface != "" {
		t.Fatalf("status before: %+v %v", r, err)
	}
	stalled := make(chan struct{})
	sess, skipped, err := tunctl.Start(context.Background(), socket, config, func(o tunctl.Open, c net.Conn) {
		defer c.Close()
		dst := o.Dst
		if o.UDP {
			p, buf := packets.Conn{Conn: c}, make([]byte, packets.MaxSize)
			for {
				n, err := p.Read(buf)
				if err != nil {
					return
				}
				_, _ = p.Write(append([]byte(dst.String()+" "), buf[:n]...))
			}
		}
		switch dst.Port() {
		case 80: // an echo that begins with where it was called
			_, _ = io.WriteString(c, dst.String()+"\n")
			_, _ = io.Copy(c, c)
		case 82: // sends without end
			for b := make([]byte, 32<<10); ; {
				if _, err := c.Write(b); err != nil {
					close(stalled)
					return
				}
			}
		}
	})
	if err != nil || !slices.Equal(skipped, []string{"com"}) || sess.Interface != "mem0" {
		t.Fatalf("start: %+v %v %v", sess, skipped, err)
	}
	n := latest()
	if r, err := tunctl.Status(socket); err != nil || r.Interface != "mem0" {
		t.Errorf("status: %+v %v", r, err)
	}

	// many connections at once, each with its data, and ends of one direction only
	var wg sync.WaitGroup
	for i := range 50 {
		wg.Go(func() {
			c := n.dial(t, "198.19.0.10:80")
			body := strings.Repeat("x", 1000*i)
			if _, err := io.WriteString(c, body); err != nil {
				t.Error(err)
			}
			_ = c.CloseWrite()
			if b, err := io.ReadAll(c); err != nil || string(b) != "198.19.0.10:80\n"+body {
				t.Errorf("got %d bytes, want %d more than the address: %v", len(b), len(body), err)
			}
		})
	}
	wg.Wait()

	// packets, of several programs at once
	for range 5 {
		wg.Go(func() {
			c, err := gonet.DialUDP(n.programs, nil, &tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFrom4([4]byte{198, 19, 0, 10}), Port: 53}, ipv4.ProtocolNumber)
			if err != nil {
				t.Error(err)
				return
			}
			defer c.Close()
			buf := make([]byte, 2000)
			for _, m := range []string{"a", strings.Repeat("b", 1200), "c"} {
				_ = c.SetDeadline(time.Now().Add(5 * time.Second))
				_, _ = io.WriteString(c, m)
				if n, err := c.Read(buf); err != nil || string(buf[:n]) != "198.19.0.10:53 "+m {
					t.Errorf("udp: got %.40q, %v", buf[:n], err)
				}
			}
		})
	}
	wg.Wait()

	// refused by the handler
	if b, err := io.ReadAll(n.dial(t, "198.19.0.10:81")); len(b) != 0 {
		t.Errorf("got %q %v", b, err)
	}
	// a program that goes away in the middle does not leave its connection behind
	c := n.dial(t, "198.19.0.10:82")
	if _, err := io.ReadFull(c, make([]byte, 64<<10)); err != nil {
		t.Fatal(err)
	}
	c.Close()
	select {
	case <-stalled:
	case <-time.After(10 * time.Second):
		t.Error("the connection of a program that is gone is still open")
	}

	if skipped, err := sess.SetZones(context.Background(), []string{"local", "prod-a"}); err != nil || !slices.Equal(skipped, []string{"local"}) || !slices.Equal(n.zones, []string{"prod-a"}) {
		t.Errorf("zones: %v %v, set %v", skipped, err, n.zones)
	}
	l := prefixes("10.96.0.0/12 10.244.0.0/16 10.1.2.3/32")
	if skipped, err := sess.SetRoutes(context.Background(), l); err != nil || len(skipped) != 1 || skipped[0].Network != l[0] || skipped[0].Used != prefixes("10.0.0.0/8")[0] || !slices.Equal(n.routes, l[1:]) {
		t.Errorf("routes: %+v %v, set %v", skipped, err, n.routes)
	}
	for _, bad := range []string{"8.8.8.0/24", "10.0.0.0/8", "198.19.5.0/24"} {
		if _, err := sess.SetRoutes(context.Background(), prefixes(bad)); err == nil {
			t.Errorf("%s was taken over", bad)
		}
	}
	if _, _, err := tunctl.Start(context.Background(), socket, config, hangUp); err == nil || !strings.Contains(err.Error(), "in use by another Theseus") {
		t.Errorf("a second session: %v", err)
	}

	open := n.dial(t, "198.19.0.10:80")
	sess.Close()
	if !n.closed {
		t.Error("the network is still there after Close")
	}
	_ = open.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
	_, _ = io.ReadAll(open)

	// and again; this time the service stops
	sess, _, err = tunctl.Start(context.Background(), socket, config, hangUp)
	if err != nil {
		t.Fatal(err)
	}
	s.close()
	if !latest().closed {
		t.Error("the network is still there after the service stopped")
	}
	<-sess.Done()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second) // Start waits for a service that is busy
	defer cancel()
	if _, _, err := tunctl.Start(ctx, socket, config, hangUp); err == nil {
		t.Error("started while the service stops")
	}
}

func TestNotRunning(t *testing.T) {
	if _, err := tunctl.Status(filepath.Join(t.TempDir(), "none")); !errors.Is(err, tunctl.ErrNotRunning) {
		t.Errorf("got %v", err)
	}
}

func TestCheck(t *testing.T) {
	_, socket, _ := startServer(t, errors.New("another user"))
	if r, err := tunctl.Status(socket); err == nil {
		t.Errorf("got %+v", r)
	}
}
