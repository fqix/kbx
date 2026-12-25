package relay

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"sync/atomic"
	"time"

	"github.com/xtaci/smux"
)

// Gateway is the other thing that theseus-relay does, in a pod of its own for
// each user: it opens connections in the cluster for a computer. Kubernetes'
// port forwarding only carries TCP, and only to pods.
//
// The tunnel is as in Version, but Theseus opens the streams: a byte for the
// protocol, two with the length of the address, and the address. The answer
// is one byte, and after a refusal the reason.
type Gateway struct {
	tokenHash string

	sessions atomic.Int32
	last     atomic.Int64 // when somebody was connected, in Unix nanoseconds
}

// NewGateway creates a Gateway for who knows the token with a HashToken.
// Others may be allowed to forward ports of the pod.
func NewGateway(tokenHash string) *Gateway {
	g := &Gateway{tokenHash: tokenHash}
	g.last.Store(time.Now().UnixNano())
	return g
}

// HashToken is what a Gateway knows of a token.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// ServeTunnels accepts the connections of Theseus until l is closed.
func (g *Gateway) ServeTunnels(l net.Listener) error {
	for {
		c, err := l.Accept()
		if err != nil {
			return err
		}
		go func() {
			defer c.Close()
			g.serve(c)
		}()
	}
}

// Idle is how long nobody has been connected.
func (g *Gateway) Idle() time.Duration {
	if g.sessions.Load() > 0 {
		return 0
	}
	return time.Since(time.Unix(0, g.last.Load()))
}

func (g *Gateway) serve(c io.ReadWriteCloser) {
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
	case subtle.ConstantTimeCompare([]byte(HashToken(h.Token)), []byte(g.tokenHash)) != 1:
		w.Error = "this relay belongs to somebody else"
	}
	if w.Error == "" { // before the answer, after which Theseus takes itself as connected
		g.sessions.Add(1)
		defer func() {
			g.last.Store(time.Now().UnixNano())
			g.sessions.Add(-1)
		}()
	}
	if err := json.NewEncoder(st).Encode(w); err != nil {
		return
	}
	if w.Error != "" {
		_, _ = st.Read(make([]byte, 1)) // until Theseus has read the answer and closes the connection
		return
	}
	_ = st.Close()
	_ = m.SetDeadline(time.Time{})
	for {
		st, err := m.AcceptStream()
		if err != nil {
			return
		}
		go serveDial(st)
	}
}

func serveDial(st *smux.Stream) {
	defer st.Close()
	_ = st.SetDeadline(time.Now().Add(openTimeout))
	head := make([]byte, 3)
	if _, err := io.ReadFull(st, head); err != nil {
		return
	}
	addr := make([]byte, binary.BigEndian.Uint16(head[1:]))
	if _, err := io.ReadFull(st, addr); err != nil {
		return
	}
	port := Port{UDP: head[0] == protoUDP}
	c, err := net.DialTimeout(port.network(), string(addr), dialTimeout)
	_ = st.SetDeadline(time.Now().Add(openTimeout))
	if err != nil {
		_, _ = st.Write(append([]byte{refused}, err.Error()...))
		return
	}
	defer c.Close()
	if _, err := st.Write([]byte{opened}); err != nil {
		return
	}
	_ = st.SetDeadline(time.Time{})
	carryStream(st, c, port.UDP)
}

// GatewaySession is Theseus's side of the tunnel to a Gateway.
type GatewaySession struct{ m *smux.Session }

// ConnectGateway connects to a Gateway over a connection to its tunnel port,
// which it closes when it fails.
func ConnectGateway(ctx context.Context, c io.ReadWriteCloser, token string) (*GatewaySession, error) {
	m, _, err := greet(ctx, c, hello{Token: token})
	if err != nil {
		return nil, err
	}
	go func() { // tells when the connection breaks, see serveTunnel
		_, _ = m.AcceptStream()
		_ = m.Close()
	}()
	return &GatewaySession{m}, nil
}

// Done is closed when the tunnel has ended.
func (s *GatewaySession) Done() <-chan struct{} { return s.m.CloseChan() }

// Close ends the tunnel.
func (s *GatewaySession) Close() { _ = s.m.Close() }

// Dial connects to an address in the cluster, by "tcp" or "udp". The stream
// of a UDP connection carries packets.Conn.
func (s *GatewaySession) Dial(ctx context.Context, network, addr string) (io.ReadWriteCloser, error) {
	if len(addr) > math.MaxUint16 {
		return nil, errors.New("the address is too long")
	}
	st, err := s.m.OpenStream()
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrGone, err)
	}
	_ = st.SetDeadline(time.Now().Add(dialTimeout + openTimeout))
	defer context.AfterFunc(ctx, func() { _ = st.SetDeadline(time.Unix(1, 0)) })()
	proto := byte(protoTCP)
	if network == "udp" {
		proto = protoUDP
	}
	answer := make([]byte, 1)
	if _, err = st.Write(append(binary.BigEndian.AppendUint16([]byte{proto}, uint16(len(addr))), addr...)); err == nil {
		_, err = io.ReadFull(st, answer)
	}
	switch {
	case ctx.Err() != nil:
		err = ctx.Err()
	case err != nil:
		err = fmt.Errorf("the relay does not answer: %w", err)
	case answer[0] != opened:
		reason, _ := io.ReadAll(io.LimitReader(st, 4<<10))
		err = fmt.Errorf("from the cluster: %s", reason)
	default:
		_ = st.SetDeadline(time.Time{})
		return st, nil
	}
	_ = st.Close()
	return nil, err
}

// Pipe copies between two connections until both directions have ended, or
// one has failed. It closes neither if they ended well.
func Pipe(a, b io.ReadWriteCloser) { pipe(a, b) }
