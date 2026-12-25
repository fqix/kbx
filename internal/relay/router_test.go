package relay

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// computer is a Tunnel to a server in the test.
type computer struct {
	addr string
	err  error // returned by Open
	done chan struct{}
	once sync.Once
}

func (c *computer) Open(ctx context.Context, _ Port) (net.Conn, error) {
	if c.err != nil {
		return nil, c.err
	}
	return (&net.Dialer{}).DialContext(ctx, "tcp", c.addr)
}

func tcp(numbers ...int) []Port {
	var out []Port
	for _, n := range numbers {
		out = append(out, Port{Number: n})
	}
	return out
}

func (c *computer) Close() {}

func (c *computer) Done() <-chan struct{} { return c.done }

// web starts an HTTP/1 and HTTP/2 server that answers with its name and what it got.
func web(t *testing.T, name string) *computer {
	t.Helper()
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/trailer" {
			w.Header().Set("Trailer", "Grpc-Status")
			_, _ = io.WriteString(w, name)
			w.Header().Set("Grpc-Status", "0")
			return
		}
		b, _ := io.ReadAll(r.Body)
		fmt.Fprintf(w, "%s %s %s host=%s xff=%q enc=%q body=%s", name, r.Proto, r.RequestURI, r.Host, r.Header["X-Forwarded-For"], r.Header["Accept-Encoding"], b)
	}))
	var p http.Protocols
	p.SetHTTP1(true)
	p.SetUnencryptedHTTP2(true)
	s.Config.Protocols = &p
	s.Start()
	t.Cleanup(s.Close)
	return &computer{addr: s.Listener.Addr().String(), done: make(chan struct{})}
}

// start serves the port of the origin through a Router and returns the relay's address.
func start(t *testing.T, origin *computer) (*Router, string, int) {
	t.Helper()
	host, port := "", 8080
	if origin != nil {
		h, p, err := net.SplitHostPort(origin.addr)
		if err != nil {
			t.Fatal(err)
		}
		host = h
		port, _ = strconv.Atoi(p)
	}
	r := NewRouter(host)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() { _ = r.Serve(l, port) }()
	return r, l.Addr().String(), port
}

