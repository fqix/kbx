package chat

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/fqix/theseus/internal/remote"
)

// Agent is an AI agent's command line tool that can answer the chat with the
// user's own sign-in. Theseus starts the unmodified tool and never reads its
// credentials.
type Agent struct {
	ID   string // also the name of its executable
	Name string
}

// Agents are the supported command line tools.
var Agents = []Agent{
	{ID: "claude", Name: "Claude Code"},
	{ID: "codex", Name: "Codex"},
	{ID: "agy", Name: "Antigravity CLI"},
	{ID: "opencode", Name: "opencode"},
}

// FindAgent returns the path of an agent's executable, or "": on PATH, else
// where installers put it (a GUI app started from the Finder gets a minimal PATH).
func FindAgent(home, id string) string {
	if p, err := exec.LookPath(id); err == nil {
		return p
	}
	for _, dir := range agentDirs(home) {
		if p, err := exec.LookPath(filepath.Join(dir, id)); err == nil {
			return p
		}
	}
	return ""
}

func agentDirs(home string) []string {
	if runtime.GOOS == "windows" {
		return []string{filepath.Join(os.Getenv("APPDATA"), "npm"), filepath.Join(home, ".local", "bin"), filepath.Join(home, ".opencode", "bin"), filepath.Join(home, ".bun", "bin")}
	}
	dirs := []string{"/opt/homebrew/bin", "/usr/local/bin"}
	for _, d := range []string{".local/bin", "bin", ".opencode/bin", ".claude/local", ".bun/bin", ".volta/bin", ".npm-global/bin", ".local/share/mise/shims", ".asdf/shims"} {
		dirs = append(dirs, filepath.Join(home, d))
	}
	nvm, _ := filepath.Glob(filepath.Join(home, ".nvm/versions/node/*/bin"))
	return append(dirs, nvm...)
}

// AgentOptions configure an AgentConversation.
type AgentOptions struct {
	ID       string // of one of Agents
	Bin      string // its executable
	Home     string
	System   string
	ToolsURL string // the MCP endpoint with the chat's tools, named "theseus"
	Token    string // the bearer token it wants
}

// tokenEnv passes the tools' token to agents that read it from the environment.
const tokenEnv = "THESEUS_CHAT_TOKEN"

// toolTimeout is how long agents wait for a tool: a change waits until the
// user has confirmed it in Theseus.
const toolTimeout = time.Hour

// AgentConversation is a chat answered by an agent's command line tool. Each
// message runs it once without its interface and leaves no session behind: the
// caller puts what was said before into the message. Its built-in tools are
// switched off, so it reaches clusters only through ToolsURL, where Theseus
// enforces the limits and asks the user before a change, and cannot run
// commands or touch files.
type AgentConversation struct {
	o   AgentOptions
	cli cli
	dir string // an empty, private working directory
}

// cli is how to run one agent.
type cli interface {
	// setup writes the files the agent reads from its working directory.
	setup(o AgentOptions, dir string) error
	// command returns how to run one turn. images are files in dir.
	command(o AgentOptions, dir string, ep Endpoint, m Message, images []string) (invocation, error)
	// parse handles one JSON line of output.
	parse(line []byte, t *turn) error
}

type invocation struct {
	args  []string
	env   []string
	stdin []byte
}

// turn collects the output of one run.
type turn struct {
	h     Handler
	wrote bool // some text was sent
	usage Usage
	done  bool  // the agent reported the end of the answer
	err   error // the failure the agent reported
}

func (t *turn) text(s string) {
	if s != "" {
		t.wrote = true
		t.h.OnText(s)
	}
}

// block sends a whole text block, apart from what came before.
func (t *turn) block(s string) {
	if s != "" && t.wrote {
		s = "\n\n" + s
	}
	t.text(s)
}

