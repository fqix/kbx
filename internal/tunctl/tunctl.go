// Package tunctl is how Theseus talks to theseus-tun, the background service
// that owns the virtual network interface. The service runs as root and gets
// no cluster credentials: it hands each connection that arrives on the
// interface to Theseus, over the local socket that both use for everything.
//
// Every message is a line of JSON. The connection that asked for the
// interface keeps it: when it closes, however Theseus ended, the service
// takes the interface, the routes and the DNS settings away.
package tunctl

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"sync"
	"time"
)

// Version is that of theseus-tun and of what it is asked. Raise it whenever
// cmd/theseus-tun or this package change: Theseus then asks the user for
// permission to replace the installed service, and only then.
const Version = 6

// What a Request can ask for.
const (
	OpStatus = "status"
	OpStart  = "start"
	OpZones  = "zones"  // on the connection that sent OpStart
	OpRoutes = "routes" // on the connection that sent OpStart
	OpAccept = "accept" // takes over a connection; its data follows
)

// Request is a message to the service.
type Request struct {
	Op     string   `json:"op"`
	Config *Config  `json:"config,omitempty"` // for OpStart
	Zones  []string `json:"zones,omitempty"`  // for OpZones
	// Routes, for OpRoutes, are networks to take over besides those in the
	// Config, as long as nothing else on the computer uses them.
	Routes []netip.Prefix `json:"routes,omitempty"`
	ID     string         `json:"id,omitempty"` // for OpAccept, from Open
}

// Config is what the service sets up.
type Config struct {
	CIDR    netip.Prefix   `json:"cidr"`             // of the virtual addresses
	Routes  []netip.Prefix `json:"routes,omitempty"` // networks of the cluster to take over as well
	Zones   []string       `json:"zones"`            // DNS domains to ask Theseus for
	DNSPort int            `json:"dns_port"`         // where Theseus answers, on 127.0.0.1
	// Search is the domain that completes bare names, such as
	// dev.svc.cluster.local, on Linux and Windows: they send no such name to a
	// DNS server as it is. macOS does, for the Zones that are the names of Services.
	Search string `json:"search,omitempty"`
}

// Reply is a message from the service: the answer to a request, or after
// OpStart also a connection to take over.
type Reply struct {
	Error     string `json:"error,omitempty"`
	Version   int    `json:"version,omitempty"`
	Interface string `json:"interface,omitempty"` // empty when there is none
	// Skipped are the zones that were not set up, because something else on
	// the computer has them or because they belong to everyone, such as com.
	Skipped []string `json:"skipped,omitempty"`
	// SkippedRoutes are those of OpRoutes that were not taken over.
	SkippedRoutes []SkippedRoute `json:"skipped_routes,omitempty"`
	Open          *Open          `json:"open,omitempty"`
}

// SkippedRoute is a network that was not taken over.
type SkippedRoute struct {
	Network netip.Prefix `json:"network"`
	Used    netip.Prefix `json:"used"`            // the network of a route that something else has; zero if there is none
	Error   string       `json:"error,omitempty"` // what else went wrong
}

// Open is a connection that a program made to an address on the interface, or
// packets that it sends there.
type Open struct {
	ID  string         `json:"id"`
	Dst netip.AddrPort `json:"dst"`
	// UDP says that what follows are the packets of one program to Dst and
	// back, as packets.Conn carries them.
	UDP bool `json:"udp,omitempty"`
}

// Network is "tcp" or "udp".
func (o Open) Network() string {
	if o.UDP {
		return "udp"
	}
	return "tcp"
}

// ErrNotRunning says that the service is not installed or does not run.
var ErrNotRunning = errors.New("the theseus-tun service is not running")

// How long the service may take to answer: callTimeout for what is no work,
// setUpTimeout for the interface, the routes and the DNS settings, for which
// it runs the system's programs. A busy Windows took 75 seconds to make the
// interface. They are variables for the tests.
var (
	callTimeout  = 20 * time.Second
	setUpTimeout = 3 * time.Minute
)

// call opens a connection to the service with a request.
func call(socket string, r Request) (net.Conn, error) {
	c, err := net.DialTimeout("unix", socket, callTimeout)
	for start := time.Now(); err != nil && busy(err) && time.Since(start) < callTimeout; {
		time.Sleep(10 * time.Millisecond)
		c, err = net.DialTimeout("unix", socket, callTimeout)
	}
	if err != nil {
		return nil, fmt.Errorf("%w (%v)", ErrNotRunning, err)
	}
	if err := json.NewEncoder(c).Encode(r); err != nil {
		c.Close()
		return nil, fmt.Errorf("write to theseus-tun: %w", err)
	}
	return c, nil
}

func read(br *bufio.Reader) (Reply, error) {
	var r Reply
	line, err := br.ReadBytes('\n')
	if err != nil {
		return r, fmt.Errorf("read from theseus-tun: %w", err)
	}
	if err := json.Unmarshal(line, &r); err != nil {
		return r, fmt.Errorf("read from theseus-tun: %w", err)
	}
	if r.Error != "" {
		return r, errors.New(r.Error)
	}
	return r, nil
}

// Status asks the service for its version and interface.
func Status(socket string) (Reply, error) {
	c, err := call(socket, Request{Op: OpStatus})
	if err != nil {
		return Reply{}, err
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(callTimeout))
	return read(bufio.NewReader(c))
}

