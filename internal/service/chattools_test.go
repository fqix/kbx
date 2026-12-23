package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/fqix/theseus/internal/chat"
	"github.com/fqix/theseus/internal/model"
	"github.com/fqix/theseus/internal/policy"
	"github.com/fqix/theseus/internal/store"
)

// writeProbe is a theseus_scale stand-in that records how it is called.
type writeProbe struct {
	mu   sync.Mutex
	runs []string
	fail bool
}

type probeInput struct {
	Name   string `json:"name"`
	DryRun bool   `json:"dry_run,omitempty"`
}

func (p *writeProbe) calls() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return strings.Join(p.runs, " ")
}

func (p *writeProbe) tools(t *testing.T, onConfirm func(tools *chatTools, e ChatEvent)) (*chatTools, func() []string) {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "t", Version: "1"}, nil)
	mcp.AddTool(srv, &mcp.Tool{Name: "theseus_scale"}, func(_ context.Context, _ *mcp.CallToolRequest, in probeInput) (*mcp.CallToolResult, any, error) {
		p.mu.Lock()
		defer p.mu.Unlock()
		what := "run"
		if in.DryRun {
			what = "dry"
		}
		p.runs = append(p.runs, what)
		if p.fail {
			return nil, nil, errors.New("forbidden")
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: what + " " + in.Name}}}, nil, nil
	})
	mcp.AddTool(srv, &mcp.Tool{Name: "theseus_get"}, func(context.Context, *mcp.CallToolRequest, probeInput) (*mcp.CallToolResult, any, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "from execute"}}}, nil, nil
	})
	var mu sync.Mutex
	var events []string
	var tools *chatTools
	plan := mcp.NewServer(&mcp.Implementation{Name: "p", Version: "1"}, nil)
	mcp.AddTool(plan, &mcp.Tool{Name: "theseus_get"}, func(context.Context, *mcp.CallToolRequest, probeInput) (*mcp.CallToolResult, any, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "from plan"}}}, nil, nil
	})
	tools, err := newChatTools(plan, "t", func(e ChatEvent) {
		mu.Lock()
		events = append(events, e.Type+":"+e.Text)
		mu.Unlock()
		if e.Type == ChatConfirm && onConfirm != nil {
			go onConfirm(tools, e)
		}
	})
	if err == nil {
		err = tools.connect(srv)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tools.close)
	return tools, func() []string { mu.Lock(); defer mu.Unlock(); return slices.Clone(events) }
}

func scaleCall(args string) chat.Call {
	return chat.Call{ID: "x", Name: "theseus_scale", Args: json.RawMessage(args)}
}

func TestWriteNeedsConfirmation(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name    string
		execute bool
		fail    bool
		args    string
		answer  func(*chatTools, ChatEvent)
		runs    string // what reached the tool
		text    string
		failed  bool
	}{
		{name: "plan mode", args: `{"name":"web"}`, text: "plan mode", failed: true},
		{name: "plan mode refuses a dry run too", args: `{"name":"web","dry_run":true}`, text: "plan mode", failed: true},
		{name: "confirmed", execute: true, args: `{"name":"web"}`, runs: "dry run", text: "run web",
			answer: func(c *chatTools, e ChatEvent) {
				if e.Text != "dry web" {
					t.Errorf("preview %q", e.Text)
				}
				c.confirm(e.Call, true)
			}},
		{name: "declined", execute: true, args: `{"name":"web"}`, runs: "dry", text: "declined", failed: true,
			answer: func(c *chatTools, e ChatEvent) { c.confirm(e.Call, false) }},
		{name: "a dry run needs none", execute: true, args: `{"name":"web","dry_run":true}`, runs: "dry", text: "dry web"},
		{name: "a failing dry run is not shown", execute: true, fail: true, args: `{"name":"web"}`, runs: "dry", text: "forbidden", failed: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := &writeProbe{fail: tt.fail}
			answer := tt.answer
			if answer == nil {
				answer = func(*chatTools, ChatEvent) { t.Error("nothing to confirm") }
			}
			tools, _ := p.tools(t, answer)
			tools.begin(ctx, tt.execute)
			defer tools.end()
			text, failed := tools.call(ctx, scaleCall(tt.args))
			if failed != tt.failed || !strings.Contains(text, tt.text) {
				t.Errorf("got %q failed=%v", text, failed)
			}
			if p.calls() != tt.runs {
				t.Errorf("tool runs %q, want %q", p.calls(), tt.runs)
			}
		})
	}
}