// NewAgent starts a conversation with an agent. Close removes its files.
func NewAgent(o AgentOptions) (*AgentConversation, error) {
	c := &AgentConversation{o: o}
	switch o.ID {
	case "claude":
		c.cli = claudeCLI{}
	case "codex":
		c.cli = codexCLI{}
	case "agy":
		c.cli = agyCLI{}
	case "opencode":
		c.cli = opencodeCLI{}
	default:
		return nil, fmt.Errorf("unknown agent %q", o.ID)
	}
	dir, err := os.MkdirTemp("", "theseus-chat-")
	if err != nil {
		return nil, fmt.Errorf("create the agent's working directory: %w", err)
	}
	// agents compare it with resolved paths (macOS: /var is a link)
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	c.dir = dir
	if err := c.cli.setup(o, dir); err != nil {
		c.Close()
		return nil, fmt.Errorf("set up the agent: %w", err)
	}
	return c, nil
}

// Close removes the conversation's working directory.
func (c *AgentConversation) Close() { _ = os.RemoveAll(c.dir) }

// Send runs the agent for one message. Of ep only Model, Effort and Env are
// used: the agent has its own sign-in.
func (c *AgentConversation) Send(ctx context.Context, ep Endpoint, m Message, h Handler) error {
	images, err := c.writeImages(m.Images)
	defer func() {
		for _, f := range images {
			_ = os.Remove(f)
		}
	}()
	if err != nil {
		return fmt.Errorf("pass on the images: %w", err)
	}
	inv, err := c.cli.command(c.o, c.dir, ep, m, images)
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, c.o.Bin, inv.args...)
	cmd.Dir = c.dir
	// the user's variables must not replace the ones that hold the limits
	cmd.Env = slices.Concat(agentEnv(c.o.Home, c.o.Bin), []string{"PWD=" + c.dir}, ep.Env, inv.env)
	cmd.Stdin = bytes.NewReader(inv.stdin)
	var stderr tail
	cmd.Stderr = &stderr
	remote.HideWindow(cmd)
	killTree(cmd)
	cmd.WaitDelay = 3 * time.Second
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start %s: %w", c.o.ID, err)
	}
	t := &turn{h: h}
	rd := bufio.NewReader(out)
	var parseErr error
	for {
		line, rerr := rd.ReadBytes('\n')
		// notices that are not JSON are skipped
		if line = bytes.TrimSpace(line); len(line) > 0 && line[0] == '{' && parseErr == nil {
			parseErr = c.cli.parse(line, t)
		}
		if rerr != nil {
			break
		}
	}
	werr := cmd.Wait()
	h.usage(t.usage)
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case t.err != nil:
		return t.err
	case parseErr != nil:
		return fmt.Errorf("unexpected output of %s: %w", c.o.ID, parseErr)
	case werr != nil:
		return fmt.Errorf("%s failed: %s", c.o.ID, cmp.Or(stderr.String(), werr.Error()))
	case !t.done || !t.wrote:
		return fmt.Errorf("%s ended without an answer: %s", c.o.ID, cmp.Or(stderr.String(), "no output"))
	}
	return nil
}

func (c *AgentConversation) writeImages(images []Image) ([]string, error) {
	var files []string
	for i, img := range images {
		data, err := base64.StdEncoding.DecodeString(img.Data)
		if err != nil {
			return files, err
		}
		_, ext, _ := strings.Cut(img.MediaType, "/")
		f := filepath.Join(c.dir, fmt.Sprintf("image-%d.%s", i+1, filepath.Base(ext)))
		files = append(files, f)
		if err := os.WriteFile(f, data, 0o600); err != nil {
			return files, err
		}
	}
	return files, nil
}

// agentEnv is Theseus's environment with a PATH that works for npm-installed
// agents: scripts that need node from the same place.
func agentEnv(home, bin string) []string {
	path := strings.Join(append([]string{filepath.Dir(bin), os.Getenv("PATH")}, agentDirs(home)...), string(os.PathListSeparator))
	return append(os.Environ(), "PATH="+path)
}

// tail keeps the end of what is written to it.
type tail struct{ b []byte }

func (t *tail) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if n := len(t.b) - 2000; n > 0 {
		t.b = t.b[n:]
	}
	return len(p), nil
}

func (t *tail) String() string { return strings.TrimSpace(string(t.b)) }

// writePrivate writes v as JSON to a file only the user can read.
func writePrivate(path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o600)
}

func bearer(token string) map[string]string {
	return map[string]string{"Authorization": "Bearer " + token}
}

type object = map[string]any

// ---- Claude Code

