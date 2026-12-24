package plugin

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
)

// JSON-RPC 2.0, one message per line, in both directions: Theseus calls the
// plugin (details.render, page.render, action.options, action.run, command.run) and the plugin calls Theseus
// back (kube.get, kube.list, kube.patch, kube.apply, kube.delete, ui.progress)
// while it answers.

type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      *int64          `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

// RPCError is a JSON-RPC error.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *RPCError) Error() string { return e.Message }

// Error codes Theseus answers plugin calls with.
const (
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
	codeDenied         = -32001 // the permission is missing or the connection is read-only
	codeFailed         = -32000
)

// Handler answers the plugin's calls to Theseus.
type Handler func(ctx context.Context, method string, params json.RawMessage) (any, error)

// conn is one JSON-RPC connection over a plugin's stdio.
type conn struct {
	enc     *json.Encoder
	wmu     sync.Mutex
	mu      sync.Mutex
	next    int64
	pending map[int64]chan message
	handler Handler
	closed  chan struct{}
	err     error
}

func newConn(r io.Reader, w io.Writer, h Handler) *conn {
	c := &conn{enc: json.NewEncoder(w), pending: map[int64]chan message{}, handler: h, closed: make(chan struct{})}
	go c.read(r)
	return c
}

func (c *conn) send(m message) error {
	m.JSONRPC = "2.0"
	c.wmu.Lock()
	defer c.wmu.Unlock()
	return c.enc.Encode(m)
}

func (c *conn) read(r io.Reader) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	for sc.Scan() {
		var m message
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			continue // a stray line; the plugin should log to stderr
		}
		switch {
		case m.Method != "" && m.ID != nil: // a call to Theseus
			go c.serve(m)
		case m.ID != nil: // an answer
			c.mu.Lock()
			ch := c.pending[*m.ID]
			delete(c.pending, *m.ID)
			c.mu.Unlock()
			if ch != nil {
				ch <- m
			}
		}
	}
	c.mu.Lock()
	c.err = sc.Err()
	if c.err == nil {
		c.err = errors.New("the plugin exited")
	}
	for id, ch := range c.pending {
		close(ch)
		delete(c.pending, id)
	}
	c.mu.Unlock()
	close(c.closed)
}

func (c *conn) serve(m message) {
	res, err := c.handler(context.Background(), m.Method, m.Params)
	reply := message{ID: m.ID}
	if err != nil {
		var re *RPCError
		if !errors.As(err, &re) {
			re = &RPCError{Code: codeFailed, Message: err.Error()}
		}
		reply.Error = re
	} else {
		b, merr := json.Marshal(res)
		if merr != nil {
			reply.Error = &RPCError{Code: codeFailed, Message: merr.Error()}
		} else {
			reply.Result = b
		}
	}
	_ = c.send(reply)
}

// call calls the plugin and decodes its result into out.
func (c *conn) call(ctx context.Context, method string, params, out any) error {
	b, err := json.Marshal(params)
	if err != nil {
		return err
	}
	c.mu.Lock()
	if c.err != nil {
		err := c.err
		c.mu.Unlock()
		return err
	}
	c.next++
	id := c.next
	ch := make(chan message, 1)
	c.pending[id] = ch
	c.mu.Unlock()
	if err := c.send(message{ID: &id, Method: method, Params: b}); err != nil {
		return fmt.Errorf("write to the plugin: %w", err)
	}
	select {
	case m, ok := <-ch:
		if !ok {
			return c.err
		}
		if m.Error != nil {
			return m.Error
		}
		if out != nil && len(m.Result) > 0 {
			if err := json.Unmarshal(m.Result, out); err != nil {
				return fmt.Errorf("the plugin's answer to %s: %w", method, err)
			}
		}
		return nil
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return ctx.Err()
	}
}