// Reads go to the tools of the mode: those of plan mode are read-only throughout.
func TestReadsFollowTheMode(t *testing.T) {
	tools, _ := (&writeProbe{}).tools(t, nil)
	for _, execute := range []bool{false, true} {
		tools.begin(t.Context(), execute)
		text, failed := tools.call(t.Context(), chat.Call{Name: "theseus_get", Args: json.RawMessage(`{"name":"x"}`)})
		if want := map[bool]string{false: "from plan", true: "from execute"}[execute]; failed || text != want {
			t.Errorf("execute=%v: %q", execute, text)
		}
		tools.end()
	}
}

// Stopping the answer withdraws the question, and a late answer does nothing.
func TestStopWhileConfirming(t *testing.T) {
	p := &writeProbe{}
	ctx, cancel := context.WithCancel(context.Background())
	var asked ChatEvent
	tools, _ := p.tools(t, func(_ *chatTools, e ChatEvent) { asked = e; cancel() })
	tools.begin(ctx, true)
	// an agent CLI's request does not end with the turn
	text, failed := tools.call(context.Background(), scaleCall(`{"name":"web"}`))
	if !failed || !strings.Contains(text, "stopped") || p.calls() != "dry" {
		t.Errorf("got %q failed=%v, runs %q", text, failed, p.calls())
	}
	if tools.confirm(asked.Call, true) {
		t.Error("the call is no longer waiting")
	}
	tools.end()
	if text, failed := tools.call(context.Background(), scaleCall(`{"name":"web"}`)); !failed || p.calls() != "dry" {
		t.Errorf("a call after the answer ended must not run: %q", text)
	}
}

func TestChatWritePolicy(t *testing.T) {
	c := model.ChatSettings{AllowedConnections: []string{"a", "b"}, WritableConnections: []string{"b", "c"}, Connections: map[string]model.ConnPolicy{"b": {Namespaces: []string{"x"}}}}
	plan, execute := c.Policy(false), c.Policy(true)
	if plan.Mode != model.MCPReadOnly || execute.Mode != model.MCPReadWrite {
		t.Errorf("modes %s, %s", plan.Mode, execute.Mode)
	}
	if !execute.Connections["a"].ReadOnly || execute.Connections["b"].ReadOnly || len(execute.Connections["b"].Namespaces) != 1 {
		t.Errorf("execute: %+v", execute.Connections)
	}
	if slices.Contains(execute.AllowedConnections, "c") {
		t.Error("a writable connection that is not exposed stays hidden")
	}
	if c.Connections["b"].ReadOnly {
		t.Error("the settings must not change")
	}
}

// answering returns a model service that answers with text and records requests.
func answering(t *testing.T, text string) (*httptest.Server, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet { // the context window
			return
		}
		var b bytes.Buffer
		_, _ = b.ReadFrom(r.Body)
		mu.Lock()
		bodies = append(bodies, b.String())
		mu.Unlock()
		_, _ = w.Write([]byte(`data: {"choices":[{"delta":{"content":"` + text + `"},"finish_reason":"stop"}]}` + "\n\ndata: [DONE]\n\n"))
	}))
	t.Cleanup(srv.Close)
	return srv, func() []string { mu.Lock(); defer mu.Unlock(); return slices.Clone(bodies) }
}