type claudeCLI struct{}

const claudeMCPFile, claudePromptFile = "mcp.json", "system-prompt.txt"

func (claudeCLI) setup(o AgentOptions, dir string) error {
	if err := os.WriteFile(filepath.Join(dir, claudePromptFile), []byte(o.System), 0o600); err != nil {
		return err
	}
	return writePrivate(filepath.Join(dir, claudeMCPFile), object{"mcpServers": object{
		"theseus": object{"type": "http", "url": o.ToolsURL, "headers": bearer(o.Token)},
	}})
}

func (claudeCLI) command(_ AgentOptions, dir string, ep Endpoint, m Message, _ []string) (invocation, error) {
	inv := invocation{
		args: []string{
			"-p", "--output-format", "stream-json", "--verbose", "--include-partial-messages", "--no-session-persistence",
			"--restricted", // ignores the user's settings, hooks and CLAUDE.md, which --safe-mode does too, but that drops --mcp-config
			"--tools=",     // no built-in tools
			"--mcp-config", filepath.Join(dir, claudeMCPFile), "--strict-mcp-config",
			"--allowedTools=mcp__theseus", "--permission-mode", "dontAsk",
			"--disable-slash-commands",
			"--system-prompt-file", filepath.Join(dir, claudePromptFile),
		},
		env:   []string{fmt.Sprintf("MCP_TOOL_TIMEOUT=%d", toolTimeout.Milliseconds())},
		stdin: []byte(m.Text),
	}
	if ep.Model != "" {
		inv.args = append(inv.args, "--model", ep.Model)
	}
	if ep.Effort != "" {
		inv.args = append(inv.args, "--effort", ep.Effort)
	}
	if len(m.Images) > 0 {
		var content []object
		for _, img := range m.Images {
			content = append(content, object{"type": "image", "source": object{"type": "base64", "media_type": img.MediaType, "data": img.Data}})
		}
		line, err := json.Marshal(object{"type": "user", "message": object{"role": "user", "content": append(content, object{"type": "text", "text": m.Text})}})
		if err != nil {
			return inv, err
		}
		inv.args = append(inv.args, "--input-format", "stream-json")
		inv.stdin = append(line, '\n')
	}
	return inv, nil
}

func (claudeCLI) parse(line []byte, t *turn) error {
	var e struct {
		Type    string `json:"type"`
		IsError bool   `json:"is_error"`
		Result  string `json:"result"`
		Subtype string `json:"subtype"`
		Usage   struct {
			Input         int `json:"input_tokens"`
			CacheRead     int `json:"cache_read_input_tokens"`
			CacheCreation int `json:"cache_creation_input_tokens"`
			Output        int `json:"output_tokens"`
		} `json:"usage"`
		Event struct {
			Type  string `json:"type"`
			Block struct {
				Type string `json:"type"`
			} `json:"content_block"`
			Delta struct {
				Type     string `json:"type"`
				Text     string `json:"text"`
				Thinking string `json:"thinking"`
			} `json:"delta"`
		} `json:"event"`
	}
	if err := json.Unmarshal(line, &e); err != nil {
		return err
	}
	switch {
	case e.Type == "stream_event" && e.Event.Type == "content_block_start" && e.Event.Block.Type == "text":
		if t.wrote {
			t.text("\n\n")
		}
	case e.Type == "stream_event":
		t.text(e.Event.Delta.Text)
		t.h.reasoning(e.Event.Delta.Thinking)
	case e.Type == "result":
		t.done = true
		t.usage = Usage{Input: e.Usage.Input + e.Usage.CacheRead + e.Usage.CacheCreation, Output: e.Usage.Output}
		if e.IsError {
			t.err = errors.New(cmp.Or(e.Result, e.Subtype))
		}
	}
	return nil
}

// ---- Codex

type codexCLI struct{}

// codexOff are the features that give Codex tools of its own.
var codexOff = []string{
	"shell_tool", "unified_exec", "view_image", "image_generation", "apps", "plugins", "remote_plugin", "hooks", "goals", "sleep_tool",
	"multi_agent", "multi_agent_v2", "browser_use", "browser_use_external", "computer_use", "in_app_browser", "memories", "tool_suggest",
}

