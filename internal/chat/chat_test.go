package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/fqix/theseus/internal/model"
)

var testTools = []Tool{{Name: "theseus_get", Description: "Get resources", Schema: map[string]any{
	"type": "object", "properties": map[string]any{"resource": map[string]any{"type": "string"}},
	"required": []any{"resource"}, "additionalProperties": false,
}}}

// fakeService answers each request with the next of the given streams and
// records the requests.
type fakeService struct {
	*httptest.Server
	mu      sync.Mutex
	bodies  []map[string]any
	headers []http.Header
	paths   []string
}

func newFakeService(t *testing.T, streams ...string) *fakeService {
	t.Helper()
	f := &fakeService{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet { // looks up the context window
			w.WriteHeader(http.StatusNotFound)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Errorf("request body: %v", err)
		}
		f.mu.Lock()
		n := len(f.bodies)
		f.bodies, f.headers, f.paths = append(f.bodies, body), append(f.headers, r.Header), append(f.paths, r.URL.Path)
		f.mu.Unlock()
		if n >= len(streams) {
			t.Errorf("unexpected request %d", n+1)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, streams[n])
	}))
	t.Cleanup(f.Close)
	return f
}

// recorder is a Handler that keeps what it gets.
type recorder struct {
	mu    sync.Mutex
	text  strings.Builder
	calls []string
}

func (r *recorder) handler() Handler {
	return Handler{
		OnText: func(t string) { r.text.WriteString(t) },
		CallTool: func(_ context.Context, c Call) (string, bool) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.calls = append(r.calls, c.Name+string(c.Args))
			return "NAME\nweb-1", false
		},
	}
}

func sse(events ...string) string {
	var b strings.Builder
	for _, e := range events {
		var t struct {
			Type string `json:"type"`
		}
		_ = json.Unmarshal([]byte(e), &t)
		fmt.Fprintf(&b, "event: %s\ndata: %s\n\n", t.Type, e)
	}
	return b.String()
}

func anthropicStream(stop string, blocks ...string) string {
	ev := []string{`{"type":"message_start","message":{"id":"m","type":"message","role":"assistant","model":"claude-opus-5-5","content":[],"stop_reason":null,"usage":{"input_tokens":1,"output_tokens":1}}}`}
	ev = append(ev, blocks...)
	ev = append(ev, `{"type":"message_delta","delta":{"stop_reason":"`+stop+`"},"usage":{"output_tokens":5}}`, `{"type":"message_stop"}`)
	return sse(ev...)
}

