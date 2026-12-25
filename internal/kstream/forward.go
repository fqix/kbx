package kstream

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/httpstream"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/portforward"
)

const (
	// idleTunnel is how long a tunnel to a pod is kept for the next connection.
	idleTunnel = time.Minute
	// reuseTimeout is how long a kept tunnel may take to accept a connection
	// before a new one is opened: the network may have changed meanwhile, or
	// the other end be stuck on data that the pod never read.
	reuseTimeout = 3 * time.Second
	// endTimeout is how long each side may take to end a connection that the
	// pod has finished, for its tunnel to be used again.
	endTimeout = 2 * time.Second
)

// Pod is the pod that a connection is forwarded to. The UID tells it from an
// earlier pod with the same name, as StatefulSets have them.
type Pod struct {
	Namespace string
	Name      string
	UID       types.UID
}

// Forwarder forwards connections to pod ports. Opening a tunnel to a pod
// takes several round trips to the API server and the kubelet, so one whose
// connection ended well is used again for the next connection to the pod.
//
// A tunnel carries one connection at a time. It could carry more, but its
// protocol (SPDY as Kubernetes uses it) has no flow control: when one program
// stops reading, such as in a debugger, the others in the tunnel would hang.
type Forwarder struct {
	dial func(Pod) (httpstream.Connection, error)

	mu     sync.Mutex
	idle   map[Pod][]*tunnel // the most recently used last
	closed bool
}

// tunnel is a port-forward connection to a pod.
type tunnel struct {
	conn     httpstream.Connection
	requests int       // made so far, which numbers them
	since    time.Time // when it became idle
	expire   *time.Timer
}

// NewForwarder creates a Forwarder for the cluster of rc.
func NewForwarder(rc *rest.Config) *Forwarder {
	return &Forwarder{idle: map[Pod][]*tunnel{}, dial: func(p Pod) (httpstream.Connection, error) {
		kc, err := kubernetes.NewForConfig(rc)
		if err != nil {
			return nil, err
		}
		dialer, err := dialerFor(rc, kc.CoreV1().RESTClient().Post().Resource("pods").Namespace(p.Namespace).Name(p.Name).SubResource("portforward").URL())
		if err != nil {
			return nil, err
		}
		conn, _, err := dialer.Dial(portforward.PortForwardProtocolV1Name)
		return conn, err
	}}
}

// Close closes the tunnels that no connection uses, and from then on each of
// the others when its connection ends.
func (f *Forwarder) Close() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	for p := range f.idle {
		f.dropLocked(p)
	}
}

// ConnectError says that a pod could not be reached. The local connection has
// not been touched, so that another pod can be tried for it.
type ConnectError struct {
	Pod Pod
	Err error
}

func (e *ConnectError) Error() string {
	return fmt.Sprintf("connect to pod %s/%s: %v", e.Pod.Namespace, e.Pod.Name, e.Err)
}

func (e *ConnectError) Unwrap() error { return e.Err }

// Forward forwards one connection to a pod's port until either side closes it
// or ctx ends. It closes conn, except after a *ConnectError.
func (f *Forwarder) Forward(ctx context.Context, p Pod, port int, conn io.ReadWriteCloser) error {
	t, s, err := f.open(p, port)
	if err != nil {
		return err
	}
	reusable := false
	defer func() {
		if reusable {
			t.conn.RemoveStreams(s.err, s.data)
			f.keep(p, t)
		} else {
			t.close()
		}
	}()

	remoteErr := make(chan error, 1)
	go func() {
		msg, err := io.ReadAll(s.err)
		switch {
		case err != nil:
			remoteErr <- fmt.Errorf("read error stream: %w", err)
		case len(msg) > 0:
			remoteErr <- fmt.Errorf("port %d of pod %s/%s: %s", port, p.Namespace, p.Name, msg)
		default:
			remoteErr <- nil
		}
	}()
	received := make(chan error, 1)
	go func() { // pod -> local
		_, err := io.Copy(conn, s.data)
		conn.Close()
		received <- err
	}()
	sent := make(chan struct{})
	go func() { // local -> pod; closing the write side tells the pod the client is done
		_, _ = io.Copy(s.data, conn)
		s.data.Close()
		close(sent)
	}()

	select {
	case err := <-received:
		if err != nil {
			return nil // the client went away while the pod was sending
		}
		select {
		case err := <-remoteErr:
			if err != nil {
				return err
			}
		case <-time.After(endTimeout):
			return nil
		}
	case err := <-remoteErr:
		if err != nil {
			conn.Close()
			return err
		}
		select {
		case err := <-received:
			if err != nil {
				return nil
			}
		case <-ctx.Done():
			conn.Close()
			return ctx.Err()
		}
	case <-ctx.Done():
		conn.Close()
		return ctx.Err()
	}
	select {
	case <-sent:
		reusable = true
	case <-time.After(endTimeout): // stuck on data that the pod does not read any more
	}
	return nil
}