// Session is the use of the virtual interface, until Close.
type Session struct {
	Interface string

	socket  string
	conn    net.Conn
	mu      sync.Mutex // one request at a time
	replies chan Reply
	done    chan struct{}
	silent  error // set before conn is closed for an answer that did not come
}

// inUse is what the service answers while it has a session, also one that is
// setting up the interface or taking it away.
const inUse = "the virtual network is already in use by another Theseus"

// Start sets up the interface and calls handle, each time in its own
// goroutine, with the connections that programs make to it; handle closes
// them. It also returns the zones that were skipped. It waits for the
// interface until ctx is done.
func Start(ctx context.Context, socket string, cfg Config, handle func(o Open, conn net.Conn)) (*Session, []string, error) {
	for timeout := time.After(setUpTimeout); ; {
		s, skipped, err := start(ctx, socket, cfg, handle)
		if err == nil || err.Error() != inUse {
			return s, skipped, err
		}
		// Without an interface, the service is busy with one that it makes
		// for a Start that was given up, or takes away after a Close: it
		// cannot be interrupted, and is free soon.
		if r, serr := Status(socket); serr != nil || r.Interface != "" {
			return nil, nil, err
		}
		select {
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		case <-timeout:
			return nil, nil, err
		case <-time.After(callTimeout / 20):
		}
	}
}

func start(ctx context.Context, socket string, cfg Config, handle func(o Open, conn net.Conn)) (*Session, []string, error) {
	c, err := call(socket, Request{Op: OpStart, Config: &cfg})
	if err != nil {
		return nil, nil, err
	}
	stop := context.AfterFunc(ctx, func() { c.Close() })
	_ = c.SetReadDeadline(time.Now().Add(setUpTimeout))
	br := bufio.NewReader(c)
	r, err := read(br)
	if !stop() { // ctx is done
		c.Close()
		return nil, nil, ctx.Err()
	}
	if err != nil {
		c.Close()
		if errors.Is(err, os.ErrDeadlineExceeded) {
			err = fmt.Errorf("theseus-tun has not set up the network interface in %s", setUpTimeout)
		}
		return nil, nil, err
	}
	_ = c.SetReadDeadline(time.Time{})
	s := &Session{Interface: r.Interface, socket: socket, conn: c, replies: make(chan Reply), done: make(chan struct{})}
	go s.serve(br, handle)
	return s, r.Skipped, nil
}

func (s *Session) serve(br *bufio.Reader, handle func(Open, net.Conn)) {
	defer close(s.done)
	defer s.conn.Close()
	for {
		line, err := br.ReadBytes('\n')
		if err != nil {
			return
		}
		var r Reply
		if json.Unmarshal(line, &r) != nil {
			return
		}
		if r.Open == nil {
			select {
			case s.replies <- r:
			case <-time.After(callTimeout): // ask gave up
			}
			continue
		}
		go func() {
			if c, err := call(s.socket, Request{Op: OpAccept, ID: r.Open.ID}); err == nil {
				handle(*r.Open, Stream(c, bufio.NewReader(c)))
			}
		}()
	}
}

// SetZones replaces the DNS domains. It returns those that were skipped.
func (s *Session) SetZones(ctx context.Context, zones []string) ([]string, error) {
	r, err := s.ask(ctx, Request{Op: OpZones, Zones: zones})
	return r.Skipped, err
}

// SetRoutes replaces the networks that are taken over besides those in the
// Config. It returns those that were skipped, because something else on the
// computer uses them. That can change: ask again from time to time.
func (s *Session) SetRoutes(ctx context.Context, routes []netip.Prefix) ([]SkippedRoute, error) {
	r, err := s.ask(ctx, Request{Op: OpRoutes, Routes: routes})
	return r.SkippedRoutes, err
}

// ask sends a request on the session's own connection. Once ctx is done it
// waits for the answer only a little longer: the service is not interrupted,
// and Close finds it idle when the answer still comes. Without it, the
// session is over.
func (s *Session) ask(ctx context.Context, r Request) (Reply, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return Reply{}, err
	}
	if err := json.NewEncoder(s.conn).Encode(r); err != nil {
		return Reply{}, fmt.Errorf("write to theseus-tun: %w", err)
	}
	gaveUp, timeout := ctx.Done(), time.After(setUpTimeout)
	for {
		select {
		case r := <-s.replies:
			if r.Error != "" {
				return Reply{}, errors.New(r.Error)
			}
			return r, nil
		case <-s.done:
			return Reply{}, fmt.Errorf("read from theseus-tun: %w", io.ErrUnexpectedEOF)
		case <-gaveUp:
			gaveUp, timeout = nil, time.After(callTimeout)
		case <-timeout:
			err := ctx.Err()
			if err == nil {
				err = fmt.Errorf("theseus-tun has not answered for %s", setUpTimeout)
				s.silent = err
			}
			s.conn.Close() // what comes next could be the answer to this request
			return Reply{}, err
		}
	}
}

// Done is closed when the interface is gone, also when the service ended.
func (s *Session) Done() <-chan struct{} { return s.done }

// Err says, once Done is closed, whether the session ended because the
// service did not answer a request.
func (s *Session) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.silent
}

// Close gives the interface back and waits until the service has taken it away.
func (s *Session) Close() {
	if c, ok := s.conn.(*net.UnixConn); ok && c.CloseWrite() == nil {
		select {
		case <-s.done:
			return
		case <-time.After(callTimeout / 4):
		}
	}
	s.conn.Close()
	<-s.done
}