var (
	thinkingBlock = []string{
		`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig-1"}}`,
		`{"type":"content_block_stop","index":0}`,
	}
	toolBlock = []string{
		`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"tu_1","name":"theseus_get","input":{}}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"resource\":"}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"\"pods\"}"}}`,
		`{"type":"content_block_stop","index":1}`,
	}
	textBlock = []string{
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"web-1 "}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"runs"}}`,
		`{"type":"content_block_stop","index":0}`,
	}
)

func TestAnthropicToolLoop(t *testing.T) {
	// must not leak into requests that use the key set in Theseus
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "env-token")
	t.Setenv("ANTHROPIC_BASE_URL", "http://127.0.0.1:1")
	f := newFakeService(t, anthropicStream("tool_use", slices.Concat(thinkingBlock, toolBlock)...), anthropicStream("end_turn", textBlock...))
	c, err := New(model.ChatAnthropic, "sys", testTools, 0)
	if err != nil {
		t.Fatal(err)
	}
	var rec recorder
	if err := c.Send(context.Background(), Endpoint{BaseURL: f.URL, Key: "k1"}, Message{Text: "pods?"}, rec.handler()); err != nil {
		t.Fatal(err)
	}
	if rec.text.String() != "web-1 runs" || !slices.Equal(rec.calls, []string{`theseus_get{"resource":"pods"}`}) {
		t.Fatalf("text %q, calls %v", rec.text.String(), rec.calls)
	}
	if h := f.headers[0]; h.Get("Authorization") != "Bearer k1" {
		t.Errorf("wrong credentials: %v", h)
	}
	if f.bodies[0]["model"] != DefaultAnthropicModel {
		t.Errorf("model %v", f.bodies[0]["model"])
	}
	schema, _ := json.Marshal(f.bodies[0]["tools"].([]any)[0].(map[string]any)["input_schema"])
	want, _ := json.Marshal(testTools[0].Schema)
	if string(schema) != string(want) {
		t.Errorf("tool schema %s, want %s", schema, want)
	}
	// the second request carries the whole reply, thinking included, and the result
	hist, _ := json.Marshal(f.bodies[1]["messages"])
	for _, s := range []string{`"signature":"sig-1"`, `"id":"tu_1"`, `"tool_use_id":"tu_1"`, `web-1`} {
		if !strings.Contains(string(hist), s) {
			t.Errorf("history lacks %s: %s", s, hist)
		}
	}
}

func TestAnthropicRefusalAndMissingKey(t *testing.T) {
	f := newFakeService(t, anthropicStream("refusal", textBlock...))
	c, _ := New(model.ChatAnthropic, "sys", nil, 0)
	var rec recorder
	if err := c.Send(context.Background(), Endpoint{}, Message{Text: "hi"}, rec.handler()); err == nil || !strings.Contains(err.Error(), "API key") {
		t.Fatalf("want a missing key error, got %v", err)
	}
	if err := c.Send(context.Background(), Endpoint{BaseURL: f.URL, Key: "k"}, Message{Text: "hi"}, rec.handler()); err == nil || !strings.Contains(err.Error(), "declined") {
		t.Fatalf("want a refusal, got %v", err)
	}
	if n := len(c.p.(*anthropicProvider).messages); n != 2 {
		t.Errorf("a refused answer must not be kept: %d messages", n)
	}
}

func TestHasFallback(t *testing.T) {
	for m, want := range map[string]bool{"claude-opus-5-5": true, "claude-fable-5-2": true, "claude-haiku-5-5": false, "claude-sonnet-4-6": false} {
		if hasFallback(m) != want {
			t.Errorf("%s: want %v", m, want)
		}
	}
}

func oaStream(chunks ...string) string {
	return "data: " + strings.Join(append(chunks, "[DONE]"), "\n\ndata: ") + "\n\n"
}

func TestOpenAIToolLoop(t *testing.T) {
	f := newFakeService(t,
		// two calls in one reply, their arguments in pieces; "stop" despite the calls, as some servers do
		oaStream(
			`{"choices":[{"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"a","type":"function","function":{"name":"theseus_get","arguments":"{\"resource\":"}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"pods\"}"}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":1,"function":{"name":"theseus_get","arguments":""}}]}}]}`,
			`{"choices":[{"delta":{},"finish_reason":"stop"}]}`,
			`{"choices":[],"usage":{}}`),
		oaStream(`{"choices":[{"delta":{"content":"web-1 "}}]}`, `{"choices":[{"delta":{"content":"runs"},"finish_reason":"stop"}]}`))
	c, _ := New(model.ChatOpenAI, "sys", testTools, 0)
	var rec recorder
	if err := c.Send(context.Background(), Endpoint{BaseURL: f.URL + "/v1/", Model: "qwen"}, Message{Text: "pods?"}, rec.handler()); err != nil {
		t.Fatal(err)
	}
	slices.Sort(rec.calls)
	if rec.text.String() != "web-1 runs" || !slices.Equal(rec.calls, []string{`theseus_get{"resource":"pods"}`, `theseus_get{}`}) {
		t.Fatalf("text %q, calls %v", rec.text.String(), rec.calls)
	}
	if f.paths[0] != "/v1/chat/completions" || f.headers[0].Get("Authorization") != "" {
		t.Errorf("path %s, headers %v", f.paths[0], f.headers[0])
	}
	msgs := f.bodies[1]["messages"].([]any)
	if len(msgs) != 5 { // system, user, assistant, two results
		t.Fatalf("history: %v", msgs)
	}
	calls := msgs[2].(map[string]any)["tool_calls"].([]any)
	for i, call := range calls {
		id := call.(map[string]any)["id"]
		if id == "" || msgs[3+i].(map[string]any)["tool_call_id"] != id {
			t.Errorf("result %d does not match its call %v: %v", i, id, msgs[3+i])
		}
	}
}

