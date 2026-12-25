package devnet

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"net"
	"slices"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

const (
	dnsTTL     = 5 // seconds, as CoreDNS has for Services
	dnsTimeout = 5 * time.Second
	// maxQuery is enough for any query over UDP, and for the answers that
	// programs ask for with EDNS.
	maxQuery = 4096
)

// ServeDNS answers the queries that arrive on pc until it is closed.
func (n *Network) ServeDNS(pc net.PacketConn) {
	buf := make([]byte, maxQuery)
	for {
		size, from, err := pc.ReadFrom(buf)
		if err != nil {
			return
		}
		query := slices.Clone(buf[:size])
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), dnsTimeout)
			defer cancel()
			if answer := n.Answer(ctx, "udp", query); answer != nil {
				_, _ = pc.WriteTo(answer, from)
			}
		}()
	}
}

// ServeDNSOverTCP answers the queries that arrive on l until it is closed.
// Programs use TCP when an answer, one from Upstream here, is too long for UDP.
func (n *Network) ServeDNSOverTCP(l net.Listener) {
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		go func() {
			defer c.Close()
			for {
				_ = c.SetDeadline(time.Now().Add(2 * dnsTimeout))
				query, err := readMessage(c)
				if err != nil {
					return
				}
				ctx, cancel := context.WithTimeout(context.Background(), dnsTimeout)
				answer := n.Answer(ctx, "tcp", query)
				cancel()
				if answer == nil || writeMessage(c, answer) != nil {
					return
				}
			}
		}()
	}
}

// Over TCP, each DNS message comes after its length in two bytes.

func readMessage(r io.Reader) ([]byte, error) {
	var size [2]byte
	if _, err := io.ReadFull(r, size[:]); err != nil {
		return nil, err
	}
	b := make([]byte, binary.BigEndian.Uint16(size[:]))
	_, err := io.ReadFull(r, b)
	return b, err
}

func writeMessage(w io.Writer, b []byte) error {
	if len(b) > math.MaxUint16 {
		return errors.New("the DNS message is too long")
	}
	_, err := w.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(b))), b...))
	return err
}

// Answer answers a DNS query, asking the DNS server used before for names
// that are not the cluster's over the same network, "udp" or "tcp". It returns
// nil when there is no answer to give.
func (n *Network) Answer(ctx context.Context, network string, query []byte) []byte {
	var p dnsmessage.Parser
	h, err := p.Start(query)
	if err != nil {
		return nil
	}
	q, err := p.Question()
	if err != nil {
		return nil
	}
	addr, found, mine, err := n.lookup(ctx, q.Name.String())
	if !found && !mine {
		answer, err := n.opts.Upstream(ctx, network, query)
		if err != nil {
			return nil // the program asks again or gives up, as it would without us
		}
		return answer
	}
	reply := dnsmessage.Message{
		Header:    dnsmessage.Header{ID: h.ID, Response: true, Authoritative: true, RecursionDesired: h.RecursionDesired, RecursionAvailable: true},
		Questions: []dnsmessage.Question{q},
	}
	switch {
	case err != nil:
		reply.RCode = dnsmessage.RCodeServerFailure
	case !found:
		reply.RCode = dnsmessage.RCodeNameError
	case q.Type == dnsmessage.TypeA && q.Class == dnsmessage.ClassINET:
		reply.Answers = []dnsmessage.Resource{{
			Header: dnsmessage.ResourceHeader{Name: q.Name, Class: dnsmessage.ClassINET, TTL: dnsTTL},
			Body:   &dnsmessage.AResource{A: addr.As4()},
		}}
	}
	answer, err := reply.Pack()
	if err != nil {
		return nil
	}
	return answer
}
