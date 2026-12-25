package relay

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// baggageKey is the member of the W3C baggage header that is matched as
	// well, as services with OpenTelemetry pass that header on by themselves.
	baggageKey = "theseus-route"
	// sniffSize is enough to tell HTTP from other protocols.
	sniffSize = 8
	// sniffWait is how long a client may take to send something before its
	// connection is taken for one where the server speaks first, such as MySQL.
	sniffWait = time.Second
	// sniffWaitAll is the same when all requests go to one computer: a wrong
	// guess only means that the connection cannot change over when that is gone.
	sniffWaitAll = 100 * time.Millisecond
	dialTimeout  = 5 * time.Second
)

var (
	// ErrGone says that a computer could not be reached and has received
	// nothing, so that the pods can be asked instead.
	ErrGone = errors.New("the computer is not connected any more")
	// ErrRefused says that nothing listens on the computer's port.
	ErrRefused = errors.New("nothing listens on the port of the computer")
	errClosing = errors.New("the relay is ending")
)

// Tunnel leads to a user's computer.
type Tunnel interface {
	// Open connects to what stands for a port of the pods. It returns ErrGone
	// or ErrRefused if it cannot, and does not take long to find out.
	// For UDP, the connection carries packets.Conn.
	Open(ctx context.Context, port Port) (net.Conn, error)
	Done() <-chan struct{} // closed when the computer is gone
	Close()
}

// Claim is the connections that a user wants on their computer.
type Claim struct {
	// ID stays the same when a user connects again. The relay may not know yet
	// that the earlier connection has ended.
	ID    string `json:"id"`
	User  string `json:"user"`
	Ports []Port `json:"ports"`
	// Header and Value are those of the requests to take. Without a value it
	// is every connection that no other claim takes.
	Header string `json:"header,omitempty"`
	Value  string `json:"value,omitempty"`
}

func (c Claim) all() bool { return c.Value == "" }

func (c Claim) matches(h http.Header) bool {
	return slices.Contains(h.Values(c.Header), c.Value) || baggage(h) == c.Value
}

func (c Claim) conflicts(o Claim) bool {
	// the value alone counts, as it is also looked for in the baggage
	return c.Value == o.Value && slices.ContainsFunc(c.Ports, func(p Port) bool { return slices.Contains(o.Ports, p) })
}

func (c Claim) check() error {
	switch {
	case len(c.Ports) == 0:
		return errors.New("no port is given")
	case !c.all() && c.Header == "":
		return errors.New("no header is given")
	case !c.all() && slices.ContainsFunc(c.Ports, func(p Port) bool { return p.UDP }):
		return errors.New("only HTTP requests have a header, not UDP packets")
	}
	return nil
}

// baggage returns the value of Theseus's member of the baggage header.
func baggage(h http.Header) string {
	for _, l := range h.Values("Baggage") {
		for m := range strings.SplitSeq(l, ",") {
			m, _, _ = strings.Cut(m, ";") // its properties
			if k, v, ok := strings.Cut(m, "="); ok && strings.TrimSpace(k) == baggageKey {
				return strings.TrimSpace(v)
			}
		}
	}
	return ""
}

// session is a user who is connected.
type session struct {
	Claim
	tunnel Tunnel
	since  time.Time
	hits   int // guarded by Router.mu
	h1, h2 *http.Transport
}

func (s *session) alive() bool {
	select {
	case <-s.tunnel.Done():
		return false
	default:
		return true
	}
}

// toPods reports whether the pods should answer after a computer could not be
// reached with err. Who takes everything must not break the Service for
// others while the program on the computer does not run. With a header, the
// user would wonder why the pods answer.
func (s *session) toPods(err error) bool {
	return errors.Is(err, ErrGone) || s.all() && errors.Is(err, ErrRefused)
}

// Router passes the connections to a relay's ports on.
type Router struct {
	origin string // the host that leads to the pods; empty if there are none
	h1, h2 *http.Transport

	mu       sync.Mutex
	sessions []*session
	closing  bool
	servers  []*http.Server
	last     time.Time // when somebody was connected
	// away are the IDs of users whose computers went away without a word.
	// They may come back, so the relay does not end early when others leave.
	away   map[string]bool
	sniff  map[Port]time.Duration // how long to wait for a client to speak first
	others int                    // requests and connections that went to the pods
}