func TestOpenAIErrors(t *testing.T) {
	tests := []struct {
		name, stream, want string
	}{
		{"cut off", oaStream(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"a","function":{"name":"theseus_get","arguments":"{\"reso"}}]},"finish_reason":"length"}]}`), "cut off"},
		{"early end", "data: {\"choices\":[{\"delta\":{\"content\":\"x\"}}]}\n\n", "before the answer was complete"},
		{"error in stream", "data: {\"error\":{\"message\":\"out of memory\"}}\n\n", "out of memory"},
		{"filtered", oaStream(`{"choices":[{"delta":{},"finish_reason":"content_filter"}]}`), "declined"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeService(t, tt.stream)
			c, _ := New(model.ChatOpenAI, "sys", testTools, 0)
			var rec recorder
			err := c.Send(context.Background(), Endpoint{BaseURL: f.URL, Model: "m"}, Message{Text: "hi"}, rec.handler())
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("want %q, got %v", tt.want, err)
			}
			if len(rec.calls) != 0 {
				t.Errorf("no tool should run: %v", rec.calls)
			}
		})
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		io.WriteString(w, `{"error":{"message":"bad key"}}`)
	}))
	defer srv.Close()
	c, _ := New(model.ChatOpenAI, "sys", nil, 0)
	var rec recorder
	if err := c.Send(context.Background(), Endpoint{BaseURL: srv.URL, Model: "m"}, Message{Text: "hi"}, rec.handler()); err == nil || !strings.Contains(err.Error(), "401") || !strings.Contains(err.Error(), "bad key") {
		t.Fatalf("got %v", err)
	}
}

// Stopping while a tool runs must leave a history the service accepts: every
// call has a result.
func TestStopDuringTool(t *testing.T) {
	call := `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"a","function":{"name":"theseus_get","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`
	f := newFakeService(t, oaStream(call), oaStream(`{"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}`))
	c, _ := New(model.ChatOpenAI, "sys", testTools, 0)
	ctx, cancel := context.WithCancel(context.Background())
	var rec recorder
	h := rec.handler()
	h.CallTool = func(context.Context, Call) (string, bool) { cancel(); return "stopped", true }
	ep := Endpoint{BaseURL: f.URL, Model: "m"}
	if err := c.Send(ctx, ep, Message{Text: "hi"}, h); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	if err := c.Send(context.Background(), ep, Message{Text: "go on"}, h); err != nil {
		t.Fatal(err)
	}
	var roles []string
	for _, m := range f.bodies[1]["messages"].([]any) {
		roles = append(roles, m.(map[string]any)["role"].(string))
	}
	if want := []string{"system", "user", "assistant", "tool", "user"}; !slices.Equal(roles, want) {
		t.Errorf("history %v, want %v", roles, want)
	}
}

func TestModels(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer k" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"data":[{"id":"b","type":"model","display_name":"Model B"},{"id":"a","type":"model","display_name":"Model A"}],"has_more":false}`)
	}))
	defer srv.Close()
	for kind, want := range map[string]string{model.ChatOpenAI: "[{a  0} {b  0}]", model.ChatAnthropic: "[{b Model B 0} {a Model A 0}]"} {
		got, err := Models(context.Background(), kind, Endpoint{BaseURL: srv.URL, Key: "k"})
		if err != nil || fmt.Sprint(got) != want {
			t.Errorf("%s: %v %v, want %s", kind, got, err, want)
		}
	}
	if _, err := Models(context.Background(), model.ChatOpenAI, Endpoint{BaseURL: srv.URL}); err == nil || !strings.Contains(err.Error(), "401") {
		t.Errorf("want the service's error, got %v", err)
	}
}