func get(t *testing.T, addr string, h2 bool, header ...string) (int, string) {
	t.Helper()
	var p http.Protocols
	p.SetHTTP1(!h2)
	p.SetUnencryptedHTTP2(h2)
	tr := &http.Transport{Protocols: &p, DisableCompression: true}
	defer tr.CloseIdleConnections()
	req, _ := http.NewRequest("POST", "http://"+addr+"/a%2Fb?x=1;y", strings.NewReader("hi"))
	req.Host = "order"
	for i := 0; i < len(header); i += 2 {
		req.Header.Add(header[i], header[i+1])
	}
	res, err := (&http.Client{Transport: tr, Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

func join(t *testing.T, r *Router, c Claim, tun Tunnel) {
	t.Helper()
	c.ID = c.User
	if err := r.Join(c, tun); err != nil {
		t.Fatal(err)
	}
}

func TestByHeader(t *testing.T) {
	r, addr, port := start(t, web(t, "pod"))
	join(t, r, Claim{User: "ann", Ports: tcp(port), Header: "X-Theseus-Route", Value: "ann"}, web(t, "ann"))
	join(t, r, Claim{User: "bob", Ports: tcp(port), Header: "X-Theseus-Route", Value: "bob"}, web(t, "bob"))
	for _, tt := range []struct {
		header []string
		want   string
	}{
		{nil, "pod"},
		{[]string{"X-Theseus-Route", "ann"}, "ann"},
		{[]string{"x-theseus-route", "bob"}, "bob"},
		{[]string{"X-Theseus-Route", "eve"}, "pod"},
		{[]string{"Baggage", "a=b, theseus-route=bob;p=1"}, "bob"},
	} {
		for _, h2 := range []bool{false, true} {
			proto := "HTTP/1.1"
			if h2 {
				proto = "HTTP/2.0"
			}
			want := tt.want + " " + proto + ` /a%2Fb?x=1;y host=order xff=["1.2.3.4"] enc=[] body=hi`
			if code, got := get(t, addr, h2, append(tt.header, "X-Forwarded-For", "1.2.3.4")...); code != 200 || got != want {
				t.Errorf("header %v: got %d %q, want %q", tt.header, code, got, want)
			}
		}
	}
	if s := r.Status(); len(s.Users) != 2 || s.Users[0].Hits != 2 || s.Users[1].Hits != 4 || s.Others != 4 {
		t.Errorf("status %+v", s)
	}
}

// Who asks for a header gets those requests although someone else gets the
// others, whoever came first.
func TestByHeaderAndAll(t *testing.T) {
	r, addr, port := start(t, web(t, "pod"))
	join(t, r, Claim{User: "ann", Ports: tcp(port)}, web(t, "ann"))
	join(t, r, Claim{User: "bob", Ports: tcp(port), Header: "X-Theseus-Route", Value: "bob"}, web(t, "bob"))
	for value, want := range map[string]string{"bob": "bob", "eve": "ann"} {
		if _, got := get(t, addr, false, "X-Theseus-Route", value); !strings.HasPrefix(got, want) {
			t.Errorf("%s: %s", value, got)
		}
	}
}

func TestTrailers(t *testing.T) {
	_, addr, _ := start(t, web(t, "pod"))
	var p http.Protocols
	p.SetUnencryptedHTTP2(true)
	res, err := (&http.Client{Transport: &http.Transport{Protocols: &p}}).Get("http://" + addr + "/trailer")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if b, _ := io.ReadAll(res.Body); string(b) != "pod" || res.Trailer.Get("Grpc-Status") != "0" {
		t.Errorf("got %q, trailers %v", b, res.Trailer)
	}
}

// The requests of a user whose computer has gone are answered by the pods,
// also on a connection that they already use.
func TestGone(t *testing.T) {
	r, addr, port := start(t, web(t, "pod"))
	ann := web(t, "ann")
	join(t, r, Claim{User: "ann", Ports: tcp(port)}, ann)
	c := &http.Client{}
	ask := func() string {
		res, err := c.Get("http://" + addr)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		name, _, _ := strings.Cut(string(b), " ")
		return name
	}
	if got := ask(); got != "ann" {
		t.Errorf("connected: %s answered", got)
	}
	close(ann.done)
	if got := ask(); got != "pod" {
		t.Errorf("gone: %s answered", got)
	}
	// not known to be gone yet
	join(t, r, Claim{User: "bob", Ports: tcp(port)}, &computer{err: ErrGone, done: make(chan struct{})})
	if code, got := get(t, addr, false); code != 200 || !strings.HasPrefix(got, "pod") || !strings.HasSuffix(got, "body=hi") {
		t.Errorf("unreachable: got %d %q", code, got)
	}
}

// A client's connection from before anybody was connected leads to them as well.
func TestKeptConnection(t *testing.T) {
	r, addr, port := start(t, web(t, "pod"))
	dials := 0
	c := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, n, a string) (net.Conn, error) {
		dials++
		return (&net.Dialer{}).DialContext(ctx, n, a)
	}}}
	for _, want := range []string{"pod", "ann"} {
		res, err := c.Get("http://" + addr)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if !strings.HasPrefix(string(b), want) || dials != 1 {
			t.Errorf("got %s after %d dials, want %s", b, dials, want)
		}
		join(t, r, Claim{User: "ann", Ports: tcp(port)}, web(t, "ann"))
	}
}