func (codexCLI) setup(AgentOptions, string) error { return nil }

func (codexCLI) command(o AgentOptions, _ string, ep Endpoint, m Message, images []string) (invocation, error) {
	// the user's config.toml may add MCP servers and permissions, so it is left out
	args := []string{"exec", "--json", "--ephemeral", "--skip-git-repo-check", "--ignore-user-config", "--ignore-rules"}
	set := func(key string, v any) error {
		b, err := json.Marshal(v) // strings and booleans are the same in TOML
		args = append(args, "-c", key+"="+string(b))
		return err
	}
	for _, s := range []struct {
		key string
		v   any
	}{
		{"sandbox_mode", "read-only"},
		{"approval_policy", "never"},
		{"web_search", "disabled"},
		{"developer_instructions", o.System},
		{"mcp_servers.theseus.url", o.ToolsURL},
		{"mcp_servers.theseus.bearer_token_env_var", tokenEnv},
		{"mcp_servers.theseus.default_tools_approval_mode", "approve"},
		{"mcp_servers.theseus.required", true},
		{"mcp_servers.theseus.tool_timeout_sec", int(toolTimeout.Seconds())},
	} {
		if err := set(s.key, s.v); err != nil {
			return invocation{}, err
		}
	}
	for _, f := range codexOff {
		if err := set("features."+f, false); err != nil {
			return invocation{}, err
		}
	}
	if ep.Effort != "" {
		if err := set("model_reasoning_effort", ep.Effort); err != nil {
			return invocation{}, err
		}
	}
	if ep.Model != "" {
		args = append(args, "-m", ep.Model)
	}
	for _, f := range images {
		args = append(args, "--image="+f)
	}
	return invocation{args: append(args, "-"), env: []string{tokenEnv + "=" + o.Token}, stdin: []byte(m.Text)}, nil
}

