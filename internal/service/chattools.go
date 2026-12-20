package service

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/fqix/theseus/internal/chat"
	"github.com/fqix/theseus/internal/policy"
)

// chatTools are the tools of one chat. The API model services call them in this
// process; agent CLIs reach them as an MCP server on 127.0.0.1. Either way a
// call passes through handle, which refuses changes in plan mode and has the
// user confirm each one in execute mode.
type chatTools struct {
	version string
	plan    *mcp.ClientSession // to the read-only tools, which plan mode uses
	srv     *mcp.Server        // what the model sees; nil before connect
	session *mcp.ClientSession // to srv, in memory
	http    *http.Server       // only after serve
	emit    func(ChatEvent)
	calls   atomic.Int64

	mu      sync.Mutex
	turn    context.Context // of the running answer; nil between answers
	execute bool
	waiting map[string]chan bool // calls waiting for the user, by call ID
}

const (
	planRefusal    = "Not done: Theseus is in plan mode, so nothing was changed. Give the change as a plan; the user can switch to execute mode."
	declineRefusal = "Not done: the user declined this change. Do not try it again or another way; ask what they want instead."
	endedRefusal   = "Not done: the answer was stopped before the user confirmed this change."
)

// newChatTools takes the tools of plan mode and reports every tool call through
// emit, whichever way it comes in. connect adds the tools of execute mode.
func newChatTools(plan *mcp.Server, version string, emit func(ChatEvent)) (*chatTools, error) {
	t := &chatTools{version: version, emit: emit, waiting: map[string]chan bool{}}
	var err error
	t.plan, err = t.attach(plan)
	return t, err
}

// connect offers srv's tools to the model, in place of those of an earlier call.
func (t *chatTools) connect(srv *mcp.Server) error {
	srv.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if call, ok := req.(*mcp.CallToolRequest); ok {
				return t.handle(ctx, call, func(req *mcp.CallToolRequest) (mcp.Result, error) { return next(ctx, method, req) })
			}
			return next(ctx, method, req)
		}
	})
	cs, err := t.attach(srv)
	if err != nil {
		return err
	}
	t.disconnect()
	t.srv, t.session = srv, cs
	return nil
}

func (t *chatTools) attach(srv *mcp.Server) (*mcp.ClientSession, error) {
	ctx := context.Background()
	st, ct := mcp.NewInMemoryTransports()
	if _, err := srv.Connect(ctx, st, nil); err != nil {
		return nil, err
	}
	return mcp.NewClient(&mcp.Implementation{Name: "theseus-chat", Version: t.version}, nil).Connect(ctx, ct, nil)
}

// begin starts an answer, which ends with ctx or end.
func (t *chatTools) begin(ctx context.Context, execute bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.turn, t.execute = ctx, execute
}

func (t *chatTools) end() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.turn, t.execute = nil, false
}

// handle runs a tool call and reports it.
func (t *chatTools) handle(ctx context.Context, req *mcp.CallToolRequest, run func(*mcp.CallToolRequest) (mcp.Result, error)) (mcp.Result, error) {
	id := t.begun(req.Params.Name, string(req.Params.Arguments))
	start := time.Now()
	var res mcp.Result
	var err error
	if slices.Contains(policy.WriteTools, req.Params.Name) {
		var asked time.Duration
		res, asked, err = t.write(ctx, id, req, run)
		start = start.Add(asked) // how long the user took is not the tool's doing
	} else if t.executing() != nil {
		res, err = run(req)
	} else {
		res, err = t.plan.CallTool(ctx, &mcp.CallToolParams{Name: req.Params.Name, Arguments: req.Params.Arguments})
	}
	out := ChatEvent{Type: ChatToolResult, Call: id, Ms: time.Since(start).Milliseconds()}
	if err != nil {
		out.Text, out.Error = err.Error(), true
	} else if r, ok := res.(*mcp.CallToolResult); ok {
		out.Text, out.Error = toolText(r), r.IsError
	}
	t.emit(out)
	return res, err
}

func (t *chatTools) begun(tool, args string) string {
	id := fmt.Sprint(t.calls.Add(1))
	t.emit(ChatEvent{Type: ChatToolCall, Call: id, Tool: tool, Text: args})
	return id
}

// reported runs a tool that is not on the server and reports it like the others.
func (t *chatTools) reported(tool, args string, run func() (string, bool)) (string, bool) {
	id, start := t.begun(tool, args), time.Now()
	text, failed := run()
	t.emit(ChatEvent{Type: ChatToolResult, Call: id, Text: text, Error: failed, Ms: time.Since(start).Milliseconds()})
	return text, failed
}

