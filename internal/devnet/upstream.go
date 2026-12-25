package devnet

import (
	"context"
	"errors"
	"net"
	"time"
)

// SystemDNS asks the computer's DNS servers, for Options.Upstream: the first
// that can be reached. They are looked up each time, as they follow the
// network the computer is in.
func SystemDNS(ctx context.Context, network string, query []byte) ([]byte, error) {
	servers, err := systemServers()
	if err != nil {
		return nil, err
	}
	err = errors.New("this computer has no DNS server")
	for i, s := range servers {
		// one that does not answer must leave time for the next
		sctx, cancel := ctx, context.CancelFunc(func() {})
		if i < len(servers)-1 {
			sctx, cancel = context.WithTimeout(ctx, serverTimeout)
		}
		var answer []byte
		answer, err = ask(sctx, network, net.JoinHostPort(s, "53"), query)
		cancel()
		if err == nil || ctx.Err() != nil {
			return answer, err
		}
	}
	return nil, err
}

const serverTimeout = 2 * time.Second

func ask(ctx context.Context, network, server string, query []byte) ([]byte, error) {
	c, err := (&net.Dialer{}).DialContext(ctx, network, server)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	defer context.AfterFunc(ctx, func() { c.Close() })()
	if network == "tcp" {
		if err := writeMessage(c, query); err != nil {
			return nil, err
		}
		return readMessage(c)
	}
	if _, err := c.Write(query); err != nil {
		return nil, err
	}
	buf := make([]byte, maxQuery)
	n, err := c.Read(buf)
	return buf[:n], err
}
