package tunctl

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// slowService is a service that takes its time: so long to set up the
// interface, and so long to answer each request after that. It returns its socket.
func slowService(t *testing.T, setUp, answer time.Duration) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "tun") // a socket's path must be short
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	l, err := net.Listen("unix", filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				br := bufio.NewReader(c)
				for wait := setUp; ; wait = answer {
					if _, err := br.ReadBytes('\n'); err != nil {
						return
					}
					time.Sleep(wait)
					if json.NewEncoder(c).Encode(Reply{Interface: "tun0"}) != nil {
						return
					}
				}
			}()
		}
	}()
	return l.Addr().String()
}

// timeouts sets how long the service may take, for a test.
func timeouts(t *testing.T, call, setUp time.Duration) {
	t.Helper()
	c, s := callTimeout, setUpTimeout
	callTimeout, setUpTimeout = call, setUp
	t.Cleanup(func() { callTimeout, setUpTimeout = c, s })
}

func hangUp(_ Open, c net.Conn) { c.Close() }

// A service that needs longer than a call usually takes, as on a busy
// Windows, is waited for.
func TestSlowService(t *testing.T) {
	timeouts(t, 50*time.Millisecond, 10*time.Second)
	ctx := context.Background()
	s, _, err := Start(ctx, slowService(t, 300*time.Millisecond, 300*time.Millisecond), Config{}, hangUp)
	if err != nil {
		t.Fatal("start: ", err)
	}
	defer s.Close()
	if _, err := s.SetRoutes(ctx, []netip.Prefix{netip.MustParsePrefix("10.96.0.0/16")}); err != nil {
		t.Error("routes: ", err)
	}
	// an answer that comes soon after giving up is still one
	timeouts(t, 10*time.Second, 10*time.Second)
	soon, cancel := context.WithCancel(ctx)
	time.AfterFunc(50*time.Millisecond, cancel)
	if _, err := s.SetZones(soon, []string{"svc"}); err != nil {
		t.Error("zones: ", err)
	}
	select {
	case <-s.Done():
		t.Error("the session ended: ", s.Err())
	default:
	}
}

// Who waits can give up, and is told when the service has taken too long.
func TestSilentService(t *testing.T) {
	timeouts(t, 50*time.Millisecond, 10*time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	start := time.Now()
	if _, _, err := Start(ctx, slowService(t, time.Hour, 0), Config{}, hangUp); !errors.Is(err, context.Canceled) {
		t.Error("start, given up: ", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("start returned %s after it was given up", d)
	}

	socket := slowService(t, 0, time.Hour)
	s, _, err := Start(context.Background(), socket, Config{}, hangUp)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel = context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	if _, err := s.SetZones(ctx, []string{"svc"}); !errors.Is(err, context.Canceled) {
		t.Error("zones, given up: ", err)
	}
	if err := s.Err(); err != nil {
		t.Error("after giving up: ", err)
	}
	s.Close()

	timeouts(t, 50*time.Millisecond, 200*time.Millisecond)
	if _, _, err := Start(context.Background(), slowService(t, time.Hour, 0), Config{}, hangUp); err == nil || !strings.Contains(err.Error(), "has not set up the network interface in 200ms") {
		t.Error("start, too slow: ", err)
	}
	if s, _, err = Start(context.Background(), socket, Config{}, hangUp); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetRoutes(context.Background(), nil); err == nil || !strings.Contains(err.Error(), "has not answered for 200ms") {
		t.Error("routes, too slow: ", err)
	}
	select {
	case <-s.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the session goes on after a request without an answer")
	}
	if err := s.Err(); err == nil || !strings.Contains(err.Error(), "has not answered") {
		t.Error("why the session ended: ", err)
	}
}

// A service that is still busy with an interface nobody uses, as after a
// Start that was given up, is waited for; one that another Theseus uses is not.
func TestBusyService(t *testing.T) {
	timeouts(t, time.Second, 10*time.Second)
	dir, err := os.MkdirTemp("", "tun")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	l, err := net.Listen("unix", filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	var busy, used atomic.Int32 // how often it is busy yet, and whether with an interface in use
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				br := bufio.NewReader(c)
				var r Request
				if line, err := br.ReadBytes('\n'); err != nil || json.Unmarshal(line, &r) != nil {
					return
				}
				reply := Reply{Version: Version}
				switch {
				case r.Op == OpStatus && used.Load() != 0:
					reply.Interface = "tun0"
				case r.Op == OpStart && busy.Add(-1) >= 0:
					reply.Error = inUse
				case r.Op == OpStart:
					reply.Interface = "tun0"
				}
				if json.NewEncoder(c).Encode(reply) == nil && reply.Error == "" {
					_, _ = br.ReadBytes('\n') // until Close
				}
			}()
		}
	}()
	socket := l.Addr().String()

	busy.Store(3)
	s, _, err := Start(context.Background(), socket, Config{}, hangUp)
	if err != nil {
		t.Fatal("after a service that was busy: ", err)
	}
	s.Close()
	if n := busy.Load(); n >= 0 {
		t.Errorf("started while the service was busy %d more times", n+1)
	}

	busy.Store(1000)
	used.Store(1)
	if _, _, err := Start(context.Background(), socket, Config{}, hangUp); err == nil || err.Error() != inUse {
		t.Error("with an interface in use: ", err)
	}
	used.Store(0)
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	if _, _, err := Start(ctx, socket, Config{}, hangUp); !errors.Is(err, context.Canceled) {
		t.Error("given up while the service was busy: ", err)
	}
}
