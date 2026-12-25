package tunctl

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"time"
)

func pair(t *testing.T) (a, b *marked) {
	x, y := net.Pipe()
	t.Cleanup(func() { x.Close(); y.Close() })
	return &marked{Conn: x, r: bufio.NewReader(x)}, &marked{Conn: y, r: bufio.NewReader(y)}
}

func TestMarked(t *testing.T) {
	a, b := pair(t)
	data := bytes.Repeat([]byte("0123456789"), 20_000) // several pieces
	go func() {
		_, _ = io.WriteString(a, "hello ")
		_, _ = a.Write(data)
		_ = a.CloseWrite()
	}()
	got, err := io.ReadAll(b)
	if err != nil || string(got) != "hello "+string(data) {
		t.Errorf("got %d bytes, %v", len(got), err)
	}
	if n, err := b.Read(make([]byte, 1)); n != 0 || err != io.EOF {
		t.Errorf("after the end: %d %v", n, err)
	}
	if _, err := a.Write([]byte("x")); err == nil {
		t.Error("wrote after the end")
	}
	// the other direction goes on
	go func() { _, _ = io.WriteString(b, "bye"); b.Close() }()
	if got, err := io.ReadAll(a); err != nil || string(got) != "bye" {
		t.Errorf("got %q %v", got, err)
	}
}

// The end arrives although the connection below never says that it was closed.
func TestMarkedClose(t *testing.T) {
	a, b := pair(t)
	r, w := io.Pipe() // which stays open
	go func() { _, _ = io.Copy(w, b.Conn) }()
	b.r = r
	go func() { _, _ = io.WriteString(a, "hello"); a.Close() }()
	done := make(chan string)
	go func() { got, err := io.ReadAll(b); done <- string(got) + ", " + errorText(err) }()
	select {
	case got := <-done:
		if got != "hello, " {
			t.Error(got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the end did not arrive")
	}
}

func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// A deadline in the middle of a header loses nothing, and Close does not wait for a Write that is stuck.
func TestMarkedInterrupted(t *testing.T) {
	x, y := net.Pipe()
	c := &marked{Conn: x, r: x}
	go func() { _, _ = y.Write([]byte{0}) }()
	_ = c.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
	if _, err := c.Read(make([]byte, 9)); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatal(err)
	}
	_ = c.SetReadDeadline(time.Time{})
	go func() { _, _ = y.Write([]byte("\x02ok\x00\x00")) }()
	if got, err := io.ReadAll(c); err != nil || string(got) != "ok" {
		t.Errorf("got %q %v", got, err)
	}
	stuck := make(chan error)
	go func() { _, err := io.WriteString(c, strings.Repeat("x", 100)); stuck <- err }()
	time.Sleep(20 * time.Millisecond)
	c.Close()
	select {
	case err := <-stuck:
		if err == nil {
			t.Error("the write succeeded")
		}
	case <-time.After(5 * time.Second):
		t.Error("Close did not end the write")
	}
}