// A computer that goes away while it has a request: the pods answer if that is safe.
func TestLost(t *testing.T) {
	r, addr, port := start(t, web(t, "pod"))
	ann := &computer{done: make(chan struct{})}
	lost := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		ann.once.Do(func() { close(ann.done) })
		panic(http.ErrAbortHandler)
	}))
	defer lost.Close()
	ann.addr = lost.Listener.Addr().String()
	join(t, r, Claim{User: "ann", Ports: tcp(port)}, ann)
	res, err := http.Get("http://" + addr)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if !strings.HasPrefix(string(b), "pod ") {
		t.Errorf("GET: %d %q", res.StatusCode, b)
	}

	bob := &computer{addr: ann.addr, done: make(chan struct{})}
	join(t, r, Claim{User: "bob", Ports: tcp(port)}, bob)
	if code, got := get(t, addr, false); code != http.StatusBadGateway { // a POST, which must not be done twice
		t.Errorf("POST: %d %q", code, got)
	}
}

func TestRefused(t *testing.T) {
	r, addr, port := start(t, web(t, "pod"))
	refuses := &computer{err: ErrRefused, done: make(chan struct{})}
	join(t, r, Claim{User: "ann", Ports: tcp(port), Header: "X-Theseus-Route", Value: "ann"}, refuses)
	if code, got := get(t, addr, false, "X-Theseus-Route", "ann"); code != http.StatusBadGateway || !strings.Contains(got, "ann") {
		t.Errorf("with the header: got %d %q", code, got)
	}
	// others must not notice that the program does not run
	join(t, r, Claim{User: "bob", Ports: tcp(port)}, refuses)
	if code, got := get(t, addr, false); code != 200 || !strings.HasPrefix(got, "pod") || !strings.HasSuffix(got, "body=hi") {
		t.Errorf("all: got %d %q", code, got)
	}
	if st := r.Status(); st.Users[0].Hits != 1 || st.Users[1].Hits != 0 || st.Others != 1 {
		t.Errorf("counts %+v", st)
	}
}

func TestNoPods(t *testing.T) {
	r, addr, port := start(t, nil)
	mine := web(t, "mine")
	join(t, r, Claim{User: "ann", Ports: tcp(port)}, mine)
	if code, got := get(t, addr, false); code != 200 || !strings.HasPrefix(got, "mine") {
		t.Errorf("got %d %q", code, got)
	}
}