// executing returns the context of the running answer if it is in execute
// mode, else nil.
func (t *chatTools) executing() context.Context {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.execute {
		return nil
	}
	return t.turn
}

// write runs a tool that changes a cluster: a dry run first, then the change
// itself once the user has confirmed what the dry run shows. asked is how long
// that took.
func (t *chatTools) write(ctx context.Context, id string, req *mcp.CallToolRequest, run func(*mcp.CallToolRequest) (mcp.Result, error)) (res mcp.Result, asked time.Duration, err error) {
	turn := t.executing()
	if turn == nil {
		return refuse(planRefusal), 0, nil
	}
	var args map[string]any
	if err := json.Unmarshal(req.Params.Arguments, &args); err != nil {
		res, err = run(req) // the tool reports what is wrong with them
		return res, 0, err
	}
	if dry, _ := args["dry_run"].(bool); dry {
		res, err = run(req)
		return res, 0, err
	}
	args["dry_run"] = true
	raw, err := json.Marshal(args)
	if err != nil {
		return nil, 0, err
	}
	preview, params := *req, *req.Params
	params.Arguments = raw
	preview.Params = &params
	res, err = run(&preview)
	if err != nil {
		return nil, 0, err
	}
	shown, ok := res.(*mcp.CallToolResult)
	if !ok || shown.IsError {
		return res, 0, nil // it would fail, so there is nothing to confirm
	}

	answer := make(chan bool, 1)
	t.mu.Lock()
	t.waiting[id] = answer
	t.mu.Unlock()
	defer func() {
		t.mu.Lock()
		delete(t.waiting, id)
		t.mu.Unlock()
	}()
	t.emit(ChatEvent{Type: ChatConfirm, Call: id, Tool: req.Params.Name, Text: toolText(shown)})
	since := time.Now()
	select {
	case ok := <-answer:
		if !ok {
			t.emit(ChatEvent{Type: ChatDecision, Call: id, Text: ChatDeclined})
			return refuse(declineRefusal), time.Since(since), nil
		}
		t.emit(ChatEvent{Type: ChatDecision, Call: id, Text: ChatApproved})
	case <-turn.Done():
		return refuse(endedRefusal), time.Since(since), nil
	case <-ctx.Done():
		return refuse(endedRefusal), time.Since(since), nil
	}
	if turn.Err() != nil { // stopped at the same moment
		return refuse(endedRefusal), time.Since(since), nil
	}
	asked = time.Since(since)
	res, err = run(req)
	return res, asked, err
}

// confirm passes on the user's answer; false when the call is not waiting.
func (t *chatTools) confirm(id string, ok bool) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	answer, waiting := t.waiting[id]
	if waiting {
		delete(t.waiting, id)
		answer <- ok
	}
	return waiting
}

func refuse(why string) *mcp.CallToolResult {
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: why}}}
}

// call runs a tool and returns its text, which the tools have already masked
// and truncated.
func (t *chatTools) call(ctx context.Context, c chat.Call) (string, bool) {
	res, err := t.session.CallTool(ctx, &mcp.CallToolParams{Name: c.Name, Arguments: c.Args})
	if err != nil {
		return err.Error(), true
	}
	return toolText(res), res.IsError
}

func toolText(r *mcp.CallToolResult) string {
	var b strings.Builder
	for _, part := range r.Content {
		if t, ok := part.(*mcp.TextContent); ok {
			b.WriteString(t.Text)
		}
	}
	return b.String()
}

// serve offers the tools on a random port of 127.0.0.1 to whoever has the
// random token it returns.
func (t *chatTools) serve() (url, token string, err error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", "", err
	}
	token = rand.Text()
	want := []byte("Bearer " + token)
	srv := t.srv
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil)
	hs := &http.Server{
		ReadHeaderTimeout: 10 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), want) != 1 {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			h.ServeHTTP(w, r)
		}),
	}
	t.http = hs
	go func() { _ = hs.Serve(ln) }()
	return "http://" + ln.Addr().String() + "/mcp", token, nil
}

// disconnect undoes connect and serve.
func (t *chatTools) disconnect() {
	if t.session != nil {
		_ = t.session.Close()
	}
	if t.http != nil {
		_ = t.http.Close()
		t.http = nil
	}
}

func (t *chatTools) close() {
	t.disconnect()
	_ = t.plan.Close()
}
