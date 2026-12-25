package devnet

import (
	"context"
	"errors"
	"net"
	"os"
	"strings"
)

// SystemDNS asks the computer's DNS server, for Options.Upstream.
func SystemDNS(ctx context.Context, network string, query []byte) ([]byte, error) {
	b, err := os.ReadFile("/etc/resolv.conf") // each time: it follows the network the computer is in
	if err != nil {
		return nil, err
	}
	for line := range strings.Lines(string(b)) {
		if f := strings.Fields(line); len(f) == 2 && f[0] == "nameserver" {
			return ask(ctx, network, net.JoinHostPort(f[1], "53"), query)
		}
	}
	return nil, errors.New("this computer has no DNS server")
}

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
