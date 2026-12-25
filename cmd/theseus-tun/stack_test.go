package main

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/xjasonlyu/tun2socks/v2/core/adapter"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
)

// hangsUp closes every connection at once.
type hangsUp struct{}

func (hangsUp) HandleTCP(c adapter.TCPConn) { c.Close() }
func (hangsUp) HandleUDP(c adapter.UDPConn) { c.Close() }

// A computer uses the port of a connection that has ended again, for another
// one to the same address.
func TestSamePortAgain(t *testing.T) {
	n, err := newMemNetwork(hangsUp{})
	if err != nil {
		t.Fatal(err)
	}
	defer n.Close()
	from := tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFrom4([4]byte{198, 19, 0, 1}), Port: 50000}
	to := tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFrom4([4]byte{198, 19, 0, 9}), Port: 80}
	for i := range 3 {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		c, err := gonet.DialTCPWithBind(ctx, n.programs, from, to, ipv4.ProtocolNumber)
		for err != nil && strings.Contains(err.Error(), "in use") && ctx.Err() == nil { // the last one is still ending
			time.Sleep(time.Millisecond)
			c, err = gonet.DialTCPWithBind(ctx, n.programs, from, to, ipv4.ProtocolNumber)
		}
		cancel()
		if err != nil {
			t.Fatalf("connection %d: %v", i+1, err)
		}
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		if _, err := io.ReadAll(c); err != nil {
			t.Fatalf("connection %d: %v", i+1, err)
		}
		c.Close()
	}
}
