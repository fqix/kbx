package relay

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/fqix/theseus/internal/packets"
)

// connect joins a relay as Theseus does, with what listens on local, or nothing if it is empty.
func connect(t *testing.T, r *Router, c Claim, local string) *Session {
	t.Helper()
	s, err := tryConnect(t, r, c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	go func() {
		_ = s.Serve(func(port Port) (net.Conn, error) {
			if local == "" || port != c.Ports[0] {
				return nil, errors.New("nothing here")
			}
			return net.Dial(port.network(), local)
		})
	}()
	return s
}

func tunnelTo(t *testing.T, r *Router) net.Conn {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() { _ = r.ServeTunnels(l) }()
	c, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func tryConnect(t *testing.T, r *Router, c Claim) (*Session, error) {
	c.ID = c.User
	return Connect(t.Context(), tunnelTo(t, r), c)
}

func TestTunnel(t *testing.T) {
	r, addr, port := start(t, web(t, "pod"))
	s := connect(t, r, Claim{User: "ann", Ports: tcp(port)}, web(t, "ann").addr)
	for _, h2 := range []bool{false, true} {
		if code, got := get(t, addr, h2); code != 200 || !strings.HasPrefix(got, "ann") || !strings.HasSuffix(got, "body=hi") {
			t.Errorf("got %d %q", code, got)
		}
	}
	if _, err := tryConnect(t, r, Claim{User: "bob", Ports: tcp(port)}); err == nil || !strings.Contains(err.Error(), "ann already receives") {
		t.Errorf("a second user: %v", err)
	}
	st, err := AskStatus(t.Context(), tunnelTo(t, r))
	if err != nil || len(st.Users) != 1 || st.Users[0].User != "ann" || st.Users[0].Hits != 2 {
		t.Errorf("status %+v, %v", st, err)
	}
	if st, err := s.Status(); err != nil || len(st.Users) != 1 || st.Users[0].Hits != 2 {
		t.Errorf("status of the session %+v, %v", st, err)
	}
	// connecting again while the relay believes in the first connection
	s = connect(t, r, Claim{User: "ann", Ports: tcp(port)}, web(t, "ann again").addr)
	if code, got := get(t, addr, false); code != 200 || !strings.HasPrefix(got, "ann again") {
		t.Errorf("again: %d %q", code, got)
	}
	s.Close()
	for deadline := time.Now().Add(2 * time.Second); len(r.Status().Users) > 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the relay does not notice that the tunnel has ended")
		}
	}
	if code, got := get(t, addr, false); code != 200 || !strings.HasPrefix(got, "pod") {
		t.Errorf("after the end: %d %q", code, got)
	}
}

func TestLeave(t *testing.T) {
	r, _, port := start(t, web(t, "pod"))
	for _, u := range []string{"ann", "bob"} {
		connect(t, r, Claim{User: u, Ports: tcp(port), Header: "X-Theseus-Route", Value: u}, "")
	}
	for _, tt := range []struct {
		user   string
		ending bool
	}{{"ann", false}, {"bob", true}} {
		if ending, err := Leave(t.Context(), tunnelTo(t, r), tt.user, false); err != nil || ending != tt.ending {
			t.Errorf("%s leaves: %v, %v", tt.user, ending, err)
		}
	}
	_, err := tryConnect(t, r, Claim{User: "eve", Ports: tcp(port)})
	if _, ok := errors.AsType[*RefusedError](err); !ok || !r.Close(time.Hour) {
		t.Errorf("joined a relay that ends: %v", err)
	}
}

func TestTunnelRefused(t *testing.T) {
	r, addr, port := start(t, web(t, "pod"))
	connect(t, r, Claim{User: "ann", Ports: tcp(port), Header: "X-Theseus-Route", Value: "ann"}, "")
	if code, got := get(t, addr, false, "X-Theseus-Route", "ann"); code != http.StatusBadGateway {
		t.Errorf("got %d %q", code, got)
	}
}

// echoUDP starts a UDP server that answers with its name and the packet.
func echoUDP(t *testing.T, name string) net.PacketConn {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	go func() {
		buf := make([]byte, packets.MaxSize)
		for {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			_, _ = pc.WriteTo(append([]byte(name+" "), buf[:n]...), from)
		}
	}()
	return pc
}

