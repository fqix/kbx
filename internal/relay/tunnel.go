package relay

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"time"

	"github.com/xtaci/smux"

	"github.com/fqix/theseus/internal/packets"
)

// Version is that of the protocol between Theseus and theseus-relay. Raise it
// when one of them would not understand the other any more.
//
// The two share one connection, which carries streams in both directions.
// Theseus opens the first one and says hello with a line of JSON; the relay
// answers with another. From then on the relay opens a stream for each
// connection: a byte for the protocol and two with the port, which Theseus
// answers with one that tells whether it could connect. The relay answers a
// stream that Theseus opens later with its status.
const Version = 1

const (
	// aliveEvery and aliveTimeout find out that the other side is gone when
	// the connection does not end, as when a computer sleeps.
	aliveEvery   = 3 * time.Second
	aliveTimeout = 10 * time.Second
	helloTimeout = 10 * time.Second
	// openTimeout is less than aliveTimeout: requests should not wait until
	// it is certain that a computer is gone.
	openTimeout = 5 * time.Second

	protoTCP = 't'
	protoUDP = 'u'

	opened  = '+'
	refused = '-'
)

// ErrVersion says that the relay is from another version of Theseus.
var ErrVersion = errors.New("the relay in the cluster is from another version of Theseus")

type hello struct {
	Version int    `json:"version"`
	Claim   *Claim `json:"claim,omitempty"`
	Leave   string `json:"leave,omitempty"`   // the ID of a claim that ends
	Creator bool   `json:"creator,omitempty"` // with Leave: this user created the relay
	Token   string `json:"token,omitempty"`   // for a Gateway
	// with none of them, only the status is asked for
}

type welcome struct {
	Version int     `json:"version"`
	Error   string  `json:"error,omitempty"`
	Status  *Status `json:"status,omitempty"`
	Ending  bool    `json:"ending,omitempty"` // nobody else is connected, so the relay ends
}

func muxConfig() *smux.Config {
	c := smux.DefaultConfig()
	c.Version = 2 // with a window for each stream, so that one that is stuck does not stop the others
	c.KeepAliveInterval, c.KeepAliveTimeout = aliveEvery, aliveTimeout
	c.MaxStreamBuffer = 512 << 10
	c.MaxReceiveBuffer = 64 << 20
	return c
}

// ServeTunnels accepts the connections of Theseus until l is closed.
func (r *Router) ServeTunnels(l net.Listener) error {
	for {
		c, err := l.Accept()
		if err != nil {
			return err
		}
		go func() {
			defer c.Close()
			r.serveTunnel(c)
		}()
	}
}

func (r *Router) serveTunnel(c io.ReadWriteCloser) {
	m, err := smux.Server(c, muxConfig())
	if err != nil {
		return
	}
	defer m.Close()
	_ = m.SetDeadline(time.Now().Add(helloTimeout))
	st, err := m.AcceptStream()
	if err != nil {
		return
	}
	_ = st.SetDeadline(time.Now().Add(helloTimeout))
	var h hello
	if err := json.NewDecoder(io.LimitReader(st, 64<<10)).Decode(&h); err != nil {
		return
	}
	w := welcome{Version: Version}
	switch {
	case h.Version != Version:
		w.Error = ErrVersion.Error()
	case h.Leave != "":
		w.Ending = r.Leave(h.Leave, h.Creator)
	case h.Claim == nil:
		s := r.Status()
		w.Status = &s
	default:
		if err := r.Join(*h.Claim, muxTunnel{m}); err != nil {
			w.Error = err.Error()
		}
	}
	joined := h.Claim != nil && w.Error == ""
	if err := json.NewEncoder(st).Encode(w); err != nil {
		return
	}
	_ = m.SetDeadline(time.Time{})
	if !joined {
		_, _ = st.Read(make([]byte, 1)) // until Theseus has read the answer and closes the connection
		return
	}
	_ = st.Close()
	// smux does not close by itself when the connection breaks, but this tells
	for {
		st, err := m.AcceptStream()
		if err != nil {
			return
		}
		go func() { // Session.Status
			defer st.Close()
			_ = st.SetDeadline(time.Now().Add(helloTimeout))
			_ = json.NewEncoder(st).Encode(r.Status())
		}()
	}
}

// muxTunnel is a Tunnel over the connection of a Theseus.
type muxTunnel struct{ m *smux.Session }

func (t muxTunnel) Done() <-chan struct{} { return t.m.CloseChan() }

func (t muxTunnel) Close() { _ = t.m.Close() }

