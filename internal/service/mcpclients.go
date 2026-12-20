package service

import (
	"encoding/json"
	"strings"
	"unicode"
)

// MCPClient is an AI agent that can use theseus-mcp, with how to register it
// there for all the user's projects: a command to run, or a config file to
// edit. Theseus only shows these; the user applies them.
type MCPClient struct {
	ID      string `json:"id"`
	Name    string `json:"name"`              // empty for "other"
	Command string `json:"command,omitempty"` // a shell command
	Config  string `json:"config,omitempty"`  // JSON, when there is no command
	// ConfigPath is the file Config goes in; empty when it depends on the client.
	ConfigPath string `json:"config_path,omitempty"`
}

// mcpClients lists the clients for a theseus-mcp at path, quoted for goos's shell.
func mcpClients(path, goos string) []MCPClient {
	type server struct {
		Name    string `json:"name,omitempty"`
		Command string `json:"command"`
	}
	config := func(key string) string {
		b, _ := json.MarshalIndent(map[string]map[string]server{key: {"theseus": {Command: path}}}, "", "  ")
		return string(b)
	}
	bin := quoteArg(path, goos)
	vscode := MCPClient{ID: "vscode", Name: "VS Code"}
	if goos == "windows" { // PowerShell and cmd.exe disagree on how to quote JSON
		vscode.Config, vscode.ConfigPath = config("servers"), `%APPDATA%\Code\User\mcp.json`
	} else {
		entry, _ := json.Marshal(server{Name: "theseus", Command: path})
		vscode.Command = "code --add-mcp " + quoteArg(string(entry), goos)
	}
	return []MCPClient{
		{ID: "claude-code", Name: "Claude Code", Command: "claude mcp add --scope user theseus -- " + bin},
		{ID: "codex", Name: "Codex", Command: "codex mcp add theseus -- " + bin},
		{ID: "cursor", Name: "Cursor", Config: config("mcpServers"), ConfigPath: "~/.cursor/mcp.json"},
		vscode,
		{ID: "copilot-cli", Name: "GitHub Copilot CLI", Command: "copilot mcp add theseus -- " + bin},
		{ID: "gemini-cli", Name: "Gemini CLI", Command: "gemini mcp add --scope user theseus " + bin},
		// opencode 1.x writes its global config and refuses the --global that v2 needs for that
		{ID: "opencode", Name: "opencode", Command: "opencode mcp add theseus -- " + bin},
		{ID: "qwen-code", Name: "Qwen Code", Command: "qwen mcp add --scope user theseus " + bin},
		{ID: "other", Config: config("mcpServers")},
	}
}

// quoteArg quotes s for the user's shell unless it is made of safe characters
// only: for POSIX shells, or on Windows (where paths hold no quotes) for both
// cmd.exe and PowerShell.
func quoteArg(s, goos string) string {
	safe := "/._-"
	if goos == "windows" {
		safe += `\:`
	}
	if strings.IndexFunc(s, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune(safe, r)
	}) < 0 {
		return s
	}
	if goos == "windows" {
		return `"` + s + `"`
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
