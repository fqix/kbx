package kstream

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/portforward"
	streamhttp "k8s.io/streaming/pkg/httpstream"
	"k8s.io/streaming/pkg/httpstream/spdy"
)

// What the ports of the fake pod do.
const (
	portEcho    = "80"
	portRefused = "81"
	portFlood   = "82" // sends without end
	portReject  = "83" // answers and hangs up without reading
)

// fakeKubelet is an API server from before port-forward over WebSocket, with
// one pod. It counts the tunnels opened to it and, while stuck is set, accepts
// no more connections in those it has.
type fakeKubelet struct {
	*httptest.Server
	tunnels atomic.Int32
	stuck   atomic.Bool

	mu    sync.Mutex
	conns []streamhttp.Connection
}

func (k *fakeKubelet) closeTunnels() {
	k.mu.Lock()
	defer k.mu.Unlock()
	for _, c := range k.conns {
		c.Close()
	}
}

func newFakeKubelet(t *testing.T) *fakeKubelet {
	k := &fakeKubelet{}
	quit := make(chan struct{})
	k.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/namespaces/d/pods/p/portforward" {
			http.Error(w, "not here", http.StatusBadRequest)
			return
		}
		if _, err := streamhttp.Handshake(r, w, []string{portforward.PortForwardProtocolV1Name}); err != nil {
			return
		}
		k.tunnels.Add(1)
		errStreams := map[string]streamhttp.Stream{}
		var requests atomic.Int32
		streams := make(chan streamhttp.Stream, 10)
		conn := spdy.NewResponseUpgrader().UpgradeResponse(w, r, func(s streamhttp.Stream, _ <-chan struct{}) error {
			if requests.Add(1) > 2 && k.stuck.Load() {
				<-quit
			}
			streams <- s
			return nil
		})
		if conn == nil {
			return
		}
		defer conn.Close()
		k.mu.Lock()
		k.conns = append(k.conns, conn)
		k.mu.Unlock()
		for {
			select {
			case s := <-streams:
				id := s.Headers().Get(corev1.PortForwardRequestIDHeader)
				if s.Headers().Get(corev1.StreamType) == corev1.StreamTypeError {
					errStreams[id] = s
					continue
				}
				errStream := errStreams[id]
				if errStream == nil {
					t.Errorf("request %s has no error stream", id)
					return
				}
				delete(errStreams, id)
				go func() {
					defer s.Close()
					defer errStream.Close()
					switch s.Headers().Get(corev1.PortHeader) {
					case portEcho:
						_, _ = io.Copy(s, s)
					case portRefused:
						_, _ = io.WriteString(errStream, "connection refused")
					case portReject:
						_, _ = io.WriteString(s, "413")
					case portFlood:
						for b := make([]byte, 32<<10); ; {
							if _, err := s.Write(b); err != nil {
								return
							}
						}
					}
				}()
			case <-conn.CloseChan():
				return
			case <-quit:
				return
			}
		}
	}))
	t.Cleanup(func() { close(quit); k.closeTunnels(); k.Server.Close() })
	return k
}

// echo sends s through one connection and wants it back.
func echo(t *testing.T, f *Forwarder, p Pod, s string) {
	t.Helper()
	local, remote := tcpPair(t)
	done := make(chan error, 1)
	go func() { done <- f.Forward(context.Background(), p, 80, remote) }()
	if _, err := io.WriteString(local, s); err != nil {
		t.Fatal(err)
	}
	_ = local.CloseWrite()
	_ = local.SetReadDeadline(time.Now().Add(20 * time.Second))
	if b, err := io.ReadAll(local); err != nil || string(b) != s {
		t.Fatalf("got %d bytes, want %d: %v", len(b), len(s), err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func tcpPair(t *testing.T) (local, remote *net.TCPConn) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	c, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	r, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close(); r.Close() })
	return c.(*net.TCPConn), r.(*net.TCPConn)
}

var testPod = Pod{Namespace: "d", Name: "p", UID: "1"}