func TestUDP(t *testing.T) {
	pod, ann := echoUDP(t, "pod"), echoUDP(t, "ann")
	number := pod.LocalAddr().(*net.UDPAddr).Port
	r := NewRouter("127.0.0.1")
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	go func() { _ = r.ServeUDP(pc, number) }()
	c, err := net.Dial("udp", pc.LocalAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ask := func(want, msg string) {
		t.Helper()
		buf := make([]byte, packets.MaxSize)
		for deadline := time.Now().Add(5 * time.Second); ; {
			_, _ = io.WriteString(c, msg)
			_ = c.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
			n, _ := c.Read(buf)
			if string(buf[:n]) == want+" "+msg {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s does not answer, got %.40q", want, buf[:n])
			}
		}
	}
	ask("pod", "1")
	s := connect(t, r, Claim{User: "ann", Ports: []Port{{number, true}}}, ann.LocalAddr().String())
	ask("ann", "2") // the same client moves over
	ask("ann", strings.Repeat("x", 1400))
	ask("ann", "") // an empty packet is one as well
	if st := r.Status(); len(st.Users) != 1 || st.Users[0].Hits < 3 {
		t.Errorf("packets are not counted: %+v", st)
	}
	s.Close()
	ask("pod", "3")
}

func TestVersions(t *testing.T) {
	r := NewRouter("")
	c := tunnelTo(t, r)
	defer c.Close()
	// an old relay answers something else
	a, b := net.Pipe()
	defer b.Close()
	go func() { _, _ = io.Copy(io.Discard, b) }()
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if _, err := Connect(ctx, a, Claim{Ports: tcp(1)}); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a relay that does not answer: %v", err)
	}
}

// A computer that is there but does not react, as when it sleeps, holds
// requests up for a moment only, and is given up after a while.
func TestFrozen(t *testing.T) {
	if testing.Short() {
		t.Skip("takes 10 seconds")
	}
	t.Parallel()
	r, addr, port := start(t, web(t, "pod"))
	c := &freezer{Conn: tunnelTo(t, r), frozen: make(chan struct{})}
	s, err := Connect(t.Context(), c, Claim{User: "ann", Ports: tcp(port)})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	close(c.frozen)
	begin := time.Now()
	raw := make(chan string, 1)
	go func() { // a connection that is not HTTP waits as long, and gets to the pod too
		c, err := net.Dial("tcp", addr)
		if err != nil {
			raw <- err.Error()
			return
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(aliveTimeout))
		_, _ = io.WriteString(c, "hello hello\r\n\r\n")
		b, _ := io.ReadAll(c)
		raw <- string(b)
	}()
	if code, got := get(t, addr, false); code != 200 || !strings.HasPrefix(got, "pod") || !strings.HasSuffix(got, "body=hi") || time.Since(begin) > openTimeout+time.Second {
		t.Errorf("got %d %q after %s", code, got, time.Since(begin))
	}
	if got := <-raw; !strings.Contains(got, "400 Bad Request") { // what a web server says to that
		t.Errorf("not HTTP: %q", got)
	}
	for len(r.Status().Users) > 0 {
		if time.Since(begin) > 2*aliveTimeout+5*time.Second {
			t.Fatal("the relay does not give the computer up")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// freezer is a connection that stops to carry anything without ending.
type freezer struct {
	net.Conn
	frozen chan struct{}
}

func (f *freezer) stop() bool {
	select {
	case <-f.frozen:
		return true
	default:
		return false
	}
}

func (f *freezer) Write(b []byte) (int, error) {
	if f.stop() {
		return len(b), nil
	}
	return f.Conn.Write(b)
}

func (f *freezer) Read(b []byte) (int, error) {
	for {
		n, err := f.Conn.Read(b)
		if err != nil || !f.stop() {
			return n, err
		}
	}
}

// Connections that are stuck do not stop others, and data arrives whole.
func TestStuck(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	stuck := make(chan struct{})
	defer close(stuck)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				first := make([]byte, 1)
				if _, err := io.ReadFull(c, first); err != nil {
					return
				}
				if first[0] == 's' {
					<-stuck
					return
				}
				b, _ := io.ReadAll(c)
				_, _ = c.Write(b)
			}()
		}
	}()
	r, addr, port := start(t, web(t, "pod"))
	connect(t, r, Claim{User: "ann", Ports: tcp(port)}, l.Addr().String())
	for range 20 {
		c, err := net.Dial("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		go func() { _, _ = c.Write(bytes.Repeat([]byte("s"), 8<<20)) }()
	}
	time.Sleep(300 * time.Millisecond)
	data := make([]byte, 20<<20)
	for i := range data {
		data[i] = byte(i / 7)
	}
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(20 * time.Second))
	go func() {
		fmt.Fprint(c, "e")
		_, _ = c.Write(data)
		_ = c.(*net.TCPConn).CloseWrite()
	}()
	got, err := io.ReadAll(c)
	if err != nil || !bytes.Equal(got, data) {
		t.Errorf("got %d of %d bytes, %v", len(got), len(data), err)
	}
}
