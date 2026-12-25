package main

import (
	"bufio"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/netip"
	"sync"
	"time"

	"github.com/xjasonlyu/tun2socks/v2/core/adapter"
	"gvisor.dev/gvisor/pkg/tcpip/stack"

	"github.com/fqix/theseus/internal/packets"
	"github.com/fqix/theseus/internal/tunctl"
)

const (
	// requestTimeout is how long a program that connects may take to say what it wants.
	requestTimeout = 10 * time.Second
	// acceptTimeout is how long Theseus may take to take over a connection.
	acceptTimeout = 10 * time.Second
	// udpIdle is how long packets between a program and an address belong
	// together, as long as none of them comes.
	udpIdle = time.Minute
)

// network is what a session has set up on the computer.
type network interface {
	Name() string
	// SetZones replaces the DNS domains that Theseus is asked for and returns
	// those that it left out.
	SetZones([]string) (skipped []string, err error)
	// SetRoutes replaces the networks that are taken over besides those of
	// the Config, and returns those that it left out.
	SetRoutes([]netip.Prefix) []tunctl.SkippedRoute
	Close()
}

// server is the service: it answers the requests that arrive on its socket.
type server struct {
	// setUp makes the network for a session; h gets the connections to it.
	setUp func(cfg tunctl.Config, h adapter.TransportHandler) (network, error)
	// check refuses connections that are not from the user it was installed for.
	check func(net.Conn) error

	starting sync.Mutex // held by the session, as there can be only one
	mu       sync.Mutex
	cur      *session
	quitting bool
}

func (s *server) serve(l net.Listener) error {
	for {
		c, err := l.Accept()
		if err != nil {
			return err
		}
		go s.handle(c)
	}
}

// close ends the session, if there is one, and waits until everything is undone.
func (s *server) close() {
	s.mu.Lock()
	s.quitting = true
	if s.cur != nil {
		s.cur.ctl.Close()
	}
	s.mu.Unlock()
	s.starting.Lock()
}

func (s *server) handle(c net.Conn) {
	defer c.Close()
	if err := s.check(c); err != nil {
		log.Print("refused a connection: ", err)
		return
	}
	_ = c.SetReadDeadline(time.Now().Add(requestTimeout))
	br := bufio.NewReader(c)
	var r tunctl.Request
	if line, err := br.ReadBytes('\n'); err != nil || json.Unmarshal(line, &r) != nil {
		return
	}
	_ = c.SetReadDeadline(time.Time{})
	switch r.Op {
	case tunctl.OpStatus:
		reply := tunctl.Reply{Version: tunctl.Version}
		s.mu.Lock()
		if s.cur != nil {
			reply.Interface = s.cur.name
		}
		s.mu.Unlock()
		_ = json.NewEncoder(c).Encode(reply)
	case tunctl.OpAccept:
		s.mu.Lock()
		cur := s.cur
		s.mu.Unlock()
		if cur != nil {
			cur.accept(r.ID, c, br)
		}
	case tunctl.OpStart:
		if err := s.session(c, br, r.Config); err != nil {
			log.Print("start: ", err)
			_ = json.NewEncoder(c).Encode(tunctl.Reply{Error: err.Error()})
		}
	}
}

// session sets up the network and keeps it until the connection ends.
func (s *server) session(c net.Conn, br *bufio.Reader, cfg *tunctl.Config) error {
	if cfg == nil {
		return errors.New("nothing to set up")
	}
	if err := validate(*cfg); err != nil {
		return err
	}
	if !s.starting.TryLock() {
		return errors.New("the virtual network is already in use by another Theseus")
	}
	defer s.starting.Unlock()
	cur := &session{cidr: cfg.CIDR, ctl: c, ready: make(chan struct{}), waiting: map[string]net.Conn{}, open: map[io.Closer]struct{}{}}
	n, err := s.setUp(*cfg, cur)
	if err != nil {
		return err
	}
	defer func() {
		s.mu.Lock()
		s.cur = nil
		s.mu.Unlock()
		n.Close()
		cur.closeAll()
		log.Printf("%s is down", n.Name())
	}()
	skipped, err := n.SetZones(cfg.Zones)
	if err != nil {
		return err
	}
	cur.name = n.Name()
	s.mu.Lock()
	if s.quitting {
		s.mu.Unlock()
		return errors.New("the service is stopping")
	}
	s.cur = cur
	s.mu.Unlock()
	log.Printf("%s is up with %d DNS domains", cur.name, len(cfg.Zones)-len(skipped))
	cur.send(tunctl.Reply{Version: tunctl.Version, Interface: cur.name, Skipped: skipped})
	close(cur.ready)
	for {
		line, err := br.ReadBytes('\n')
		if err != nil {
			return nil
		}
		var r tunctl.Request
		if json.Unmarshal(line, &r) != nil {
			return nil
		}
		var reply tunctl.Reply
		switch r.Op {
		case tunctl.OpZones:
			reply.Skipped, err = n.SetZones(r.Zones)
		case tunctl.OpRoutes:
			if err = validateRoutes(*cfg, r.Routes); err == nil {
				reply.SkippedRoutes = n.SetRoutes(r.Routes)
			}
		default:
			return nil
		}
		if err != nil {
			reply.Error = err.Error()
		}
		cur.send(reply)
	}
}

// session hands the connections to the interface over to Theseus.
type session struct {
	name  string
	cidr  netip.Prefix  // of the interface
	ready chan struct{} // closed when Theseus knows that the session has started

	sendMu sync.Mutex
	ctl    net.Conn // to the Theseus that started it

	mu      sync.Mutex
	closed  bool
	waiting map[string]net.Conn    // for Theseus to take them over
	open    map[io.Closer]struct{} // taken over
}