func TestForwardReusesTunnel(t *testing.T) {
	k := newFakeKubelet(t)
	f := NewForwarder(&rest.Config{Host: k.URL})
	for range 20 {
		echo(t, f, testPod, "hello")
	}
	echo(t, f, testPod, strings.Repeat("0123456789", 200_000))
	if n := k.tunnels.Load(); n != 1 {
		t.Errorf("%d tunnels for connections one after the other, want 1", n)
	}
	// a new pod with the same name is not reached through the old one's tunnel
	echo(t, f, Pod{Namespace: "d", Name: "p", UID: "2"}, "hello")
	if n := k.tunnels.Load(); n != 2 {
		t.Errorf("%d tunnels after the pod was replaced, want 2", n)
	}
	// nor is a tunnel used that was kept for too long
	f.mu.Lock()
	f.idle[testPod][0].since = time.Now().Add(-2 * idleTunnel)
	f.mu.Unlock()
	echo(t, f, testPod, "hello")
	if n := k.tunnels.Load(); n != 3 {
		t.Errorf("%d tunnels after one expired, want 3", n)
	}
	// or that the other end has closed
	k.closeTunnels()
	time.Sleep(100 * time.Millisecond) // until this end knows
	echo(t, f, testPod, "hello")
	if n := k.tunnels.Load(); n != 4 {
		t.Errorf("%d tunnels after the other end closed them, want 4", n)
	}
	// Close keeps none
	f.Close()
	echo(t, f, testPod, "hello")
	if n := k.tunnels.Load(); n != 5 || len(f.idle) != 0 {
		t.Errorf("%d tunnels and %d kept after Close, want 5 and 0", n, len(f.idle))
	}
}

func TestForwardFailure(t *testing.T) {
	k := newFakeKubelet(t)
	f := NewForwarder(&rest.Config{Host: k.URL})
	echo(t, f, testPod, "hello")
	_, remote := tcpPair(t)
	if err := f.Forward(context.Background(), testPod, 81, remote); err == nil || !strings.Contains(err.Error(), "port 81 of pod d/p: connection refused") {
		t.Errorf("got %v", err)
	}
	if len(f.idle) != 0 {
		t.Error("the tunnel was kept after a failure")
	}
	echo(t, f, testPod, "hello")

	_, remote = tcpPair(t)
	if err := f.Forward(context.Background(), Pod{Namespace: "d", Name: "gone"}, 80, remote); err == nil || !strings.Contains(err.Error(), "connect to pod d/gone") {
		t.Errorf("got %v", err)
	}
}

// An upload that the pod rejects ends, though the pod reads no more of it.
func TestForwardRejectedUpload(t *testing.T) {
	k := newFakeKubelet(t)
	f := NewForwarder(&rest.Config{Host: k.URL})
	local, remote := tcpPair(t)
	done := make(chan error, 1)
	go func() { done <- f.Forward(context.Background(), testPod, 83, remote) }()
	go func() { _, _ = io.Copy(local, zeros{}) }()
	select {
	case err := <-done:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("still open")
	}
	echo(t, f, testPod, "hello")
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }

// A program that stops reading does not hold up the others.
func TestForwardStalledReader(t *testing.T) {
	k := newFakeKubelet(t)
	f := NewForwarder(&rest.Config{Host: k.URL})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stalled := make(chan error, 1)
	local, remote := tcpPair(t)
	go func() { stalled <- f.Forward(ctx, testPod, 82, remote) }()
	if _, err := io.ReadFull(local, make([]byte, 1<<20)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond) // until all buffers are full
	for range 10 {
		echo(t, f, testPod, "hello")
	}
	cancel()
	if err := <-stalled; !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
	if n := k.tunnels.Load(); n != 2 {
		t.Errorf("%d tunnels, want 2", n)
	}
}

// A kept tunnel that accepts nothing any more is replaced.
func TestForwardStuckTunnel(t *testing.T) {
	k := newFakeKubelet(t)
	f := NewForwarder(&rest.Config{Host: k.URL})
	echo(t, f, testPod, "hello")
	k.stuck.Store(true)
	echo(t, f, testPod, "hello")
	if n := k.tunnels.Load(); n != 2 {
		t.Errorf("%d tunnels, want 2", n)
	}
}
