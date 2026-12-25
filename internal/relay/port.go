package relay

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"strconv"
	"strings"
)

// Port is a port of the pods.
type Port struct {
	Number int  `json:"number"`
	UDP    bool `json:"udp,omitempty"`
}

// String returns the port as ParsePort takes it, such as 8080 or 53/udp.
func (p Port) String() string {
	if p.UDP {
		return strconv.Itoa(p.Number) + "/udp"
	}
	return strconv.Itoa(p.Number)
}

// ParsePort parses a port such as 8080 or 53/udp.
func ParsePort(s string) (Port, error) {
	number, udp := strings.CutSuffix(s, "/udp")
	n, err := strconv.ParseUint(number, 10, 16)
	if err != nil || n == 0 {
		return Port{}, fmt.Errorf("%q is not a port", s)
	}
	return Port{Number: int(n), UDP: udp}, nil
}

func (p Port) network() string {
	if p.UDP {
		return "udp"
	}
	return "tcp"
}

// Packets carries UDP packets over a stream, each after its length in two bytes.
type Packets struct{ net.Conn }

// Read reads a packet. What does not fit into b is lost, as with UDP.
func (c Packets) Read(b []byte) (int, error) {
	var size [2]byte
	if _, err := io.ReadFull(c.Conn, size[:]); err != nil {
		return 0, err
	}
	n := int(binary.BigEndian.Uint16(size[:]))
	got, err := io.ReadFull(c.Conn, b[:min(n, len(b))])
	if err == nil && n > got {
		_, err = io.CopyN(io.Discard, c.Conn, int64(n-got))
	}
	return got, err
}

func (c Packets) Write(b []byte) (int, error) {
	if len(b) > math.MaxUint16 {
		return 0, errors.New("the packet is too long")
	}
	if _, err := c.Conn.Write(append(binary.BigEndian.AppendUint16(make([]byte, 0, 2+len(b)), uint16(len(b))), b...)); err != nil {
		return 0, err
	}
	return len(b), nil
}