func TestConflicts(t *testing.T) {
	r := NewRouter("")
	tun := &computer{done: make(chan struct{})}
	join(t, r, Claim{User: "ann", Ports: tcp(80), Header: "X-Theseus-Route", Value: "1"}, tun)
	for name, tt := range map[string]struct {
		c  Claim
		ok bool
	}{
		"same value":    {Claim{Ports: tcp(80), Header: "X-Other", Value: "1"}, false},
		"udp by header": {Claim{Ports: []Port{{80, true}}, Header: "X-Theseus-Route", Value: "3"}, false},
		"no ports":      {Claim{}, false},
		"no header":     {Claim{Ports: tcp(80), Value: "2"}, false},
		"other value":   {Claim{Ports: tcp(80), Header: "X-Theseus-Route", Value: "2"}, true},
		"all":           {Claim{Ports: tcp(80, 81)}, true},
	} {
		tt.c.ID = name
		if err := r.Join(tt.c, tun); (err == nil) != tt.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
	// the same user, whose earlier connection has not ended for the relay
	join(t, r, Claim{User: "ann", Ports: tcp(80), Header: "X-Theseus-Route", Value: "1"}, tun)
	if err := r.Join(Claim{ID: "x", Ports: tcp(81)}, tun); err == nil {
		t.Error("two users take everything")
	}
	if n := len(r.Status().Users); n != 3 {
		t.Errorf("%d users", n)
	}
	if r.Leave("ann", true) {
		t.Error("ends although others are connected")
	}
}

func TestLeaving(t *testing.T) {
	r := NewRouter("")
	if r.Leave("nobody", false) {
		t.Error("somebody who was never connected ended a new relay")
	}
	ann, bob := &computer{done: make(chan struct{})}, &computer{done: make(chan struct{})}
	join(t, r, Claim{User: "ann", Ports: tcp(80), Header: "X", Value: "ann"}, ann)
	join(t, r, Claim{User: "bob", Ports: tcp(80), Header: "X", Value: "bob"}, bob)
	close(ann.done) // it sleeps
	for len(r.Status().Users) > 1 {
		time.Sleep(time.Millisecond)
	}
	if r.Leave("bob", true) {
		t.Error("ended although ann may come back")
	}
	join(t, r, Claim{User: "ann", Ports: tcp(80), Header: "X", Value: "ann"}, &computer{done: make(chan struct{})})
	if !r.Leave("ann", false) {
		t.Error("does not end although nobody is left")
	}
}

// Connections that clients keep are closed when the relay ends.
func TestDrain(t *testing.T) {
	for _, h2 := range []bool{false, true} {
		r, addr, port := start(t, web(t, "pod"))
		join(t, r, Claim{User: "ann", Ports: tcp(port), Header: "X-Theseus-Route", Value: "ann"}, web(t, "ann"))
		var p http.Protocols
		p.SetHTTP1(!h2)
		p.SetUnencryptedHTTP2(h2)
		dials := 0
		c := &http.Client{Transport: &http.Transport{Protocols: &p, DialContext: func(ctx context.Context, n, a string) (net.Conn, error) {
			dials++
			return (&net.Dialer{}).DialContext(ctx, n, a)
		}}}
		ask := func() {
			t.Helper()
			res, err := c.Get("http://" + addr)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = io.Copy(io.Discard, res.Body)
			res.Body.Close()
		}
		ask()
		ask()
		if dials != 1 {
			t.Errorf("h2=%v: %d connections before", h2, dials)
		}
		r.Drain()
		for range 10 { // HTTP/2 notices with the next request
			ask()
			time.Sleep(10 * time.Millisecond)
		}
		if dials < 2 {
			t.Errorf("h2=%v: still the same connection", h2)
		}
	}
}

// Protocols where the client or the server speaks first pass as they are.
func TestRaw(t *testing.T) {
	serve := func(name string, serverFirst bool) *computer {
		l, err := net.Listen("tcp", "127.0.0.1:0")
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
					if serverFirst {
						fmt.Fprintf(c, "%s\n", name)
						return
					}
					b, _ := io.ReadAll(c) // until the client has closed its side
					fmt.Fprintf(c, "%s got %s\n", name, b)
				}()
			}
		}()
		return &computer{addr: l.Addr().String(), done: make(chan struct{})}
	}
	for _, serverFirst := range []bool{false, true} {
		for _, claim := range []Claim{{}, {User: "ann"}, {User: "ann", Header: "X-Theseus-Route", Value: "ann"}} {
			t.Run(fmt.Sprintf("serverFirst=%v,claim=%+v", serverFirst, claim), func(t *testing.T) {
				t.Parallel()
				r, addr, port := start(t, serve("pod", serverFirst))
				want := "pod"
				if claim.User != "" {
					claim.Ports = tcp(port)
					join(t, r, claim, serve("ann", serverFirst))
					if claim.all() {
						want = "ann"
					}
				}
				c, err := net.Dial("tcp", addr)
				if err != nil {
					t.Fatal(err)
				}
				defer c.Close()
				if !serverFirst {
					_, _ = io.WriteString(c, "PING")
					_ = c.(*net.TCPConn).CloseWrite()
					want += " got PING"
				}
				_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
				if got, err := bufio.NewReader(c).ReadString('\n'); got != want+"\n" {
					t.Errorf("got %q (%v), want %q", got, err, want)
				}
			})
		}
	}
}

func TestIsHTTP(t *testing.T) {
	for s, want := range map[string]bool{
		"GET / HTTP/1.1": true, "PRI * HTTP/2.0": true, "OPTIONS * HTTP/1.1": true, "PROPFIND / HTTP/1.1": true,
		"\x16\x03\x01\x02\x00\x01\x00\x01": false, "PING\r\n\r\n": false, "*1\r\n$4\r\nPING": false, " GET / HTTP": false, "GET": false,
	} {
		if got := isHTTP([]byte(s[:min(len(s), sniffSize)])); got != want {
			t.Errorf("isHTTP(%q) = %v", s, got)
		}
	}
}