func (codexCLI) parse(line []byte, t *turn) error {
	var e struct {
		Type string `json:"type"`
		Item struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"item"`
		Usage struct {
			Input  int `json:"input_tokens"` // including cached ones
			Output int `json:"output_tokens"`
		} `json:"usage"`
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(line, &e); err != nil {
		return err
	}
	switch e.Type {
	case "item.completed":
		switch e.Item.Type {
		case "agent_message":
			t.block(e.Item.Text)
		case "reasoning":
			t.h.reasoning(e.Item.Text + "\n")
		}
	case "turn.completed":
		t.done = true
		t.usage = Usage{Input: e.Usage.Input, Output: e.Usage.Output}
	case "turn.failed":
		t.err = errors.New(cmp.Or(e.Error.Message, "the turn failed"))
	}
	return nil
}

// ---- Antigravity CLI

type agyCLI struct{}

const agySettingsFile = "settings.json"

func (agyCLI) setup(o AgentOptions, dir string) error {
	if err := writePrivate(filepath.Join(dir, ".agents", "mcp_config.json"), object{"mcpServers": object{
		"theseus": object{"serverUrl": o.ToolsURL, "headers": bearer(o.Token), "timeoutSeconds": int(toolTimeout.Seconds())},
	}}); err != nil {
		return err
	}
	// For this run only. These replace the user's rules; what no rule allows needs
	// an approval, which nobody can give without the interface.
	return writePrivate(filepath.Join(dir, agySettingsFile), object{
		"trustedWorkspaces": []string{dir},
		"toolPermission":    "request-review",
		// not "auto", the default, which runs commands in the sandbox without asking
		"agentMode":             "accept-edits",
		"enableTerminalSandbox": false,
		"permissions": object{
			"allow": []string{"mcp(theseus/*)"},
			"deny":  []string{"command(*)", "read_file(*)", "write_file(*)", "read_url(*)", "execute_url(*)", "download_url(*)"},
		},
	})
}

func (agyCLI) command(o AgentOptions, dir string, ep Endpoint, m Message, images []string) (invocation, error) {
	if len(images) > 0 {
		return invocation{}, errors.New("the Antigravity CLI cannot take images; remove them or pick another model service")
	}
	args := []string{"--input-format", "stream-json", "--output-format", "stream-json", "--settings", filepath.Join(dir, agySettingsFile), "--disable-slash-commands"}
	if ep.Model != "" {
		args = append(args, "--model", ep.Model)
	}
	if ep.Effort != "" {
		args = append(args, "--effort", ep.Effort)
	}
	// it has no option for a system prompt
	in, err := json.Marshal(object{"event": "user", "message": object{"content": "<instructions>\n" + o.System + "\n</instructions>\n\n" + m.Text}})
	return invocation{args: args, stdin: append(in, '\n')}, err
}

func (agyCLI) parse(line []byte, t *turn) error {
	var e struct {
		Event string `json:"event"`
		Step  struct {
			Type  string `json:"step_type"`
			Delta string `json:"text_delta"`
		} `json:"step_update"`
		Result struct {
			Status string `json:"status"`
			Error  string `json:"error"`
			Usage  struct {
				Input  int `json:"input_tokens"`
				Output int `json:"output_tokens"`
			} `json:"usage"`
		} `json:"result"`
	}
	if err := json.Unmarshal(line, &e); err != nil {
		return err
	}
	switch e.Event {
	case "step_update":
		if e.Step.Type == "agent_response" {
			t.text(e.Step.Delta)
		}
	case "result":
		t.done = true
		t.usage = Usage{Input: e.Result.Usage.Input, Output: e.Result.Usage.Output}
		if e.Result.Status != "SUCCESS" {
			t.err = errors.New(cmp.Or(e.Result.Error, e.Result.Status))
		}
	}
	return nil
}

// ---- opencode

type opencodeCLI struct{}

func (opencodeCLI) setup(AgentOptions, string) error { return nil }

func (opencodeCLI) command(o AgentOptions, _ string, ep Endpoint, m Message, images []string) (invocation, error) {
	// an agent of our own: its permissions come after the user's and the last match wins
	config, err := json.Marshal(object{
		"share": "disabled",
		"mcp":   object{"theseus": object{"type": "remote", "url": o.ToolsURL, "oauth": false, "headers": bearer(o.Token), "timeout": toolTimeout.Milliseconds()}},
		"agent": object{"theseus": object{
			"mode":       "primary",
			"prompt":     o.System,
			"permission": json.RawMessage(`{"*":"deny","theseus_*":"allow"}`),
		}},
	})
	if err != nil {
		return invocation{}, err
	}
	// --pure: no external plugins, which could add tools; a title saves a model call
	args := []string{"run", "--format", "json", "--pure", "--agent", "theseus", "--title", "Theseus chat", "--thinking"}
	if ep.Model != "" {
		args = append(args, "--model", ep.Model)
	}
	if ep.Effort != "" {
		args = append(args, "--variant", ep.Effort)
	}
	for _, f := range images {
		args = append(args, "--file="+f)
	}
	return invocation{
		args:  args,
		env:   []string{"OPENCODE_DB=:memory:", "OPENCODE_CONFIG_CONTENT=" + string(config)}, // no session is kept
		stdin: []byte(m.Text),
	}, nil
}

func (opencodeCLI) parse(line []byte, t *turn) error {
	var e struct {
		Type string `json:"type"`
		Part struct {
			Text   string `json:"text"`
			Tokens struct {
				Input     int `json:"input"`
				Output    int `json:"output"`
				Reasoning int `json:"reasoning"`
				Cache     struct {
					Read  int `json:"read"`
					Write int `json:"write"`
				} `json:"cache"`
			} `json:"tokens"`
		} `json:"part"`
		Error struct {
			Name string `json:"name"`
			Data struct {
				Message string `json:"message"`
			} `json:"data"`
		} `json:"error"`
	}
	if err := json.Unmarshal(line, &e); err != nil {
		return err
	}
	switch e.Type {
	case "text":
		t.done = true
		t.block(e.Part.Text)
	case "reasoning":
		t.h.reasoning(e.Part.Text + "\n")
	case "step_finish":
		k := e.Part.Tokens
		t.usage.Input += k.Input + k.Cache.Read + k.Cache.Write
		t.usage.Output += k.Output + k.Reasoning
	case "error":
		t.err = errors.New(cmp.Or(e.Error.Data.Message, e.Error.Name))
	}
	return nil
}