func TestParseAgentModels(t *testing.T) {
	if got := parseModelLines([]byte("Fetching available models...\ngemini-4-high\tGemini 4 (High)\n\nopencode/pickle\n")); fmt.Sprint(got) != "[{gemini-4-high Gemini 4 (High) 0} {opencode/pickle  0}]" {
		t.Errorf("lines: %v", got)
	}
	got, err := parseCodexModels([]byte(`{"models":[{"slug":"gpt-x","display_name":"GPT X","visibility":"list"},{"slug":"internal","visibility":"hide"}]}`))
	if err != nil || fmt.Sprint(got) != "[{gpt-x GPT X 0}]" {
		t.Errorf("codex: %v %v", got, err)
	}
}

// scripted answers chat completions with text; overflow makes requests whose
// body is longer fail the way services do.
func scripted(t *testing.T, overflow int, answer func(body string) string) (*httptest.Server, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/models") {
			io.WriteString(w, `{"data":[]}`)
			return
		}
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(b))
		mu.Unlock()
		if overflow > 0 && len(b) > overflow {
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, `{"error":{"message":"This model's maximum context length is 4096 tokens"}}`)
			return
		}
		io.WriteString(w, answer(string(b)))
	}))
	t.Cleanup(srv.Close)
	return srv, func() []string { mu.Lock(); defer mu.Unlock(); return slices.Clone(bodies) }
}

func says(text string) string {
	b, _ := json.Marshal(text)
	return oaStream(`{"choices":[{"delta":{"content":` + string(b) + `},"finish_reason":"stop"}]}`)
}

func TestCompact(t *testing.T) {
	long := strings.Repeat("log line about the zebra pod\n", 400) // about 11 KB
	answer := func(body string) string {
		if strings.Contains(body, "You summarize the start") {
			return says("SUMMARY: zebra is fine")
		}
		return says("noted")
	}
	for name, tt := range map[string]struct{ window, overflow int }{
		"the window is known":        {window: 10_000},
		"the service says it's full": {overflow: 20_000},
	} {
		t.Run(name, func(t *testing.T) {
			srv, bodies := scripted(t, tt.overflow, answer)
			c, _ := New(model.ChatOpenAI, "sys", testTools, 0)
			ep := Endpoint{BaseURL: srv.URL, Model: "m", Window: tt.window}
			compacted := 0
			h := Handler{OnText: func(string) {}, OnCompact: func() { compacted++ }}
			for _, text := range []string{"first " + long, "second " + long, "third question"} {
				if err := c.Send(context.Background(), ep, Message{Text: text}, h); err != nil {
					t.Fatal(err)
				}
			}
			if compacted == 0 {
				t.Fatal("the conversation should have been compacted")
			}
			all := bodies()
			last := all[len(all)-1]
			if !strings.Contains(last, "SUMMARY: zebra is fine") || !strings.Contains(last, "third question") || !strings.Contains(last, `"role":"system","content":"sys"`) {
				t.Errorf("the model should see the summary and the recent part: %.600s", last)
			}
			if len(last) > 3*10_000 {
				t.Errorf("still %d bytes", len(last))
			}
		})
	}
}

func TestRender(t *testing.T) {
	got := render([]entry{{"User", "old"}, {"Tool result", strings.Repeat("x", 100)}, {"Assistant", "新"}}, 60)
	if len(got) > 90 || !strings.HasSuffix(got, "Assistant: 新") || !strings.Contains(got, "left out") {
		t.Errorf("%d bytes: %q", len(got), got)
	}
}