func TestChatHistory(t *testing.T) {
	srv, bodies := answering(t, "all good")
	out := filepath.Join(t.TempDir(), "chat.md")
	core, st := newCore(t, func(o *Options) {
		o.SaveFile = func(_, _ string) (string, error) { return out, nil }
	})
	svc := NewChatService(core, NewBrowseService(core))
	defer svc.ServiceShutdown()
	useAPI(t, svc, srv.URL)
	send := func(id, text string) {
		t.Helper()
		sendWait(t, svc, ChatMessage{Chat: id, Text: text})
	}
	send("one", "is the\n  zebra cluster fine?")
	send("two", "other")

	list, err := svc.History()
	if err != nil || len(list) != 2 || list[0].ID != "two" || list[1].Title != "is the zebra cluster fine?" {
		t.Fatalf("history %+v, %v", list, err)
	}
	raw, err := os.ReadFile(filepath.Join(st.Dir(), "chats", "one"))
	if err != nil || bytes.Contains(raw, []byte("zebra")) {
		t.Errorf("the file must be encrypted: %v", err)
	}

	// after a restart the model has to be told what was said
	if err := svc.ServiceShutdown(); err != nil {
		t.Fatal(err)
	}
	svc = NewChatService(core, NewBrowseService(core))
	defer svc.ServiceShutdown()
	send("one", "and now?")
	if last := bodies()[2]; !strings.Contains(last, "earlier_conversation") || !strings.Contains(last, "zebra") || !strings.Contains(last, "all good") {
		t.Errorf("the saved chat should be retold: %s", last)
	}
	send("one", "thanks")
	if last := bodies()[3]; strings.Count(last, "<earlier_conversation>")+strings.Count(last, `\u003cearlier_conversation\u003e`) != 1 {
		t.Errorf("it should be retold once: %s", last)
	}
	rec, err := svc.Open("one")
	if err != nil || len(rec.Items) != 6 || rec.Items[1].Parts[0].Text != "all good" {
		t.Fatalf("record %+v, %v", rec, err)
	}

	// an earlier message is replaced, and the model forgets what came after it
	at := 2
	sendWait(t, svc, ChatMessage{Chat: "one", Text: "instead", Replace: &at})
	if last := bodies()[4]; !strings.Contains(last, "zebra") || strings.Contains(last, "and now?") || strings.Contains(last, "thanks") {
		t.Errorf("after an edit: %s", last)
	}
	if rec, _ := svc.Open("one"); len(rec.Items) != 4 || rec.Items[2].Text != "instead" {
		t.Errorf("after an edit: %+v", rec.Items)
	}
	at = 1
	if err := svc.Send(ChatMessage{Chat: "one", Text: "x", Replace: &at}); err == nil {
		t.Error("an answer cannot be replaced")
	}

	for _, id := range []string{"one", "two"} { // in memory and not
		if err := errors.Join(svc.Rename(id, "new "+id), svc.Pin(id, id == "two")); err != nil {
			t.Fatal(err)
		}
	}
	if list, _ := svc.History(); list[0].Title != "new two" || !list[0].Pinned || list[1].Title != "new one" || list[1].Status != ChatDone {
		t.Errorf("history %+v", list)
	}
	if err := svc.Rename("one", "  "); err == nil {
		t.Error("want a name")
	}

	at = 3
	if path, err := svc.Export("one", &at, "Export"); err != nil || path != out {
		t.Fatalf("export %q, %v", path, err)
	}
	if md, _ := os.ReadFile(out); strings.Contains(string(md), "## User") || !strings.Contains(string(md), "all good") {
		t.Errorf("one answer: %s", md)
	}
	if path, err := svc.Export("one", nil, "Export"); err != nil || path != out {
		t.Fatalf("export %q, %v", path, err)
	}
	if md, _ := os.ReadFile(out); !strings.Contains(string(md), "## User") || !strings.Contains(string(md), "all good") {
		t.Errorf("markdown: %s", md)
	}

	if err := svc.Delete("one"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Open("one"); !errors.Is(err, store.ErrChatNotFound) {
		t.Errorf("still there: %v", err)
	}
	for _, id := range []string{"../config.json", "a/b", "", "."} {
		if _, err := svc.Open(id); err == nil || errors.Is(err, store.ErrChatNotFound) {
			t.Errorf("%q should be an invalid ID: %v", id, err)
		}
	}
}

func TestChatMarkdown(t *testing.T) {
	md := chatMarkdown(&ChatRecord{Title: "x", Items: []ChatItem{{Role: ChatAssistant, Stopped: true, Parts: []ChatPart{
		{Tool: "theseus_apply", Args: "{}", Preview: "+a: ```", Decision: ChatDeclined, Done: true, Result: "no"},
	}}}})
	for _, want := range []string{"````diff\n+a: ```\n````", "Change (declined)", "> Stopped."} {
		if !strings.Contains(md, want) {
			t.Errorf("lacks %q:\n%s", want, md)
		}
	}
}

func TestChatNote(t *testing.T) {
	cfg := &store.Config{
		Connections: []model.Connection{{ID: "a", Name: "dev"}, {ID: "b", Name: "live", Production: true}, {ID: "c", Name: "hidden"}},
		Chat:        model.ChatSettings{AllowedConnections: []string{"a", "b"}, WritableConnections: []string{"a", "b", "c"}},
	}
	note := chatNote(cfg, ChatMessage{ConnID: "c", Text: "hi"})
	if !strings.Contains(note, "mode: plan") || !strings.Contains(note, "can change: dev\n") || strings.Contains(note, "hidden") || strings.Contains(note, "live") {
		t.Errorf("plan: %s", note)
	}
	note = chatNote(cfg, ChatMessage{ConnID: "b", Execute: true, Text: "see @pods/x/y"})
	if !strings.Contains(note, "mode: execute") || !strings.Contains(note, "selected connection: live") || !strings.Contains(note, "@resource/namespace/name") {
		t.Errorf("execute: %s", note)
	}
}

// How an answer ends reaches the frontend as an event, once the chat is free
// for the next message.
func TestChatEnds(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b bytes.Buffer
		_, _ = b.ReadFrom(r.Body)
		if strings.Contains(b.String(), "ZZ-WAIT") {
			select {
			case <-r.Context().Done():
			case <-release:
			}
			return
		}
		w.WriteHeader(http.StatusTeapot)
	}))
	defer srv.Close()
	defer close(release)
	ends := make(chan ChatEvent, 1)
	core, _ := newCore(t, func(o *Options) {
		o.Emit = func(_ string, data any) {
			if e, ok := data.(ChatEvent); ok && (e.Type == ChatEnd || e.Type == ChatStopped) {
				ends <- e
			}
		}
	})
	svc := NewChatService(core, NewBrowseService(core))
	defer svc.ServiceShutdown()
	useAPI(t, svc, srv.URL)
	if err := svc.Send(ChatMessage{Chat: "fails", Text: "x"}); err != nil {
		t.Fatal(err)
	}
	if e := <-ends; e.Type != ChatEnd || !strings.Contains(e.Text, "418") {
		t.Errorf("failure: %+v", e)
	}
	if err := svc.Send(ChatMessage{Chat: "stops", Text: "ZZ-WAIT"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Send(ChatMessage{Chat: "stops", Text: "x"}); err == nil {
		t.Error("a second message must wait for the answer")
	}
	svc.Stop("stops")
	if e := <-ends; e.Type != ChatStopped || e.Text != "" {
		t.Errorf("stop: %+v", e)
	}
	if rec, err := svc.Open("stops"); err != nil || !rec.Items[1].Stopped {
		t.Errorf("saved: %+v, %v", rec, err)
	}
}

// Execute mode adds the write tools, which the user confirms, and no read tool
// that has to be chosen.
func TestChatToolsInExecuteMode(t *testing.T) {
	core, _ := newCore(t, nil)
	if err := core.update(func(cfg *store.Config) error {
		cfg.Connections = []model.Connection{{ID: "c1", Name: "a", Mode: model.ModeDirect}}
		cfg.Chat.AllowedConnections, cfg.Chat.WritableConnections = []string{"c1"}, []string{"c1"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	cfg, err := chatConfigLoader{core, true}.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.MCP.AllowedTools; !slices.Equal(got, slices.Concat(policy.DefaultTools, policy.WriteTools)) {
		t.Errorf("tools %v", got)
	}
}