// NewRouter creates a Router. origin is empty for a Service of its own.
func NewRouter(origin string) *Router {
	d := &net.Dialer{Timeout: dialTimeout}
	r := &Router{origin: origin, last: time.Now(), sniff: map[Port]time.Duration{}, away: map[string]bool{}}
	r.h1, r.h2 = transports(d.DialContext)
	return r
}

// transports returns one for HTTP/1 and one for HTTP/2, as a request is
// passed on in the version that it came in. gRPC needs that.
func transports(dial func(ctx context.Context, network, addr string) (net.Conn, error)) (h1, h2 *http.Transport) {
	var one, two http.Protocols
	one.SetHTTP1(true)
	two.SetUnencryptedHTTP2(true)
	t := func(p *http.Protocols) *http.Transport {
		return &http.Transport{DialContext: dial, Protocols: p, DisableCompression: true, MaxIdleConnsPerHost: 100, IdleConnTimeout: 90 * time.Second}
	}
	return t(&one), t(&two)
}

// Join lets a user take part until the tunnel ends.
func (r *Router) Join(c Claim, t Tunnel) error {
	if err := c.check(); err != nil {
		return err
	}
	s := &session{Claim: c, tunnel: t, since: time.Now()}
	s.h1, s.h2 = transports(func(ctx context.Context, _, addr string) (net.Conn, error) {
		_, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		n, err := strconv.Atoi(port)
		if err != nil {
			return nil, err
		}
		return t.Open(ctx, Port{Number: n})
	})
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closing {
		return errClosing
	}
	for _, o := range r.sessions {
		if o.alive() && o.ID != c.ID && o.conflicts(c) {
			if o.all() {
				return fmt.Errorf("%s already receives all requests", o.User)
			}
			return fmt.Errorf("%s already uses the value %q", o.User, c.Value)
		}
	}
	r.leaveLocked(c.ID)
	delete(r.away, c.ID)
	r.sessions = append(r.sessions, s)
	wait := sniffWait
	if c.all() {
		wait = sniffWaitAll
	}
	for _, p := range c.Ports { // it stays when the user is gone, who may come back
		r.sniff[p] = max(r.sniff[p], wait)
	}
	go func() {
		<-t.Done()
		r.mu.Lock()
		if i := slices.Index(r.sessions, s); i >= 0 { // it did not leave
			r.sessions = slices.Delete(r.sessions, i, i+1)
			r.away[s.ID] = true
		}
		r.last = time.Now()
		r.mu.Unlock()
		s.h1.CloseIdleConnections()
		s.h2.CloseIdleConnections()
	}()
	return nil
}

func (r *Router) leaveLocked(id string) bool {
	n := len(r.sessions)
	r.sessions = slices.DeleteFunc(r.sessions, func(s *session) bool {
		if s.ID != id {
			return false
		}
		s.tunnel.Close()
		return true
	})
	return len(r.sessions) < n
}

// Leave ends a user's part. If nobody else is connected or may come back,
// Close returns true from now on, without waiting. It reports whether that is
// so. Somebody who has not been connected does not end the relay of others,
// unless they created it.
func (r *Router) Leave(id string, creator bool) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	known := r.leaveLocked(id) || r.away[id]
	delete(r.away, id)
	if (known || creator) && len(r.sessions) == 0 && len(r.away) == 0 {
		r.closing = true
	}
	return r.closing
}

// Drain ends the connections that clients keep for more requests, each after
// the request that it carries, so that they connect to the pods.
func (r *Router) Drain() {
	r.mu.Lock()
	servers := slices.Clone(r.servers)
	r.mu.Unlock()
	for _, s := range servers {
		s.SetKeepAlivesEnabled(false)
	}
}

// Close refuses users from now on if nobody has been connected for a time.
// It reports whether it does. The connections are still served.
func (r *Router) Close(idle time.Duration) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.closing && (len(r.sessions) > 0 || time.Since(r.last) < idle) {
		return false
	}
	r.closing = true
	return true
}

// User is a user who is connected.
type User struct {
	Claim
	Since time.Time `json:"since"`
	Hits  int       `json:"hits"` // requests, connections and UDP packets that the user got
}

// Status is who is connected, and what became of the requests.
type Status struct {
	Users  []User `json:"users"`
	Others int    `json:"others"` // requests, connections and UDP packets that went to the pods
}