func TestOpenAIOptions(t *testing.T) {
	tries := 0
	var body map[string]any
	var header http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			io.WriteString(w, `{"data":[]}`)
			return
		}
		if tries++; tries == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		header = r.Header
		_ = json.NewDecoder(r.Body).Decode(&body)
		io.WriteString(w, oaStream(`{"choices":[{"delta":{"reasoning_content":"hm"}}]}`, `{"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}`, `{"choices":[],"usage":{"prompt_tokens":7,"completion_tokens":2}}`))
	}))
	defer srv.Close()
	c, _ := New(model.ChatOpenAI, "sys", nil, 0)
	reasoning, usage := "", Usage{}
	h := Handler{OnText: func(string) {}, OnReasoning: func(s string) { reasoning += s }, OnUsage: func(u Usage) { usage = u }}
	ep := Endpoint{BaseURL: srv.URL, Model: "m", Effort: "high", MaxOutput: 99, Headers: map[string]string{"X-Tenant": "a"}}
	msg := Message{Text: "hi", Images: []Image{{Name: "a.png", MediaType: "image/png", Data: "QUJD"}}}
	if err := c.Send(context.Background(), ep, msg, h); err == nil || !strings.Contains(err.Error(), "429") {
		t.Fatalf("without retries: %v", err)
	}
	tries, ep.Retries = 0, 1
	if err := c.Send(context.Background(), ep, msg, h); err != nil {
		t.Fatal(err)
	}
	if body["reasoning_effort"] != "high" || body["max_tokens"] != 99.0 || header.Get("X-Tenant") != "a" {
		t.Errorf("request %v %v", body, header)
	}
	if raw, _ := json.Marshal(body["messages"]); !strings.Contains(string(raw), "data:image/png;base64,QUJD") {
		t.Errorf("no image: %s", raw)
	}
	if reasoning != "hm" || usage != (Usage{Input: 7, Output: 2}) {
		t.Errorf("reasoning %q, usage %+v", reasoning, usage)
	}
}

func TestTruncated(t *testing.T) {
	srv, _ := scripted(t, 0, func(string) string {
		return oaStream(`{"choices":[{"delta":{"content":"half"},"finish_reason":"length"}]}`)
	})
	c, _ := New(model.ChatOpenAI, "sys", nil, 0)
	if err := c.Send(context.Background(), Endpoint{BaseURL: srv.URL, Model: "m"}, Message{Text: "x"}, Handler{OnText: func(string) {}}); !errors.Is(err, ErrTruncated) {
		t.Errorf("got %v", err)
	}
}

func TestAnthropicOptions(t *testing.T) {
	var body map[string]any
	var header http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		header = r.Header
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, anthropicStream("end_turn", append([]string{
			`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":""}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"hm"}}`,
			`{"type":"content_block_stop","index":0}`}, textBlock[0:0]...)...))
	}))
	defer srv.Close()
	reasoning, usage := "", Usage{}
	h := Handler{OnText: func(string) {}, OnReasoning: func(s string) { reasoning += s }, OnUsage: func(u Usage) { usage = u }}
	for m, thinks := range map[string]bool{"claude-opus-5-5": true, "claude-haiku-4-5": false} {
		body = nil
		c, _ := New(model.ChatAnthropic, "sys", nil, 0)
		ep := Endpoint{BaseURL: srv.URL, Key: "k", Model: m, Effort: "low", MaxOutput: 123, Headers: map[string]string{"X-Tenant": "a"}}
		if err := c.Send(context.Background(), ep, Message{Text: "hi", Images: []Image{{MediaType: "image/png", Data: "QUJD"}}}, h); err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(body)
		if (body["thinking"] != nil) != thinks || body["max_tokens"] != 123.0 || header.Get("X-Tenant") != "a" ||
			!strings.Contains(string(raw), `"effort":"low"`) || !strings.Contains(string(raw), `"data":"QUJD"`) {
			t.Errorf("%s: %s", m, raw)
		}
	}
	if !strings.Contains(reasoning, "hm") || usage.Output != 5 {
		t.Errorf("reasoning %q, usage %+v", reasoning, usage)
	}
}

