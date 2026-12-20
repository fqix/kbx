package chat

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"

	"github.com/fqix/theseus/internal/model"
	"github.com/fqix/theseus/internal/remote"
)

// Model is a model the user can pick.
type Model struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"` // for display, when it differs from ID

	window int // context window in tokens, when the service says
}

const modelsTimeout = 30 * time.Second

// Models lists the models of a model service's API.
func Models(ctx context.Context, kind string, ep Endpoint) ([]Model, error) {
	ctx, cancel := context.WithTimeout(ctx, modelsTimeout)
	defer cancel()
	if kind == model.ChatOpenAI {
		return openAIModels(ctx, ep)
	}
	if ep.Key == "" {
		return nil, errNoAnthropicKey
	}
	client := anthropicClient(ep)
	var out []Model
	pages := client.Models.ListAutoPaging(ctx, anthropic.ModelListParams{})
	for pages.Next() {
		m := pages.Current()
		out = append(out, Model{ID: m.ID, Name: m.DisplayName, window: int(m.MaxInputTokens)})
	}
	return out, pages.Err()
}

// lookupWindow asks the service for a model's context window; 0 when it does not say.
func lookupWindow(ctx context.Context, kind string, ep Endpoint) int {
	if kind == model.ChatAnthropic {
		if ep.Key == "" {
			return 0
		}
		client := anthropicClient(ep)
		m, err := client.Models.Get(ctx, cmp.Or(ep.Model, DefaultAnthropicModel), anthropic.ModelGetParams{})
		if err != nil {
			return 0
		}
		return int(m.MaxInputTokens)
	}
	models, err := openAIModels(ctx, ep)
	if err != nil {
		return 0
	}
	for _, m := range models {
		if m.ID == ep.Model {
			return m.window
		}
	}
	return 0
}

func openAIModels(ctx context.Context, ep Endpoint) ([]Model, error) {
	resp, err := openAIRequest(ctx, ep, http.MethodGet, "/models", nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	var list struct {
		Data []struct {
			ID            string `json:"id"`
			MaxModelLen   int    `json:"max_model_len"`  // vLLM, SGLang
			ContextLength int    `json:"context_length"` // OpenRouter
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		return nil, fmt.Errorf("the model service sent an invalid model list: %w", err)
	}
	var out []Model
	for _, m := range list.Data {
		out = append(out, Model{ID: m.ID, window: cmp.Or(m.MaxModelLen, m.ContextLength)})
	}
	slices.SortFunc(out, func(a, b Model) int { return cmp.Compare(a.ID, b.ID) })
	return out, nil
}

// AgentModels lists the models an agent CLI offers with the user's sign-in.
func AgentModels(ctx context.Context, home, id, bin string, env []string) ([]Model, error) {
	ctx, cancel := context.WithTimeout(ctx, modelsTimeout)
	defer cancel()
	switch id {
	case "claude": // it has no command for this; these aliases follow the latest model of each kind
		return []Model{{ID: "opus"}, {ID: "sonnet"}, {ID: "haiku"}, {ID: "fable"}}, nil
	case "codex":
		out, err := agentOutput(ctx, home, bin, env, "debug", "models")
		if err != nil {
			return nil, err
		}
		return parseCodexModels(out)
	case "agy", "opencode":
		out, err := agentOutput(ctx, home, bin, env, "models")
		if err != nil {
			return nil, err
		}
		return parseModelLines(out), nil
	}
	return nil, fmt.Errorf("unknown agent %q", id)
}

func agentOutput(ctx context.Context, home, bin string, env []string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = append(agentEnv(home, bin), env...)
	var stderr tail
	cmd.Stderr = &stderr
	remote.HideWindow(cmd)
	killTree(cmd)
	cmd.WaitDelay = 3 * time.Second
	out, err := cmd.Output()
	if err != nil {
		return nil, errors.New(cmp.Or(stderr.String(), strings.TrimSpace(string(out)), err.Error()))
	}
	return out, nil
}

func parseCodexModels(out []byte) ([]Model, error) {
	var catalog struct {
		Models []struct {
			Slug       string `json:"slug"`
			Name       string `json:"display_name"`
			Visibility string `json:"visibility"`
		} `json:"models"`
	}
	if err := json.Unmarshal(out, &catalog); err != nil {
		return nil, fmt.Errorf("unexpected model list of codex: %w", err)
	}
	var models []Model
	for _, m := range catalog.Models {
		if m.Visibility == "list" {
			models = append(models, Model{ID: m.Slug, Name: m.Name})
		}
	}
	return models, nil
}

// parseModelLines reads one model a line: its ID, then maybe its name.
func parseModelLines(out []byte) []Model {
	var models []Model
	for line := range strings.Lines(string(out)) {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasSuffix(line, "...") { // "Fetching available models..."
			continue
		}
		id := strings.Fields(line)[0] // agy separates them with a tab
		models = append(models, Model{ID: id, Name: strings.TrimSpace(line[len(id):])})
	}
	return models
}