// Status returns the current status.
func (r *Router) Status() Status {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := Status{Users: []User{}, Others: r.others}
	for _, o := range r.sessions {
		s.Users = append(s.Users, User{Claim: o.Claim, Since: o.since, Hits: o.hits})
	}
	return s
}

// find returns who gets a request, or nil for the pods. Without a header it
// is a connection that is not HTTP.
func (r *Router) find(port Port, h http.Header) *session {
	r.mu.Lock()
	defer r.mu.Unlock()
	var all *session
	for _, s := range r.sessions {
		switch {
		case !s.alive() || !slices.Contains(s.Ports, port):
		case s.all():
			all = s
		case h != nil && s.matches(h):
			return s
		}
	}
	return all
}

func (r *Router) count(s *session) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if s != nil {
		s.hits++
	} else {
		r.others++
	}
}

// miss counts a request for the pods that pick counted for a user, whose
// computer could not be reached.
func (r *Router) miss(s *session) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s.hits--
	r.others++
}

// pick is find for a request that is counted.
func (r *Router) pick(port Port, h http.Header) *session {
	s := r.find(port, h)
	r.count(s)
	return s
}

// Serve passes on the connections to one of the pods' ports until l is closed.
func (r *Router) Serve(l net.Listener, number int) error {
	port := Port{Number: number}
	hl := &connListener{addr: l.Addr(), conns: make(chan net.Conn), done: make(chan struct{})}
	defer hl.Close()
	var p http.Protocols
	p.SetHTTP1(true)
	p.SetUnencryptedHTTP2(true)
	srv := &http.Server{Handler: r.handler(port), Protocols: &p, ReadHeaderTimeout: time.Minute}
	r.mu.Lock()
	r.servers = append(r.servers, srv)
	r.mu.Unlock()
	go func() { _ = srv.Serve(hl) }()
	for {
		c, err := l.Accept()
		if err != nil {
			if t, ok := errors.AsType[net.Error](err); ok && t.Timeout() {
				continue
			}
			return err
		}
		go r.accept(hl, port, c)
	}
}

// accept finds out what a connection carries. HTTP is passed on request by
// request, and anything else as it is.
func (r *Router) accept(hl *connListener, port Port, c net.Conn) {
	b := &bufferedConn{Conn: c, r: bufio.NewReader(c)}
	r.mu.Lock()
	// also when nobody is connected: this relay may have taken the place of
	// another, whose users come back while clients keep their connections
	wait := cmp.Or(r.sniff[port], sniffWaitAll)
	r.mu.Unlock()
	_ = c.SetReadDeadline(time.Now().Add(wait))
	start, _ := b.r.Peek(sniffSize)
	_ = c.SetReadDeadline(time.Time{})
	if isHTTP(start) {
		hl.put(b)
		return
	}
	r.raw(port, b)
}

// isHTTP reports whether a connection starts as HTTP/1 or HTTP/2 does: with a method and a space.
func isHTTP(start []byte) bool {
	if len(start) < sniffSize {
		return false
	}
	for i, c := range start {
		if c == ' ' {
			return i > 0
		}
		if c < 'A' || c > 'Z' {
			return false
		}
	}
	return true // a long method such as PROPFIND
}

// raw passes a connection on as it is.
func (r *Router) raw(port Port, c net.Conn) {
	defer c.Close()
	var to net.Conn
	err := ErrGone
	s := r.pick(port, nil)
	if s != nil {
		to, err = s.tunnel.Open(context.Background(), port)
	}
	if (s == nil || s.toPods(err)) && r.origin != "" {
		if s != nil {
			r.miss(s)
		}
		to, err = net.DialTimeout("tcp", net.JoinHostPort(r.origin, strconv.Itoa(port.Number)), dialTimeout)
	}
	if err != nil {
		return
	}
	defer to.Close()
	pipe(c, to)
}

// pipe copies between two connections until both directions have ended, or one has failed.
func pipe(a, b io.ReadWriteCloser) {
	one := func(dst, src io.ReadWriteCloser, done chan<- struct{}) {
		if _, err := io.Copy(dst, src); err != nil {
			_, _ = a.Close(), b.Close()
		} else {
			closeWrite(dst)
		}
		done <- struct{}{}
	}
	done := make(chan struct{}, 2)
	go one(a, b, done)
	one(b, a, done)
	<-done
	<-done
}