func (s *session) send(r tunctl.Reply) {
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	_ = s.ctl.SetWriteDeadline(time.Now().Add(acceptTimeout))
	if json.NewEncoder(s.ctl).Encode(r) != nil {
		s.ctl.Close()
	}
}

// HandleTCP implements adapter.TransportHandler.
func (s *session) HandleTCP(c adapter.TCPConn) { s.offer(c, c.ID(), false) }

// HandleUDP implements adapter.TransportHandler. c has the packets between
// one port of a program and one address.
func (s *session) HandleUDP(c adapter.UDPConn) {
	dst := c.ID().LocalAddress
	if ip, _ := netip.AddrFromSlice(dst.AsSlice()); toMany(ip, s.cidr) {
		c.Close()
		return
	}
	s.offer(c, c.ID(), true)
}

// toMany reports whether an address stands for all computers in a network, as
// those do where Windows and others look for printers and the like on each
// interface. Nothing in the cluster is meant by them.
func toMany(ip netip.Addr, cidr netip.Prefix) bool {
	last := cidr.Masked().Addr().As4()
	for i := cidr.Bits(); i < 32; i++ {
		last[i/8] |= 0x80 >> (i % 8)
	}
	return ip.IsMulticast() || ip == netip.AddrFrom4([4]byte{255, 255, 255, 255}) || ip == netip.AddrFrom4(last)
}

// offer asks Theseus to take over a connection.
func (s *session) offer(c net.Conn, dst stack.TransportEndpointID, udp bool) {
	id := rand.Text()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		c.Close()
		return
	}
	s.waiting[id] = c
	s.mu.Unlock()
	time.AfterFunc(acceptTimeout, func() {
		if c := s.take(id); c != nil {
			c.Close()
		}
	})
	ip, _ := netip.AddrFromSlice(dst.LocalAddress.AsSlice())
	go func() {
		select {
		case <-s.ready: // programs may already try while the network is set up
			s.send(tunctl.Reply{Open: &tunctl.Open{ID: id, Dst: netip.AddrPortFrom(ip, dst.LocalPort), UDP: udp}})
		case <-time.After(acceptTimeout):
		}
	}()
}

func (s *session) take(id string) net.Conn {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.waiting[id]
	delete(s.waiting, id)
	return c
}

// accept carries a connection between the program and Theseus. br has read
// from conn already.
func (s *session) accept(id string, conn net.Conn, br *bufio.Reader) {
	theirs := tunctl.Stream(conn, br)
	defer theirs.Close()
	c := s.take(id)
	if c == nil {
		return
	}
	defer c.Close()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.open[c], s.open[theirs] = struct{}{}, struct{}{}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.open, c)
		delete(s.open, theirs)
		s.mu.Unlock()
	}()
	if _, ok := c.(adapter.UDPConn); ok {
		packets.Pipe(idleConn{c}, packets.Conn{Conn: theirs})
		return
	}
	var wg sync.WaitGroup
	carry := func(dst net.Conn, src io.Reader) {
		if _, err := io.Copy(dst, src); err != nil {
			// one side is gone: without this, the other would wait for it
			c.Close()
			theirs.Close()
			return
		}
		if h, ok := dst.(interface{ CloseWrite() error }); ok {
			_ = h.CloseWrite()
		}
	}
	wg.Go(func() { carry(c, theirs) })
	wg.Go(func() { carry(theirs, c) })
	wg.Wait()
}

// idleConn is a UDP connection that ends when no packet has come for a while in either direction.
type idleConn struct{ net.Conn }

func (c idleConn) Read(b []byte) (int, error) {
	_ = c.SetReadDeadline(time.Now().Add(udpIdle))
	return c.Conn.Read(b)
}

func (c idleConn) Write(b []byte) (int, error) {
	_ = c.SetReadDeadline(time.Now().Add(udpIdle))
	return c.Conn.Write(b)
}

func (s *session) closeAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	for _, c := range s.waiting {
		c.Close()
	}
	clear(s.waiting)
	for c := range s.open {
		c.Close()
	}
}

// validate refuses what could take over more than a cluster's network: the
// service does as root what any program of the user asks.
func validate(cfg tunctl.Config) error {
	if cfg.DNSPort < 1024 || cfg.DNSPort > 65535 {
		return fmt.Errorf("DNS port %d is not allowed", cfg.DNSPort)
	}
	for _, p := range append([]netip.Prefix{cfg.CIDR}, cfg.Routes...) {
		if err := tunctl.ValidateNetwork(p); err != nil {
			return err
		}
	}
	if cfg.CIDR.Bits() > 28 {
		return fmt.Errorf("the network %s is too small for virtual addresses", cfg.CIDR)
	}
	if cfg.Search != "" && !searchRE.MatchString(cfg.Search) {
		return fmt.Errorf("%q cannot complete names", cfg.Search)
	}
	return nil
}

// validateRoutes is validate for the networks that a session takes over later.
func validateRoutes(cfg tunctl.Config, routes []netip.Prefix) error {
	for _, p := range routes {
		if err := tunctl.ValidateNetwork(p); err != nil {
			return err
		}
		for _, have := range append([]netip.Prefix{cfg.CIDR}, cfg.Routes...) {
			if p.Overlaps(have) {
				return fmt.Errorf("the network %s overlaps with %s, which is taken over already", p, have)
			}
		}
	}
	return nil
}
