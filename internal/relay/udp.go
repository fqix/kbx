package relay

import (
	"context"
	"errors"
	"net"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fqix/theseus/internal/packets"
)

const (
	// udpIdle is how long packets between a client and a pod or computer
	// belong together, as long as none of them comes.
	udpIdle = time.Minute
	// udpQueue is how many packets wait for a computer before more are lost.
	udpQueue = 64
	// udpRetry is how long the pods get packets for a computer that could not
	// be reached, before it is tried again.
	udpRetry = 5 * time.Second
)

// flow is the packets of one client.
type flow struct {
	to     *session // nil for the pods
	start  time.Time
	missed atomic.Bool // the pods get the packets, as the computer could not be reached
	in     chan []byte
	cancel context.CancelFunc
	last   atomic.Int64 // when a packet came, in Unix nanoseconds
}

// ServeUDP passes on the packets to one of the pods' ports until pc is closed.
func (r *Router) ServeUDP(pc net.PacketConn, number int) error {
	port := Port{Number: number, UDP: true}
	var mu sync.Mutex
	flows := map[string]*flow{}
	defer func() {
		mu.Lock()
		defer mu.Unlock()
		for _, f := range flows {
			f.cancel()
		}
	}()
	buf := make([]byte, packets.MaxSize)
	for {
		n, client, err := pc.ReadFrom(buf)
		if err != nil {
			if t, ok := errors.AsType[net.Error](err); ok && t.Timeout() {
				continue
			}
			return err
		}
		packet, key := slices.Clone(buf[:n]), client.String()
		to := r.find(port, nil)
		mu.Lock()
		f := flows[key]
		if f == nil || f.to != to || f.missed.Load() && time.Since(f.start) > udpRetry { // or somebody came or went
			if f != nil {
				f.cancel()
			}
			ctx, cancel := context.WithCancel(context.Background())
			f = &flow{to: to, start: time.Now(), in: make(chan []byte, udpQueue), cancel: cancel}
			flows[key] = f
			go func() {
				defer cancel()
				r.carry(ctx, f, port, func(b []byte) { _, _ = pc.WriteTo(b, client) })
				mu.Lock()
				if flows[key] == f {
					delete(flows, key)
				}
				mu.Unlock()
			}()
		}
		mu.Unlock()
		if f.missed.Load() {
			to = nil
		}
		r.count(to)
		f.last.Store(time.Now().UnixNano())
		select {
		case f.in <- packet:
		default: // lost, as UDP does
		}
	}
}

// carry passes the packets of a flow on until it is idle or fails.
func (r *Router) carry(ctx context.Context, f *flow, port Port, answer func([]byte)) {
	var to net.Conn
	err := ErrGone
	if f.to != nil {
		if to, err = f.to.tunnel.Open(ctx, port); err == nil {
			to = packets.Conn{Conn: to}
		}
	}
	if f.to == nil || f.to.toPods(err) {
		if r.origin == "" {
			return
		}
		f.missed.Store(true)
		to, err = (&net.Dialer{}).DialContext(ctx, "udp", net.JoinHostPort(r.origin, strconv.Itoa(port.Number)))
	}
	if err != nil {
		return
	}
	defer context.AfterFunc(ctx, func() { _ = to.Close() })()
	defer to.Close()
	go func() {
		defer f.cancel()
		buf := make([]byte, packets.MaxSize)
		for {
			n, err := to.Read(buf)
			if err != nil {
				return
			}
			f.last.Store(time.Now().UnixNano())
			answer(buf[:n])
		}
	}()
	idle := time.NewTicker(udpIdle / 4)
	defer idle.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case b := <-f.in:
			if _, err := to.Write(b); err != nil {
				return
			}
		case <-idle.C:
			if time.Since(time.Unix(0, f.last.Load())) > udpIdle {
				return
			}
		}
	}
}