// closeWrite tells the other end that nothing more comes, and closes the
// connection if that cannot be told apart.
func closeWrite(c io.Closer) {
	if w, ok := c.(interface{ CloseWrite() error }); ok {
		_ = w.CloseWrite()
		return
	}
	_ = c.Close()
}

// handler passes on the requests to one of the pods' ports.
func (r *Router) handler(port Port) http.Handler {
	p := strconv.Itoa(port.Number)
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		s := r.pick(port, req.Header)
		if s == nil && r.origin == "" {
			http.Error(w, "theseus: nobody is connected", http.StatusServiceUnavailable)
			return
		}
		version := func(h1, h2 *http.Transport) *http.Transport {
			if req.ProtoMajor == 2 {
				return h2
			}
			return h1
		}
		origin := net.JoinHostPort(r.origin, p)
		host, transport := origin, http.RoundTripper(version(r.h1, r.h2))
		if s != nil {
			host = net.JoinHostPort("computer", p)
			if r.origin == "" {
				transport = version(s.h1, s.h2)
			} else {
				transport = fallback{to: version(s.h1, s.h2), session: s, miss: r.miss, origin: transport, host: origin}
			}
		}
		(&httputil.ReverseProxy{
			Transport:     transport,
			FlushInterval: -1, // the relay must not hold back what is streamed
			Rewrite: func(pr *httputil.ProxyRequest) {
				pr.Out.URL.Scheme, pr.Out.URL.Host, pr.Out.URL.RawQuery = "http", host, pr.In.URL.RawQuery
				pr.Out.Host = pr.In.Host
				// as they came: the pods must not see a difference
				for _, h := range []string{"Forwarded", "X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto"} {
					if v, ok := pr.In.Header[h]; ok {
						pr.Out.Header[h] = v
					}
				}
			},
			ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
				if s != nil {
					err = fmt.Errorf("port %s for %s: %w", p, cmp.Or(s.User, "a user"), err)
				}
				http.Error(w, "theseus: "+err.Error(), http.StatusBadGateway)
			},
		}).ServeHTTP(w, req)
	})
}

// fallback asks the pods when a computer could not be reached.
type fallback struct {
	to, origin http.RoundTripper
	session    *session
	miss       func(*session)
	host       string // of the origin
}

func (f fallback) RoundTrip(req *http.Request) (*http.Response, error) {
	out, body := req, (*untouchedBody)(nil)
	if req.Body != nil && req.Body != http.NoBody {
		body = &untouchedBody{r: req.Body}
		out = req.Clone(req.Context())
		out.Body = body
	}
	res, err := f.to.RoundTrip(out)
	if err == nil || body != nil && body.read.Load() {
		return res, err
	}
	// a computer that went away with a request may have seen it, which does
	// not matter if the request only reads
	reads := req.Method == http.MethodGet || req.Method == http.MethodHead || req.Method == http.MethodOptions
	if !f.session.toPods(err) && (!reads || f.session.alive() || req.Context().Err() != nil) {
		return nil, err
	}
	f.miss(f.session)
	req = req.Clone(req.Context())
	req.URL.Host = f.host
	return f.origin.RoundTrip(req)
}

// untouchedBody keeps a request's body open for a second try, and knows if
// the first has read any of it. The server closes the body in the end.
type untouchedBody struct {
	r    io.Reader
	read atomic.Bool
}

func (b *untouchedBody) Read(p []byte) (int, error) {
	b.read.Store(true)
	return b.r.Read(p)
}

func (b *untouchedBody) Close() error { return nil }

// bufferedConn is a connection of which the start has been looked at.
type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *bufferedConn) Read(b []byte) (int, error) { return c.r.Read(b) }

func (c *bufferedConn) CloseWrite() error {
	if w, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return w.CloseWrite()
	}
	return c.Conn.Close()
}

// connListener hands connections to an http.Server.
type connListener struct {
	addr  net.Addr
	conns chan net.Conn
	done  chan struct{}
	once  sync.Once
}

func (l *connListener) put(c net.Conn) {
	select {
	case l.conns <- c:
	case <-l.done:
		_ = c.Close()
	}
}

func (l *connListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *connListener) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}

func (l *connListener) Addr() net.Addr { return l.addr }
