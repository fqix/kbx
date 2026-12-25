package tunctl

import (
	"encoding/binary"
	"io"
	"net"
	"runtime"
	"sync"
	"time"
)

// Stream returns the connection that carries a program's data between Theseus
// and the service, after the request. Both ends have to call it. r has read
// from c already.
//
// On Windows, the end of what one side sends is sent as data: when a side
// closes a local connection right after its last data, the other is sometimes
// never told (4 of 1000 times on Windows Server 2025), and the program would
// wait forever.
func Stream(c net.Conn, r io.Reader) net.Conn {
	if runtime.GOOS == "windows" {
		return &marked{Conn: c, r: r}
	}
	return &plain{Conn: c, r: r}
}

type plain struct {
	net.Conn
	r io.Reader
}

func (c *plain) Read(b []byte) (int, error) { return c.r.Read(b) }

func (c *plain) CloseWrite() error { return closeWrite(c.Conn) }

func closeWrite(c net.Conn) error {
	if h, ok := c.(interface{ CloseWrite() error }); ok {
		return h.CloseWrite()
	}
	return nil
}

// marked is a connection where data comes in pieces, each after its length in
// two bytes. An empty one is the end.
type marked struct {
	net.Conn

	// only Read uses these
	r      io.Reader
	header [2]byte
	got    int // bytes of header
	left   int // bytes of the current piece
	eof    bool

	mu    sync.Mutex // held while writing
	buf   []byte
	ended bool
}

// maxPiece is as much as io.Copy writes at once.
const maxPiece = 32 << 10

func (c *marked) Read(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	for c.left == 0 {
		if c.eof {
			return 0, io.EOF
		}
		n, err := c.r.Read(c.header[c.got:])
		if c.got += n; c.got < len(c.header) {
			if err != nil {
				return 0, err // the next Read goes on here, if it was a deadline
			}
			continue
		}
		c.got, c.left = 0, int(binary.BigEndian.Uint16(c.header[:]))
		c.eof = c.left == 0
	}
	n, err := c.r.Read(b[:min(len(b), c.left)])
	c.left -= n
	return n, err
}

func (c *marked) Write(b []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ended {
		return 0, net.ErrClosed
	}
	sent := 0
	for len(b) > 0 {
		n := min(len(b), maxPiece)
		c.buf = append(binary.BigEndian.AppendUint16(c.buf[:0], uint16(n)), b[:n]...)
		if _, err := c.Conn.Write(c.buf); err != nil {
			return sent, err
		}
		sent, b = sent+n, b[n:]
	}
	return sent, nil
}

// CloseWrite tells the other side that nothing more comes.
func (c *marked) CloseWrite() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.end()
}

func (c *marked) end() error {
	if c.ended {
		return nil
	}
	c.ended = true
	_, err := c.Conn.Write([]byte{0, 0})
	return err
}

func (c *marked) Close() error {
	if c.mu.TryLock() { // or a Write is stuck, and closing ends it
		_ = c.SetWriteDeadline(time.Now().Add(100 * time.Millisecond))
		_ = c.end()
		c.mu.Unlock()
	}
	return c.Conn.Close()
}
