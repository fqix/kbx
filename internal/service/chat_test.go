package service

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/fqix/theseus/internal/chat"
	"github.com/fqix/theseus/internal/model"
	"github.com/fqix/theseus/internal/policy"
	"github.com/fqix/theseus/internal/store"
)

// sendWait sends a message and waits for the answer, which must not fail.
func sendWait(t *testing.T, svc *ChatService, msg ChatMessage) {
	t.Helper()
	if err := svc.Send(msg); err != nil {
		t.Fatal(err)
	}
	if last := waitAnswer(svc, msg.Chat); last.Error != "" {
		t.Fatal(last.Error)
	}
}

// waitAnswer waits for the running answer of a chat and returns it.
func waitAnswer(svc *ChatService, id string) ChatItem {
	svc.mu.Lock()
	cur := svc.chats[id]
	svc.mu.Unlock()
	<-cur.done
	rec := cur.log.snapshot()
	return rec.Items[len(rec.Items)-1]
}

// useAPI sets up an OpenAI-compatible service as the one that answers.
func useAPI(t *testing.T, svc *ChatService, url string) string {
	t.Helper()
	id, err := svc.SaveConfig(ChatConfigInput{Config: model.ChatConfig{Name: "test", Kind: model.ChatOpenAI, BaseURL: url, Model: "m"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.SetActive(id, "m", ""); err != nil {
		t.Fatal(err)
	}
	return id
}

func view(t *testing.T, svc *ChatService, id string) ChatConfigView {
	t.Helper()
	v, err := svc.Settings()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range v.Configs {
		if c.ID == id {
			return c
		}
	}
	t.Fatalf("no config %s in %+v", id, v.Configs)
	return ChatConfigView{}
}

func TestChatConfigSecrets(t *testing.T) {
	core, st := newCore(t, nil)
	svc := NewChatService(core, NewBrowseService(core))
	defer svc.ServiceShutdown()

	in := ChatConfigInput{
		Config:  model.ChatConfig{Name: "Claude", Kind: model.ChatAnthropic},
		Key:     ChatKey{Value: " sk-1 "},
		Headers: []ChatPair{{Name: "X-Tenant", Value: "s3cr3t"}, {Name: "X-Team", Value: "a"}},
	}
	id, err := svc.SaveConfig(in)
	if err != nil {
		t.Fatal(err)
	}
	v := view(t, svc, id)
	if !v.HasKey || !v.Ready || fmt.Sprint(v.Headers) != "[X-Team X-Tenant]" {
		t.Fatalf("view %+v", v)
	}
	if key, _ := st.GetSecret(v.KeyRef); string(key) != "sk-1" {
		t.Fatalf("stored key %q", key)
	}
	if b, _ := os.ReadFile(filepath.Join(st.Dir(), "config.json")); strings.Contains(string(b), "s3cr3t") || strings.Contains(string(b), "sk-1") {
		t.Error("secrets must not be in config.json")
	}
	if all, _ := svc.Settings(); all.Active != id {
		t.Errorf("the first service set up should answer, got %q", all.Active)
	}

	// what is not touched is kept, whatever ref the frontend sends back
	in = ChatConfigInput{Config: v.ChatConfig, Headers: []ChatPair{{Name: "X-Tenant", Keep: true}}}
	in.Config.KeyRef = "forged"
	if _, err := svc.SaveConfig(in); err != nil {
		t.Fatal(err)
	}
	cfg, _ := core.load()
	_, stored := storedConfig(&cfg.Chat, id)
	ep, err := svc.endpoint(&cfg.Chat, stored, nil)
	if err != nil || ep.Key != "sk-1" || len(ep.Headers) != 1 || ep.Headers["X-Tenant"] != "s3cr3t" {
		t.Fatalf("endpoint %+v, %v", ep, err)
	}
	if n := secretCount(t, st); n != 2 {
		t.Errorf("the replaced headers should be deleted: %d secrets", n)
	}
	in.Config, in.Key, in.Headers = stored, ChatKey{Remove: true}, nil
	if _, err := svc.SaveConfig(in); err != nil {
		t.Fatal(err)
	}
	if v := view(t, svc, id); v.HasKey || v.Ready || secretCount(t, st) != 0 {
		t.Errorf("the secrets should be gone: %+v", v)
	}

	for name, bad := range map[string]ChatConfigInput{
		"base URL":     {Config: model.ChatConfig{Name: "x", Kind: model.ChatOpenAI, BaseURL: "file:///etc/passwd"}},
		"proxy":        {Config: model.ChatConfig{Name: "x", Kind: model.ChatOpenAI, ProxyURL: "ftp://x"}},
		"name taken":   {Config: model.ChatConfig{Name: "Claude", Kind: model.ChatOpenAI}},
		"kind":         {Config: model.ChatConfig{Name: "x", Kind: "nope"}},
		"header":       {Config: model.ChatConfig{Name: "x", Kind: model.ChatOpenAI}, Headers: []ChatPair{{Name: "Authorization", Value: "x"}}},
		"header value": {Config: model.ChatConfig{Name: "x", Kind: model.ChatOpenAI}, Headers: []ChatPair{{Name: "X-A", Value: "a\r\nB: c"}}},
		"variable":     {Config: model.ChatConfig{Kind: "opencode"}, Env: []ChatPair{{Name: "OPENCODE_CONFIG_CONTENT", Value: "{}"}}},
		"path":         {Config: model.ChatConfig{Kind: "codex", Path: "/nowhere/codex"}},
		"unknown ID":   {Config: model.ChatConfig{ID: "gone", Name: "x", Kind: model.ChatOpenAI}},
	} {
		if _, err := svc.SaveConfig(bad); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	if err := svc.DeleteConfig(id); err != nil {
		t.Fatal(err)
	}
	if v, _ := svc.Settings(); v.Active == id {
		t.Error("a deleted service must not stay active")
	}
}

func TestChatSettings(t *testing.T) {
	core, _ := newCore(t, nil)
	svc := NewChatService(core, NewBrowseService(core))
	defer svc.ServiceShutdown()
	useAPI(t, svc, "http://127.0.0.1:1")
	zero, many := 0, 11
	in := model.ChatSettings{SystemPrompt: " answer in rhyme ", MaxSteps: 7, MaxRetries: &zero, Templates: []model.ChatTemplate{{Name: " SRE ", Content: "be calm"}}}
	if err := svc.SaveSettings(in); err != nil {
		t.Fatal(err)
	}
	v, err := svc.Settings()
	if err != nil || v.Settings.SystemPrompt != "answer in rhyme" || len(v.Settings.Templates) != 1 || v.Settings.Templates[0].ID == "" || v.Settings.Templates[0].Name != "SRE" {
		t.Fatalf("settings %+v, %v", v.Settings, err)
	}
	if v.Active == "" || len(v.Configs) != len(chat.Agents)+1 {
		t.Errorf("the configs must stay: %+v", v.Configs)
	}
	if err := svc.SaveSettings(model.ChatSettings{SystemPrompt: defaultChatPrompt + "\n"}); err != nil {
		t.Fatal(err)
	}
	if v, _ := svc.Settings(); v.Settings.SystemPrompt != "" {
		t.Errorf("the built-in prompt should not be stored: %q", v.Settings.SystemPrompt)
	}
	for name, bad := range map[string]model.ChatSettings{
		"steps":      {MaxSteps: 3},
		"retries":    {MaxRetries: &many},
		"template":   {Templates: []model.ChatTemplate{{Name: "x"}}},
		"connection": {AllowedConnections: []string{"nope"}},
	} {
		if err := svc.SaveSettings(bad); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

// The chat has its own permissions: theseus-mcp's do not apply, writes are never
// offered, and the model only hears of connections exposed to the chat.
func TestChatPermissions(t *testing.T) {
	var mu sync.Mutex
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet { // the context window
			return
		}
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(b))
		n := len(bodies)
		mu.Unlock()
		if n == 1 {
			io.WriteString(w, `data: {"choices":[{"delta":{"tool_calls":[`+
				`{"index":0,"id":"a","function":{"name":"theseus_list_connections","arguments":"{}"}},`+
				`{"index":1,"id":"b","function":{"name":"theseus_get","arguments":"{\"connection\":\"mcponly\",\"resource\":\"pods\"}"}},`+
				`{"index":2,"id":"c","function":{"name":"theseus_delete","arguments":"{\"connection\":\"chatonly\",\"resource\":\"pods\",\"name\":\"x\"}"}}`+
				`]},"finish_reason":"tool_calls"}]}`+"\n\ndata: [DONE]\n\n")
			return
		}
		io.WriteString(w, `data: {"choices":[{"delta":{"content":"done"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()

	results := map[string]ChatEvent{} // by tool
	tools := map[string]string{}      // tool by call
	text := ""
	core, _ := newCore(t, func(o *Options) {
		o.Emit = func(name string, data any) {
			e, ok := data.(ChatEvent)
			if name != EventChat || !ok || e.Chat != "chat-1" {
				return
			}
			mu.Lock()
			defer mu.Unlock()
			switch e.Type {
			case ChatToolCall:
				tools[e.Call] = e.Tool
			case ChatToolResult:
				results[tools[e.Call]] = e
			case ChatText:
				text += e.Text
			}
		}
	})
	conns := NewConnectionService(core)
	ids := map[string]string{}
	for _, name := range []string{"chatonly", "mcponly"} {
		id, err := conns.Save(SaveInput{Connection: direct(name, model.AuthToken), Token: "t"})
		if err != nil {
			t.Fatal(err)
		}
		ids[name] = id
	}
	if err := NewMCPService(core).SaveSettings(model.MCPPolicy{Mode: model.MCPReadWrite, AllowedTools: policy.AllTools, AllowedConnections: []string{ids["mcponly"]}}); err != nil {
		t.Fatal(err)
	}
	svc := NewChatService(core, NewBrowseService(core))
	defer svc.ServiceShutdown()
	useAPI(t, svc, srv.URL)
	if err := svc.SaveSettings(model.ChatSettings{AllowedConnections: []string{ids["chatonly"]}}); err != nil {
		t.Fatal(err)
	}

	sendWait(t, svc, ChatMessage{Chat: "chat-1", ConnID: ids["mcponly"], Text: "hi"})
	if text != "done" {
		t.Errorf("answer %q", text)
	}
	if r := results["theseus_list_connections"]; r.Error || !strings.Contains(r.Text, "chatonly") || strings.Contains(r.Text, "mcponly") {
		t.Errorf("connections: %+v", r)
	}
	if r := results["theseus_get"]; !r.Error || !strings.Contains(r.Text, "not exposed to the AI chat") {
		t.Errorf("a connection exposed only to MCP must be refused: %+v", r)
	}
	if r := results["theseus_delete"]; !r.Error {
		t.Errorf("there must be no write tool: %+v", r)
	}
	var first struct {
		Tools []struct {
			Function struct{ Name string }
		}
	}
	if err := json.Unmarshal([]byte(bodies[0]), &first); err != nil {
		t.Fatal(err)
	}
	if len(first.Tools) != len(policy.DefaultTools)+len(skillTools) {
		t.Errorf("want the %d read tools, got %d", len(policy.DefaultTools), len(first.Tools))
	}
	if strings.Contains(bodies[0], "mcponly") {
		t.Error("the selected connection is not exposed, so its name must not be sent")
	}
	sendWait(t, svc, ChatMessage{Chat: "chat-1", ConnID: ids["chatonly"], Text: "again"})
	if !strings.Contains(bodies[2], "selected connection: chatonly") {
		t.Error("the exposed selected connection should be sent")
	}

	// deleting a connection removes it from the chat's permissions too
	if err := conns.Delete(ids["chatonly"]); err != nil {
		t.Fatal(err)
	}
	var cfg *store.Config
	if cfg, _ = core.load(); len(cfg.Chat.AllowedConnections) != 0 {
		t.Errorf("still allowed: %v", cfg.Chat.AllowedConnections)
	}
}

// The endpoint agent CLIs use is only for who has the token.
func TestChatToolsServe(t *testing.T) {
	core, _ := newCore(t, nil)
	svc := NewChatService(core, NewBrowseService(core))
	defer svc.ServiceShutdown()
	plan, err := svc.plan.MCPServer("t")
	if err != nil {
		t.Fatal(err)
	}
	srv, err := svc.execute.MCPServer("t")
	if err != nil {
		t.Fatal(err)
	}
	tools, err := newChatTools(plan, "t", func(ChatEvent) {})
	if err != nil {
		t.Fatal(err)
	}
	defer tools.close()
	if err := tools.connect(srv); err != nil {
		t.Fatal(err)
	}
	url, token, err := tools.serve()
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		auth string
		want int
	}{{"", 401}, {"Bearer x", 401}, {"Bearer " + token, 200}} {
		req, _ := http.NewRequest("POST", url, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		if tt.auth != "" {
			req.Header.Set("Authorization", tt.auth)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != tt.want {
			t.Errorf("%q: %d, want %d", tt.auth, resp.StatusCode, tt.want)
		}
	}
}

// Chats answer at the same time, each with its own events, up to a limit.
func TestConcurrentChats(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			return
		}
		<-release
		io.WriteString(w, `data: {"choices":[{"delta":{"content":"done"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()
	var mu sync.Mutex
	seqs := map[string]int{}
	core, _ := newCore(t, func(o *Options) {
		o.Emit = func(_ string, data any) {
			if e, ok := data.(ChatEvent); ok {
				mu.Lock()
				defer mu.Unlock()
				if e.Seq != seqs[e.Chat]+1 {
					t.Errorf("%s: event %d after %d", e.Chat, e.Seq, seqs[e.Chat])
				}
				seqs[e.Chat] = e.Seq
			}
		}
	})
	svc := NewChatService(core, NewBrowseService(core))
	defer svc.ServiceShutdown()
	useAPI(t, svc, srv.URL)
	for i := range maxRunningChats {
		if err := svc.Send(ChatMessage{Chat: fmt.Sprint("c", i), Text: "hi"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := svc.Send(ChatMessage{Chat: "more", Text: "hi"}); err == nil {
		t.Error("want a limit")
	}
	list, err := svc.History()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range list {
		if c.Status != ChatRunning {
			t.Errorf("%+v should be running", c)
		}
	}
	close(release)
	for i := range maxRunningChats {
		if it := waitAnswer(svc, fmt.Sprint("c", i)); len(it.Parts) != 1 || it.Parts[0].Text != "done" || it.Running {
			t.Errorf("answer %+v", it)
		}
	}
	// many more chats do not pile up in memory, and an old one can go on
	for i := range maxIdleChats + 3 {
		sendWait(t, svc, ChatMessage{Chat: fmt.Sprint("d", i), Text: "hi"})
	}
	if n := len(svc.chats); n > maxIdleChats {
		t.Errorf("%d chats in memory", n)
	}
	sendWait(t, svc, ChatMessage{Chat: "c0", Text: "again"})
	if rec, err := svc.Open("c0"); err != nil || len(rec.Items) != 4 {
		t.Errorf("%+v %v", rec, err)
	}
}

func TestAttachments(t *testing.T) {
	png := base64.StdEncoding.EncodeToString([]byte("pixels"))
	srv, bodies := answering(t, "ok")
	core, _ := newCore(t, nil)
	svc := NewChatService(core, NewBrowseService(core))
	defer svc.ServiceShutdown()
	useAPI(t, svc, srv.URL)
	sendWait(t, svc, ChatMessage{Chat: "a", Attachments: []ChatAttachment{{Name: "pod.yaml", Data: "kind: Pod"}, {Name: "shot.png", MediaType: "image/png", Data: png}}})
	if b := bodies()[0]; !strings.Contains(b, "kind: Pod") || !strings.Contains(b, "data:image/png;base64,"+png) {
		t.Errorf("request %s", b)
	}
	if rec, _ := svc.Open("a"); rec.Title != "pod.yaml" || len(rec.Items[0].Attachments) != 2 {
		t.Errorf("record %+v", rec)
	}
	big := base64.StdEncoding.EncodeToString(make([]byte, maxChatImageBytes+10))
	img := ChatAttachment{Name: "x", MediaType: "image/png", Data: png}
	for name, bad := range map[string][]ChatAttachment{
		"binary":     {{Name: "x", Data: "\xff\xfe"}},
		"type":       {{Name: "x", MediaType: "image/svg+xml", Data: png}},
		"large":      {{Name: "x", MediaType: "image/png", Data: big}},
		"too many":   {img, img, img, img, img},
		"large text": {{Name: "x", Data: strings.Repeat("x", maxChatTextBytes+1)}},
	} {
		if err := svc.Send(ChatMessage{Chat: "b", Attachments: bad}); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

func TestSkillsAndTemplates(t *testing.T) {
	home := t.TempDir()
	write := func(path, text string) {
		t.Helper()
		path = filepath.Join(home, path)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(".agents/skills/oom/SKILL.md", "---\nname: oom-helper\ndescription: Finds out why\n  a pod was killed\n---\nRead steps.md")
	write(".agents/skills/oom/steps.md", "look at limits")
	write(".agents/skills/broken/SKILL.md", "no front matter")
	write("mine/oom/SKILL.md", "---\ndescription: My own\n---\nx")
	write("secret.txt", "outside")
	if err := os.Symlink(filepath.Join(home, "secret.txt"), filepath.Join(home, ".agents/skills/oom/link.txt")); err != nil {
		t.Fatal(err)
	}

	var step atomic.Int32
	var mu sync.Mutex
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			return
		}
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(b))
		mu.Unlock()
		if step.Add(1) == 1 {
			call := func(i int, name, args string) string {
				q, _ := json.Marshal(args)
				return fmt.Sprintf(`{"index":%d,"id":"c%d","function":{"name":%q,"arguments":%s}}`, i, i, name, q)
			}
			io.WriteString(w, `data: {"choices":[{"delta":{"tool_calls":[`+strings.Join([]string{
				call(0, "use_skill", `{"skill":"oom"}`),
				call(1, "read_skill_file", `{"skill":"oom","path":"steps.md"}`),
				call(2, "read_skill_file", `{"skill":"oom","path":"../../../secret.txt"}`),
				call(3, "read_skill_file", `{"skill":"oom","path":"link.txt"}`),
			}, ",")+`]},"finish_reason":"tool_calls"}]}`+"\n\ndata: [DONE]\n\n")
			return
		}
		io.WriteString(w, `data: {"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()
	core, _ := newCore(t, func(o *Options) { o.Home = home })
	svc := NewChatService(core, NewBrowseService(core))
	defer svc.ServiceShutdown()
	useAPI(t, svc, srv.URL)
	if err := svc.SaveSettings(model.ChatSettings{SkillsDir: "~/mine", Templates: []model.ChatTemplate{{ID: "t1", Name: "Calm", Content: "stay calm"}}}); err != nil {
		t.Fatal(err)
	}
	list, err := svc.Skills()
	if err != nil || len(list) != 2 || list[0].ID != "custom:oom" || list[0].Name != "oom" || list[1].Name != "oom-helper" || list[1].Description != "Finds out why a pod was killed" {
		t.Fatalf("skills %+v, %v", list, err)
	}

	sendWait(t, svc, ChatMessage{Chat: "a", Text: "hi", Skills: []string{"oom"}, Templates: []string{"t1"}})
	if !strings.Contains(bodies[0], "oom-helper") || strings.Contains(bodies[0], "My own") || !strings.Contains(bodies[0], "stay calm") {
		t.Errorf("only the picked skill should be offered: %s", bodies[0])
	}
	if b := bodies[1]; !strings.Contains(b, "Read steps.md") || !strings.Contains(b, "look at limits") || strings.Contains(b, "outside") {
		t.Errorf("skill files: %s", b)
	}
	sendWait(t, svc, ChatMessage{Chat: "a", Text: "more", Skills: []string{"oom"}, Templates: []string{"t1"}})
	if n := strings.Count(bodies[2], "stay calm"); n != 1 {
		t.Errorf("the rules were sent %d times", n)
	}
	sendWait(t, svc, ChatMessage{Chat: "a", Text: "plain"})
	if !strings.Contains(bodies[3], "do not apply any more") {
		t.Error("the model should hear that the rules were taken off")
	}
}

func TestChatConnectionTest(t *testing.T) {
	srv, _ := answering(t, "ok")
	core, st := newCore(t, nil)
	svc := NewChatService(core, NewBrowseService(core))
	defer svc.ServiceShutdown()
	in := ChatConfigInput{Config: model.ChatConfig{Kind: model.ChatOpenAI, BaseURL: srv.URL, Model: "m"}, Key: ChatKey{Value: "draft"}}
	res, err := svc.TestConfig(t.Context(), in)
	if err != nil || !res.OK || res.Text != "ok" {
		t.Errorf("%+v %v", res, err)
	}
	if secretCount(t, st) != 0 {
		t.Error("testing must not save the key")
	}
	in.Config.BaseURL = "http://127.0.0.1:1"
	if res, err := svc.TestConfig(t.Context(), in); err != nil || res.OK || res.Text == "" {
		t.Errorf("%+v %v", res, err)
	}
}

// What a tool returns after the answer was stopped must not get in the way of
// the event that ends it.
func TestLateToolResult(t *testing.T) {
	var got []ChatEvent
	core, _ := newCore(t, func(o *Options) { o.Emit = func(_ string, data any) { got = append(got, data.(ChatEvent)) } })
	svc := NewChatService(core, NewBrowseService(core))
	defer svc.ServiceShutdown()
	cur := &chatSession{id: "a", log: &transcript{rec: ChatRecord{ID: "a"}}}
	cur.log.start(model.ChatConfig{}, &store.Config{}, ChatMessage{Text: "x"})
	svc.report(cur, ChatEvent{Type: ChatToolCall, Call: "1", Tool: "theseus_get"})
	end := ChatEvent{Type: ChatStopped}
	if err := svc.finish(cur, &end); err != nil {
		t.Fatal(err)
	}
	svc.report(cur, ChatEvent{Type: ChatToolResult, Call: "1", Text: "late"})
	if len(got) != 1 || end.Seq != 2 || cur.log.rec.Seq != 2 {
		t.Errorf("events %+v, end %+v", got, end)
	}
}

// Chats that could not be saved are kept in memory: it is the only copy.
func TestUnsavedChatsStay(t *testing.T) {
	srv, _ := answering(t, "ok")
	core, st := newCore(t, nil)
	svc := NewChatService(core, NewBrowseService(core))
	defer svc.ServiceShutdown()
	useAPI(t, svc, srv.URL)
	if err := os.Mkdir(filepath.Join(st.Dir(), "chats"), 0o500); err != nil { // not writable, so saving fails
		t.Fatal(err)
	}
	for i := range maxIdleChats + 2 {
		id := fmt.Sprint("c", i)
		if err := svc.Send(ChatMessage{Chat: id, Text: "hi"}); err != nil {
			t.Fatal(err)
		}
		waitAnswer(svc, id)
	}
	if rec, err := svc.Open("c0"); err != nil || len(rec.Items) != 2 {
		t.Errorf("the first chat is lost: %+v, %v", rec, err)
	}
}
