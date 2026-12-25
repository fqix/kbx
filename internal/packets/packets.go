// Package packets carries UDP packets over a stream, each after its length in two bytes.
package packets

import (
	"encoding/binary"
	"errors"
	"io"
	"math"
	"net"
)

// MaxSize is more than any UDP packet has.
const MaxSize = 64 << 10

// Conn is a stream with packets. Each Read returns one, and each Write sends one.
type Conn struct{ net.Conn }

// Read reads a packet. What does not fit into b is lost, as with UDP.
func (c Conn) Read(b []byte) (int, error) {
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

func (c Conn) Write(b []byte) (int, error) {
	if len(b) > math.MaxUint16 {
		return 0, errors.New("the packet is too long")
	}
	if _, err := c.Conn.Write(append(binary.BigEndian.AppendUint16(make([]byte, 0, 2+len(b)), uint16(len(b))), b...)); err != nil {
		return 0, err
	}
	return len(b), nil
}

// Pipe copies packets between two connections, one Read for each Write, until
// one of them fails or is closed. It closes both.
func Pipe(a, b net.Conn) {
	one := func(dst, src net.Conn) {
		defer a.Close()
		defer b.Close()
		buf := make([]byte, MaxSize)
		for {
			n, err := src.Read(buf)
			if err != nil {
				return
			}
			if _, err := dst.Write(buf[:n]); err != nil {
				return
			}
		}
	}
	done := make(chan struct{})
	go func() { defer close(done); one(a, b) }()
	one(b, a)
	<-done
}