func (t muxTunnel) Open(ctx context.Context, port Port) (net.Conn, error) {
	st, err := t.m.OpenStream()
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrGone, err)
	}
	deadline := time.Now().Add(openTimeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = st.SetDeadline(deadline)
	defer context.AfterFunc(ctx, func() { _ = st.SetDeadline(time.Unix(1, 0)) })()
	proto, answer := byte(protoTCP), make([]byte, 1)
	if port.UDP {
		proto = protoUDP
	}
	if _, err = st.Write(binary.BigEndian.AppendUint16([]byte{proto}, uint16(port.Number))); err == nil {
		_, err = io.ReadFull(st, answer)
	}
	switch {
	case errors.Is(ctx.Err(), context.Canceled):
		err = ctx.Err()
	case err != nil: // nothing of the request has been sent
		err = fmt.Errorf("%w: %v", ErrGone, err)
	case answer[0] != opened:
		err = ErrRefused
	default:
		_ = st.SetDeadline(time.Time{})
		return st, nil
	}
	_ = st.Close()
	return nil, err
}

// Session is Theseus's side of a tunnel.
type Session struct {
	m *smux.Session
}

// Connect joins a relay over a connection to its tunnel port, which it closes
// when it fails.
func Connect(ctx context.Context, c io.ReadWriteCloser, claim Claim) (*Session, error) {
	m, _, err := greet(ctx, c, hello{Claim: &claim})
	if err != nil {
		return nil, err
	}
	return &Session{m: m}, nil
}

// AskStatus asks a relay for its status, and closes the connection.
func AskStatus(ctx context.Context, c io.ReadWriteCloser) (Status, error) {
	m, w, err := greet(ctx, c, hello{})
	if err != nil {
		return Status{}, err
	}
	_ = m.Close()
	if w.Status == nil {
		return Status{}, errors.New("the relay did not tell its status")
	}
	return *w.Status, nil
}

// Status asks the relay for its status.
func (s *Session) Status() (Status, error) {
	var out Status
	st, err := s.m.OpenStream()
	if err != nil {
		return out, err
	}
	defer st.Close()
	_ = st.SetDeadline(time.Now().Add(openTimeout))
	return out, json.NewDecoder(io.LimitReader(st, 1<<20)).Decode(&out)
}

// Leave ends the claim with an ID, also one that never was if this user
// created the relay, and closes the connection. It reports whether nobody
// else takes part. The relay then puts the Service back and removes itself,
// if it may.
func Leave(ctx context.Context, c io.ReadWriteCloser, id string, creator bool) (ending bool, err error) {
	m, w, err := greet(ctx, c, hello{Leave: id, Creator: creator})
	if err != nil {
		return false, err
	}
	_ = m.Close()
	return w.Ending, nil
}

// RefusedError is why a relay does not let a user take part.
type RefusedError struct{ Reason string }

func (e *RefusedError) Error() string { return e.Reason }

func greet(ctx context.Context, c io.ReadWriteCloser, h hello) (*smux.Session, welcome, error) {
	var w welcome
	m, err := smux.Client(c, muxConfig())
	if err != nil {
		_ = c.Close()
		return nil, w, err
	}
	defer context.AfterFunc(ctx, func() { _ = m.Close() })()
	h.Version = Version
	ask := func() error {
		st, err := m.OpenStream()
		if err != nil {
			return err
		}
		_ = st.SetDeadline(time.Now().Add(helloTimeout))
		if err := json.NewEncoder(st).Encode(h); err != nil {
			return err
		}
		if err := json.NewDecoder(io.LimitReader(st, 1<<20)).Decode(&w); err != nil {
			return fmt.Errorf("the relay does not answer: %w", err)
		}
		if w.Version != Version {
			return ErrVersion
		}
		if w.Error != "" {
			return &RefusedError{w.Error}
		}
		return st.Close()
	}
	if err := ask(); err != nil {
		_ = m.Close()
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return nil, w, err
	}
	return m, w, nil
}

// Serve connects what the relay sends to what dial returns, until the tunnel ends.
func (s *Session) Serve(dial func(port Port) (net.Conn, error)) error {
	defer s.m.Close()
	for {
		st, err := s.m.AcceptStream()
		if err != nil {
			return err
		}
		go serveStream(st, dial)
	}
}

func serveStream(st *smux.Stream, dial func(port Port) (net.Conn, error)) {
	defer st.Close()
	_ = st.SetDeadline(time.Now().Add(openTimeout))
	head := make([]byte, 3)
	if _, err := io.ReadFull(st, head); err != nil {
		return
	}
	port := Port{Number: int(binary.BigEndian.Uint16(head[1:])), UDP: head[0] == protoUDP}
	c, err := dial(port)
	if err != nil {
		_, _ = st.Write([]byte{refused})
		return
	}
	defer c.Close()
	if _, err := st.Write([]byte{opened}); err != nil {
		return
	}
	_ = st.SetDeadline(time.Time{})
	carryStream(st, c, port.UDP)
}

// carryStream copies between a stream and the connection that was opened for it.
func carryStream(st *smux.Stream, c net.Conn, udp bool) {
	if udp { // the side that knows the client ends it when no packets come
		packets.Pipe(c, packets.Conn{Conn: st})
		return
	}
	pipe(c, st)
}

// Close ends the tunnel, and with it the connections in it.
func (s *Session) Close() { _ = s.m.Close() }
