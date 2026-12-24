package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"sync"
)

// JSON-RPC 2.0 with Theseus, one message per line (docs/plugins.md).

type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      *int64          `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpc struct {
	mu      sync.Mutex
	out     *json.Encoder
	next    int64
	pending map[int64]chan message
}

func (r *rpc) send(m message) {
	m.JSONRPC = "2.0"
	r.mu.Lock()
	defer r.mu.Unlock()
	_ = r.out.Encode(m) // fails only when Theseus is gone, which ends serve too
}

func (r *rpc) call(method string, params, out any) error {
	b, err := json.Marshal(params)
	if err != nil {
		return err
	}
	ch := make(chan message, 1)
	r.mu.Lock()
	r.next++
	id := r.next
	r.pending[id] = ch
	r.mu.Unlock()
	r.send(message{ID: &id, Method: method, Params: b})
	m := <-ch
	if m.Error != nil {
		return errors.New(m.Error.Message)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(m.Result, out)
}

// serve answers Theseus until it closes in.
func serve(in io.Reader, out io.Writer, handle func(theseus, string, json.RawMessage) (any, error)) {
	r := &rpc{out: json.NewEncoder(out), pending: map[int64]chan message{}}
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	for sc.Scan() {
		var m message
		if json.Unmarshal(sc.Bytes(), &m) != nil || m.ID == nil {
			continue
		}
		if m.Method == "" { // an answer to a call of ours
			r.mu.Lock()
			ch := r.pending[*m.ID]
			delete(r.pending, *m.ID)
			r.mu.Unlock()
			if ch != nil {
				ch <- m
			}
			continue
		}
		go func() { // so that answers to our calls are read meanwhile
			reply := message{ID: m.ID}
			res, err := handle(r, m.Method, m.Params)
			if err == nil {
				reply.Result, err = json.Marshal(res)
			}
			if err != nil {
				reply.Error = &rpcError{Code: -32000, Message: err.Error()}
			}
			r.send(reply)
		}()
	}
}