// open starts a connection to a pod's port, in a kept tunnel if there is one.
func (f *Forwarder) open(p Pod, port int) (*tunnel, streams, error) {
	if t := f.take(p); t != nil {
		if s, err := t.request(port, reuseTimeout); err == nil {
			return t, s, nil
		}
		t.close()
		f.mu.Lock()
		f.dropLocked(p) // the others are likely no better
		f.mu.Unlock()
	}
	conn, err := f.dial(p)
	if err != nil {
		return nil, streams{}, &ConnectError{p, err}
	}
	t := &tunnel{conn: conn}
	s, err := t.request(port, time.Minute)
	if err != nil {
		t.close()
		return nil, streams{}, &ConnectError{p, err}
	}
	return t, s, nil
}

// close closes the tunnel without waiting, as that may take until the network gives up.
func (t *tunnel) close() { go t.conn.Close() }

// streams are what a forwarded connection consists of in a tunnel.
type streams struct {
	err  httpstream.Stream // says why the other end gave up
	data httpstream.Stream
}

// request starts a connection to a port in the tunnel.
func (t *tunnel) request(port int, timeout time.Duration) (streams, error) {
	id := strconv.Itoa(t.requests)
	t.requests++
	create := func(streamType string) (httpstream.Stream, error) {
		h := http.Header{}
		h.Set(corev1.PortHeader, strconv.Itoa(port))
		h.Set(corev1.PortForwardRequestIDHeader, id)
		h.Set(corev1.StreamType, streamType)
		return t.conn.CreateStream(h)
	}
	type result struct {
		streams
		failed error
	}
	done := make(chan result, 1)
	go func() {
		var r result
		if r.err, r.failed = create(corev1.StreamTypeError); r.failed == nil {
			r.err.Close() // nothing is sent on it
			r.data, r.failed = create(corev1.StreamTypeData)
		}
		done <- r
	}()
	select {
	case r := <-done:
		return r.streams, r.failed
	case <-time.After(timeout):
		return streams{}, errors.New("timed out")
	}
}

// keep holds on to a tunnel for the next connection to the pod.
func (f *Forwarder) keep(p Pod, t *tunnel) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		t.close()
		return
	}
	t.since = time.Now().Round(0) // the wall clock, as timers may stand still while the computer sleeps
	t.expire = time.AfterFunc(idleTunnel, func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		if i := slices.Index(f.idle[p], t); i >= 0 {
			f.setIdleLocked(p, slices.Delete(f.idle[p], i, i+1))
			t.close()
		}
	})
	f.idle[p] = append(f.idle[p], t)
}

// take returns the kept tunnel to a pod that was used last, or nil.
func (f *Forwarder) take(p Pod) *tunnel {
	f.mu.Lock()
	defer f.mu.Unlock()
	for l := f.idle[p]; len(l) > 0; l = f.idle[p] {
		t := l[len(l)-1]
		f.setIdleLocked(p, l[:len(l)-1])
		t.expire.Stop()
		select {
		case <-t.conn.CloseChan(): // the other end closed it
			continue
		default:
		}
		if time.Since(t.since) < idleTunnel {
			return t
		}
		t.close()
	}
	return nil
}

// dropLocked closes the kept tunnels to a pod.
func (f *Forwarder) dropLocked(p Pod) {
	for _, t := range f.idle[p] {
		t.expire.Stop()
		t.close()
	}
	delete(f.idle, p)
}

func (f *Forwarder) setIdleLocked(p Pod, l []*tunnel) {
	if len(l) == 0 {
		delete(f.idle, p)
		return
	}
	f.idle[p] = l
}
