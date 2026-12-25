package packets

import (
	"net"
	"strings"
	"testing"
)

func TestConn(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	msgs := []string{"one", "", strings.Repeat("x", 60000), "last"}
	go func() {
		for _, m := range msgs {
			_, _ = Conn{a}.Write([]byte(m))
		}
	}()
	buf := make([]byte, 1000)
	for _, m := range msgs {
		if n, err := (Conn{b}).Read(buf); err != nil || string(buf[:n]) != m[:min(len(m), len(buf))] {
			t.Errorf("got %d bytes of %d, %v", n, len(m), err)
		}
	}
	if _, err := (Conn{a}).Write(make([]byte, 70000)); err == nil {
		t.Error("sent a packet that is too long")
	}
}
