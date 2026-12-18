package remote

import (
	"context"
	"errors"
	"net/http"
	"sync"

	"github.com/fqix/kbx/internal/agent"
)

// Client is an http.RoundTripper to one remote host: it opens a session on demand and reopens it on the next request after it drops.
type Client struct {
	launcher Launcher
	dist     *Dist
	cfg      agent.SessionConfig
	progress Progress

	mu     sync.Mutex
	sess   *Session
	closed bool
}

var errClosed = errors.New("the remote session was closed")

// NewClient creates a Client; cfg holds every connection on this remote host. progress may be nil.
func NewClient(l Launcher, d *Dist, cfg agent.SessionConfig, progress Progress) *Client {
	if progress == nil {
		progress = func(string) {}
	}
	return &Client{launcher: l, dist: d, cfg: cfg, progress: progress}
}

// RoundTrip implements http.RoundTripper.
func (c *Client) RoundTrip(req *http.Request) (*http.Response, error) {
	s, err := c.session(req)
	if err != nil {
		return nil, err
	}
	resp, err := s.RoundTrip(req)
	if err != nil && !s.Alive() {
		c.drop(s)
	}
	return resp, err
}

func (c *Client) session(req *http.Request) (*Session, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, errClosed
	}
	if c.sess != nil && c.sess.Alive() {
		return c.sess, nil
	}
	if c.sess != nil {
		go c.sess.Close()
		c.sess = nil
	}
	s, err := Start(req.Context(), c.launcher, c.dist, c.cfg, c.progress)
	if err != nil {
		return nil, err
	}
	c.sess = s
	return s, nil
}

func (c *Client) drop(s *Session) {
	c.mu.Lock()
	if c.sess == s {
		c.sess = nil
	}
	c.mu.Unlock()
	go s.Close()
}

// Disconnect closes the current session; later requests fail instead of opening a new one.
func (c *Client) Disconnect() error {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
	return c.Close()
}

// Close closes the current session.
func (c *Client) Close() error {
	c.mu.Lock()
	s := c.sess
	c.sess = nil
	c.mu.Unlock()
	if s != nil {
		return s.Close()
	}
	return nil
}

// Ensure makes sure the session is up; it returns at once if it already is.
func (c *Client) Ensure(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://kbx-agent/kbx/v1/ping", nil)
	if err != nil {
		return err
	}
	_, err = c.session(req)
	return err
}