// Compacting keeps what the running answer needs: the message with its images
// and the rules from earlier ones.
func TestCompactKeepsTheMessage(t *testing.T) {
	srv, bodies := scripted(t, 0, func(body string) string {
		if strings.Contains(body, "You summarize the start") {
			return says("SUMMARY")
		}
		return says("noted")
	})
	c, _ := New(model.ChatOpenAI, "sys", nil, 0)
	ep := Endpoint{BaseURL: srv.URL, Model: "m", Window: 10_000}
	compacted := 0
	h := Handler{OnText: func(string) {}, OnCompact: func() { compacted++ }}
	const rules = "<user_rules>stay calm</user_rules>\n"
	long := strings.Repeat("log line about the zebra pod\n", 400)
	if err := c.Send(context.Background(), ep, Message{Text: rules + long, Rules: rules}, h); err != nil {
		t.Fatal(err)
	}
	compacted = 0
	if err := c.Send(context.Background(), ep, Message{Text: "what is in the picture?\n" + strings.ReplaceAll(long, "zebra", "other"), Rules: rules, Images: []Image{{MediaType: "image/png", Data: "QUJD"}}}, h); err != nil {
		t.Fatal(err)
	}
	if compacted != 1 {
		t.Fatalf("compacted %d times", compacted)
	}
	all := bodies()
	for _, want := range []string{"what is in the picture?", "base64,QUJD", "stay calm", "SUMMARY"} {
		if n := strings.Count(all[len(all)-1], want); n != 1 {
			t.Errorf("%q is there %d times", want, n)
		}
	}
}

// With a small window and the tools' descriptions taking much of it, compacting
// must make room for more than one step.
func TestCompactSmallWindow(t *testing.T) {
	tools := []Tool{{Name: "get", Description: strings.Repeat("d", 10_000), Schema: map[string]any{"type": "object"}}}
	step, summaries := 0, 0
	srv, _ := scripted(t, 0, func(body string) string {
		if strings.Contains(body, "You summarize the start") {
			summaries++
			return says(strings.Repeat("s", 20_000))
		}
		if step++; step <= 8 {
			return oaStream(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c","function":{"name":"get","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`)
		}
		return says("done")
	})
	c, _ := New(model.ChatOpenAI, "sys", tools, 0)
	h := Handler{OnText: func(string) {}, CallTool: func(context.Context, Call) (string, bool) { return strings.Repeat("r", 900), false }}
	if err := c.Send(context.Background(), Endpoint{BaseURL: srv.URL, Model: "m", Window: 8192}, Message{Text: "go"}, h); err != nil {
		t.Fatal(err)
	}
	if summaries == 0 || summaries > 4 {
		t.Errorf("%d summaries in 9 steps", summaries)
	}
}

func TestContextFull(t *testing.T) {
	for msg, want := range map[string]bool{
		"This model's maximum context length is 4096 tokens":                               true,
		"prompt is too long: 210000 tokens > 200000 maximum":                               true,
		"the model service returned 429: Too many tokens, please wait before trying again": false,
	} {
		if contextFull(errors.New(msg)) != want {
			t.Errorf("%q: want %v", msg, want)
		}
	}
}

// Some services give all parallel calls the same index.
func TestOpenAICallsSharingAnIndex(t *testing.T) {
	n := 0
	srv, _ := scripted(t, 0, func(string) string {
		if n++; n > 1 {
			return says("ok")
		}
		return oaStream(
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"a","function":{"name":"x","arguments":"{\"n\":"}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"1}"}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"b","function":{"name":"y","arguments":"{\"n\":2}"}}]},"finish_reason":"tool_calls"}]}`)
	})
	c, _ := New(model.ChatOpenAI, "sys", nil, 0)
	var mu sync.Mutex
	var got []string
	h := Handler{OnText: func(string) {}, CallTool: func(_ context.Context, k Call) (string, bool) {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, k.ID+k.Name+string(k.Args))
		return "", false
	}}
	if err := c.Send(context.Background(), Endpoint{BaseURL: srv.URL, Model: "m"}, Message{Text: "q"}, h); err != nil {
		t.Fatal(err)
	}
	slices.Sort(got)
	if strings.Join(got, " ") != `ax{"n":1} by{"n":2}` {
		t.Errorf("calls %v", got)
	}
}
