package main

import (
	"errors"

	"github.com/xjasonlyu/tun2socks/v2/core"
	"github.com/xjasonlyu/tun2socks/v2/core/adapter"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"
	"gvisor.dev/gvisor/pkg/waiter"
)

// newStack makes the network stack behind an interface; h gets the
// connections. It has to be called before programs can use the interface.
func newStack(dev stack.LinkEndpoint, h adapter.TransportHandler) (*stack.Stack, error) {
	s, err := core.CreateStack(&core.Config{LinkEndpoint: dev, TransportHandler: h})
	if err != nil {
		return nil, err
	}
	// The stack would remember a connection for a minute after it has ended,
	// and ignore a new one that the computer opens from the same port in that
	// time. Nothing is late or out of order on the way from this computer to
	// itself, which is what that minute is for.
	atOnce := tcpip.TCPTimeWaitTimeoutOption(0)
	if err := s.SetTransportProtocolOption(tcp.ProtocolNumber, &atOnce); err != nil {
		s.Close()
		return nil, errors.New(err.String())
	}
	// The same as tun2socks does, except that packets may be split: it leaves
	// them all without a number, and then the computer puts the parts of
	// different large packets together, and drops them.
	s.SetTransportProtocolHandler(udp.ProtocolNumber, udp.NewForwarder(s, func(r *udp.ForwarderRequest) bool {
		var wq waiter.Queue
		ep, err := r.CreateEndpoint(&wq)
		if err != nil {
			return false
		}
		if err := ep.SetSockOptInt(tcpip.MTUDiscoverOption, int(tcpip.PMTUDiscoveryDont)); err != nil {
			ep.Close()
			return false
		}
		h.HandleUDP(udpConn{gonet.NewUDPConn(&wq, ep), r.ID()})
		return true
	}).HandlePacket)
	return s, nil
}

// udpConn implements adapter.UDPConn.
type udpConn struct {
	*gonet.UDPConn
	id stack.TransportEndpointID
}

func (c udpConn) ID() stack.TransportEndpointID { return c.id }
