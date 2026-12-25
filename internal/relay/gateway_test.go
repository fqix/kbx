package relay

import (
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/fqix/theseus/internal/packets"
)

func TestGateway(t *testing.T) {
	g := NewGateway(HashToken("secret"))
	if g.Idle() > time.Minute {
		t.Error("idle for long before it serves")
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() { _ = g.ServeTunnels(l) }()
	connect := func(token string) (*GatewaySession, error) {
		c, err := net.Dial("tcp", l.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		return ConnectGateway(t.Context(), c, token)
	}
	for _, token := range []string{"", "other"} {
		_, err := connect(token)
		if _, ok := errors.AsType[*RefusedError](err); !ok {
			t.Errorf("with the token %q: %v", token, err)
		}
	}
	s, err := connect("secret")
	if err != nil {
		t.Fatal(err)
	}
	if g.Idle() != 0 {
		t.Error("idle while connected")
	}

	pod := web(t, "pod")
	st, err := s.Dial(t.Context(), "tcp", pod.addr)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.WriteString(st, "GET / HTTP/1.0\r\n\r\n")
	if b, _ := io.ReadAll(st); !strings.Contains(string(b), "pod HTTP/1.0") {
		t.Errorf("tcp: %q", b)
	}
	st.Close()

	st, err = s.Dial(t.Context(), "udp", echoUDP(t, "pod").LocalAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	p := packets.Conn{Conn: st.(net.Conn)}
	buf := make([]byte, packets.MaxSize)
	for _, m := range []string{"1", strings.Repeat("x", 8000)} {
		_, _ = io.WriteString(p, m)
		if n, err := p.Read(buf); err != nil || string(buf[:n]) != "pod "+m {
			t.Errorf("udp: %.20q, %v", buf[:n], err)
		}
	}
	st.Close()

	if _, err := s.Dial(t.Context(), "tcp", "127.0.0.1:1"); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Errorf("a closed port: %v", err)
	}
	s.Close()
	select {
	case <-s.Done():
	case <-time.After(time.Second):
		t.Error("not done")
	}
	for deadline := time.Now().Add(2 * time.Second); g.Idle() == 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("not idle after the end")
		}
	}
}
