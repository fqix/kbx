//go:build !windows

package chat

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// fakeAgent installs a shell script as an agent; it records its arguments,
// stdin and token in files next to it before running body.
func fakeAgent(t *testing.T, id, body string) (*AgentConversation, string) {
	t.Helper()
	dir := t.TempDir()
	script := "#!/bin/sh\nd='" + dir + "'\nprintf '%s\\n' \"$@\" > $d/args\ncat > $d/stdin\nenv > $d/env\npwd > $d/cwd\n" + body
	bin := filepath.Join(dir, id)
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	c, err := NewAgent(AgentOptions{ID: id, Bin: bin, Home: dir, System: "be \"brief\"\nplease", ToolsURL: "http://127.0.0.1:1/mcp", Token: "s3cr3t-value"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c, dir
}

func read(t *testing.T, dir, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestAgents(t *testing.T) {
	tests := []struct {
		id, output, text string
		reasoning        string
		images           string   // how images are passed on; empty: refused
		args             []string // what keeps the agent to Theseus's tools and leaves no session
	}{
		{
			id: "claude",
			output: `{"type":"system","subtype":"init","session_id":"s-1"}
{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"thinking_delta","thinking":"hm"}}}
{"type":"stream_event","event":{"type":"content_block_start","content_block":{"type":"text"}}}
{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"Look"}}}
{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"ing."}}}
{"type":"stream_event","event":{"type":"content_block_start","content_block":{"type":"text"}}}
{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"Done."}}}
{"type":"result","subtype":"success","is_error":false,"result":"Done.","usage":{"input_tokens":1,"cache_read_input_tokens":4,"cache_creation_input_tokens":2,"output_tokens":3}}`,
			text: "Looking.\n\nDone.", reasoning: "hm", images: `"data":"QUJD"`,
			args: []string{"--restricted\n", "--tools=\n", "--strict-mcp-config\n", "--permission-mode\ndontAsk\n", "--no-session-persistence\n", "--effort\nhigh\n"},
		},
		{
			id: "codex",
			output: `Reading prompt from stdin...
{"type":"thread.started","thread_id":"s-1"}
{"type":"item.completed","item":{"type":"reasoning","text":"hm"}}
{"type":"item.completed","item":{"type":"agent_message","text":"Looking."}}
{"type":"item.completed","item":{"type":"agent_message","text":"Done."}}
{"type":"turn.completed","usage":{"input_tokens":7,"cached_input_tokens":4,"output_tokens":3}}`,
			text: "Looking.\n\nDone.", reasoning: "hm\n", images: "--image=",
			args: []string{"--ignore-user-config\n", "--ephemeral\n", `sandbox_mode="read-only"`, "features.shell_tool=false\n", `web_search="disabled"`, `developer_instructions="be \"brief\"\nplease"`, `model_reasoning_effort="high"`},
		},
		{
			id: "agy",
			output: `{"event":"init","conversation_id":"s-1","init":{}}
{"event":"step_update","step_update":{"step_type":"user_input"}}
{"event":"step_update","step_update":{"step_type":"agent_response","text_delta":"Look"}}
{"event":"step_update","step_update":{"step_type":"agent_response","text_delta":"ing."}}
{"event":"result","result":{"conversation_id":"s-1","status":"SUCCESS","usage":{"input_tokens":7,"output_tokens":3}}}`,
			text: "Looking.", args: []string{"--settings\n", "--effort\nhigh\n"},
		},
		{
			id: "opencode",
			output: `{"type":"step_start","sessionID":"s-1","part":{}}
{"type":"reasoning","part":{"text":"hm"}}
{"type":"text","part":{"text":"Looking."}}
{"type":"step_finish","part":{"tokens":{"input":2,"output":1,"reasoning":1,"cache":{"read":1,"write":0}}}}
{"type":"text","part":{"text":"Done."}}
{"type":"step_finish","part":{"tokens":{"input":4,"output":1,"reasoning":0,"cache":{"read":0,"write":0}}}}`,
			text: "Looking.\n\nDone.", reasoning: "hm\n", images: "--file=", args: []string{"--pure\n", "--agent\ntheseus\n", "--variant\nhigh\n"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.id, func(t *testing.T) {
			c, dir := fakeAgent(t, tt.id, "cat <<'EOF'\n"+tt.output+"\nEOF\n")
			var got, reasoning strings.Builder
			var usage Usage
			h := Handler{OnText: func(s string) { got.WriteString(s) }, OnReasoning: func(s string) { reasoning.WriteString(s) }, OnUsage: func(u Usage) { usage = u }}
			ep := Endpoint{Model: "m-1", Effort: "high", Env: []string{"MY_PROXY=p", "OPENCODE_CONFIG_CONTENT={}", "THESEUS_CHAT_TOKEN=mine"}}
			if err := c.Send(context.Background(), ep, Message{Text: "/why?"}, h); err != nil {
				t.Fatal(err)
			}
			if got.String() != tt.text || reasoning.String() != tt.reasoning {
				t.Errorf("text %q, reasoning %q", got.String(), reasoning.String())
			}
			if usage != (Usage{Input: 7, Output: 3}) {
				t.Errorf("usage %+v", usage)
			}
			args := read(t, dir, "args")
			for _, want := range append(tt.args, "m-1\n") {
				if !strings.Contains(args, want) {
					t.Errorf("arguments lack %q:\n%s", want, args)
				}
			}
			if strings.Contains(args, "s3cr3t-value") {
				t.Errorf("the token is visible in the process list:\n%s", args)
			}
			if !strings.Contains(read(t, dir, "stdin"), "/why?") {
				t.Error("the message should arrive on stdin")
			}
			env := read(t, dir, "env")
			if !strings.Contains(env, "MY_PROXY=p") {
				t.Error("the user's variables should be set")
			}
			if tt.id == "opencode" && strings.Contains(env, "OPENCODE_CONFIG_CONTENT={}\n") || tt.id == "codex" && strings.Contains(env, "THESEUS_CHAT_TOKEN=mine") {
				t.Error("the user's variables must not replace the limits")
			}
			if cwd := strings.TrimSpace(read(t, dir, "cwd")); cwd != c.dir {
				t.Errorf("ran in %s, want %s", cwd, c.dir)
			}

			err := c.Send(context.Background(), ep, Message{Text: "see", Images: []Image{{MediaType: "image/png", Data: "QUJD"}}}, h)
			if tt.images == "" {
				if err == nil || !strings.Contains(err.Error(), "images") {
					t.Errorf("images should be refused: %v", err)
				}
			} else if err != nil || !strings.Contains(read(t, dir, "args")+read(t, dir, "stdin"), tt.images) {
				t.Errorf("images: %v", err)
			}
			if left, _ := filepath.Glob(filepath.Join(c.dir, "image-*")); len(left) != 0 {
				t.Errorf("images are left behind: %v", left)
			}
			c.Close()
			if _, err := os.Stat(c.dir); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the working directory should be gone: %v", err)
			}
		})
	}
}

// Rules the agents read from files or the environment.
func TestAgentLockdown(t *testing.T) {
	c, _ := fakeAgent(t, "agy", "")
	var settings struct {
		ToolPermission, AgentMode string
		Permissions               struct{ Allow, Deny []string }
	}
	if err := json.Unmarshal([]byte(read(t, c.dir, agySettingsFile)), &settings); err != nil {
		t.Fatal(err)
	}
	if settings.ToolPermission != "request-review" || settings.AgentMode != "accept-edits" ||
		strings.Join(settings.Permissions.Allow, " ") != "mcp(theseus/*)" || !strings.Contains(strings.Join(settings.Permissions.Deny, " "), "command(*)") {
		t.Errorf("agy settings: %+v", settings)
	}
	for _, f := range []string{agySettingsFile, ".agents/mcp_config.json"} {
		if fi, err := os.Stat(filepath.Join(c.dir, f)); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v %v", f, fi.Mode(), err)
		}
	}

	inv, err := opencodeCLI{}.command(AgentOptions{Token: "tok"}, "", Endpoint{}, Message{Text: "hi"}, nil)
	if err != nil || !strings.Contains(strings.Join(inv.env, "\n"), `"permission":{"*":"deny","theseus_*":"allow"}`) || inv.env[0] != "OPENCODE_DB=:memory:" {
		t.Errorf("opencode: %v %v", inv.env, err)
	}
}

func TestAgentErrors(t *testing.T) {
	tests := []struct{ name, id, body, want string }{
		{"reported", "claude", `echo '{"type":"result","is_error":true,"result":"Not logged in"}'; exit 1`, "Not logged in"},
		{"turn failed", "codex", `echo '{"type":"turn.failed","error":{"message":"quota"}}'; exit 1`, "quota"},
		{"not signed in", "agy", `echo '{"event":"result","result":{"status":"ERROR","error":"authentication required"}}'`, "authentication required"},
		{"opencode", "opencode", `echo '{"type":"error","error":{"name":"X","data":{"message":"no model"}}}'`, "no model"},
		{"crash", "codex", `echo boom >&2; exit 3`, "boom"},
		{"no answer", "agy", `echo 'tool denied' >&2; echo '{"event":"result","result":{"status":"SUCCESS"}}'`, "without an answer: tool denied"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := fakeAgent(t, tt.id, tt.body)
			err := c.Send(context.Background(), Endpoint{}, Message{Text: "hi"}, Handler{OnText: func(string) {}})
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("want %q, got %v", tt.want, err)
			}
		})
	}
}

// Stopping must also end what the agent started: npm installs are scripts that
// run the real program.
func TestAgentStop(t *testing.T) {
	c, dir := fakeAgent(t, "codex", "sleep 60 &\necho $! > $d/child\nwait\n")
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for {
			if b, _ := os.ReadFile(filepath.Join(dir, "child")); strings.HasSuffix(string(b), "\n") {
				cancel()
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	if err := c.Send(ctx, Endpoint{}, Message{Text: "hi"}, Handler{OnText: func(string) {}}); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(read(t, dir, "child")))
	for range 200 {
		if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Errorf("process %d still runs", pid)
}

// A program the agent started may ignore being asked to end.
func TestAgentStopsStubbornChild(t *testing.T) {
	c, dir := fakeAgent(t, "claude", "(trap '' TERM; echo up > $d/up; sleep 60) &\nwait\n")
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for {
			if _, err := os.Stat(filepath.Join(dir, "up")); err == nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		cancel()
	}()
	start := time.Now()
	if err := c.Send(ctx, Endpoint{}, Message{Text: "hi"}, Handler{OnText: func(string) {}}); !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
	if d := time.Since(start); d > 20*time.Second {
		t.Errorf("stopping took %s", d)
	}
}
