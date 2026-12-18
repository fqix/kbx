package chat

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// DefaultOpenAIBaseURL is used when no base URL is set for the
// OpenAI-compatible service.
const DefaultOpenAIBaseURL = "https://api.openai.com/v1"

// openAIProvider speaks the chat completions API, which OpenAI, vLLM, SGLang,
// Ollama and others serve.
type openAIProvider struct {
	tools    []oaTool
	messages []oaMessage
}

type oaTool struct {
	Type     string     `json:"type"`
	Function oaFunction `json:"function"`
}

type oaFunction struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

type oaMessage struct {
	Role       string   `json:"role"`
	Content    any      `json:"content"` // a string, or parts when there are images
	ToolCalls  []oaCall `json:"tool_calls,omitempty"`
	ToolCallID string   `json:"tool_call_id,omitempty"`
}

type oaCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type oaChunk struct {
	Choices []struct {
		Delta struct {
			Content          string `json:"content"`
			ReasoningContent string `json:"reasoning_content"` // vLLM, SGLang, DeepSeek
			Reasoning        string `json:"reasoning"`         // newer vLLM, Ollama, OpenRouter
			Refusal          string `json:"refusal"`
			ToolCalls        []struct {
				Index int `json:"index"`
				oaCall
			} `json:"tool_calls"`
		} `json:"delta"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
	} `json:"usage"`
	Error json.RawMessage `json:"error"`
}

func (ep Endpoint) openAIURL(path string) string {
	return strings.TrimRight(cmp.Or(ep.BaseURL, DefaultOpenAIBaseURL), "/") + path
}

func newOpenAI(system string, tools []Tool) *openAIProvider {
	p := &openAIProvider{messages: []oaMessage{{Role: "system", Content: system}}}
	for _, t := range tools {
		p.tools = append(p.tools, oaTool{Type: "function", Function: oaFunction{Name: t.Name, Description: t.Description, Parameters: t.Schema}})
	}
	return p
}

func (p *openAIProvider) addUser(m Message) {
	if len(m.Images) == 0 {
		p.messages = append(p.messages, oaMessage{Role: "user", Content: m.Text})
		return
	}
	parts := []object{{"type": "text", "text": m.Text}}
	for _, img := range m.Images {
		parts = append(parts, object{"type": "image_url", "image_url": object{"url": "data:" + img.MediaType + ";base64," + img.Data}})
	}
	p.messages = append(p.messages, oaMessage{Role: "user", Content: parts})
}

func (p *openAIProvider) addResults(results []Result) {
	for _, r := range results {
		text := r.Text
		if r.IsError { // the API has no error flag
			text = "Error: " + text
		}
		p.messages = append(p.messages, oaMessage{Role: "tool", ToolCallID: r.ID, Content: text})
	}
}

// openAIRequest sends a request, trying again when it failed for a passing
// reason. A response that is not 200 becomes an error.
func openAIRequest(ctx context.Context, ep Endpoint, method, path string, body []byte) (*http.Response, error) {
	for try := 0; ; try++ {
		req, err := http.NewRequestWithContext(ctx, method, ep.openAIURL(path), bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if ep.Key != "" {
			req.Header.Set("Authorization", "Bearer "+ep.Key)
		}
		for k, v := range ep.Headers {
			req.Header.Set(k, v)
		}
		resp, err := ep.client().Do(req)
		if err == nil && resp.StatusCode == http.StatusOK {
			return resp, nil
		}
		wait, again := time.Second<<min(try, 5), true
		if err == nil {
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
			resp.Body.Close()
			err = fmt.Errorf("the model service returned %s: %s", resp.Status, oaError(b))
			again = resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusRequestTimeout || resp.StatusCode >= 500
			if secs, perr := strconv.Atoi(resp.Header.Get("Retry-After")); perr == nil && secs >= 0 && secs <= 60 {
				wait = time.Duration(secs) * time.Second
			}
		}
		if !again || try >= ep.Retries || ctx.Err() != nil {
			return nil, err
		}
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func (p *openAIProvider) next(ctx context.Context, ep Endpoint, h Handler) (reply, error) {
	if ep.Model == "" {
		return reply{}, errors.New("no model is set; pick one in the chat or under Settings > AI chat")
	}
	params := object{"model": ep.Model, "messages": p.messages, "stream": true, "stream_options": object{"include_usage": true}}
	if len(p.tools) > 0 {
		params["tools"] = p.tools
	}
	if ep.Effort != "" {
		params["reasoning_effort"] = ep.Effort
	}
	if ep.MaxOutput > 0 {
		if ep.BaseURL == "" { // OpenAI's newer models reject the older name
			params["max_completion_tokens"] = ep.MaxOutput
		} else {
			params["max_tokens"] = ep.MaxOutput
		}
	}
	body, err := json.Marshal(params)
	if err != nil {
		return reply{}, fmt.Errorf("encode request: %w", err)
	}
	resp, err := openAIRequest(ctx, ep, http.MethodPost, "/chat/completions", body)
	if err != nil {
		return reply{}, err
	}
	defer resp.Body.Close()

	var r reply
	var text, refusal strings.Builder
	var calls []oaCall
	byIndex := map[int]int{} // a call's index in the stream -> position in calls
	finish := ""
	rd := bufio.NewReader(resp.Body)
	for {
		line, err := rd.ReadString('\n')
		if data, ok := strings.CutPrefix(strings.TrimSpace(line), "data:"); ok {
			data = strings.TrimSpace(data)
			if data == "[DONE]" {
				break
			}
			var c oaChunk
			if jerr := json.Unmarshal([]byte(data), &c); jerr != nil {
				if err == nil {
					return reply{}, fmt.Errorf("the model service sent an invalid stream: %w", jerr)
				}
			} else if len(c.Error) > 0 && string(c.Error) != "null" {
				return reply{}, fmt.Errorf("the model service reported an error: %s", oaError([]byte(data)))
			}
			if c.Usage.PromptTokens > 0 {
				r.usage = Usage{Input: c.Usage.PromptTokens, Output: c.Usage.CompletionTokens}
			}
			for _, ch := range c.Choices {
				h.reasoning(cmp.Or(ch.Delta.ReasoningContent, ch.Delta.Reasoning))
				if ch.Delta.Content != "" {
					text.WriteString(ch.Delta.Content)
					h.OnText(ch.Delta.Content)
				}
				refusal.WriteString(ch.Delta.Refusal)
				for _, d := range ch.Delta.ToolCalls {
					i, seen := byIndex[d.Index]
					// some services give every call the index 0
					if !seen || d.ID != "" && calls[i].ID != "" && d.ID != calls[i].ID {
						i = len(calls)
						byIndex[d.Index] = i
						calls = append(calls, oaCall{Type: "function"})
					}
					if d.ID != "" {
						calls[i].ID = d.ID
					}
					if d.Function.Name != "" {
						calls[i].Function.Name = d.Function.Name
					}
					calls[i].Function.Arguments += d.Function.Arguments
				}
				if ch.FinishReason != "" {
					finish = ch.FinishReason
				}
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return reply{}, fmt.Errorf("read the model's answer: %w", err)
		}
	}

	switch {
	case finish == "":
		return reply{}, errors.New("the model service closed the stream before the answer was complete")
	case finish == "content_filter" || refusal.Len() > 0:
		return reply{stop: stopRefused, usage: r.usage}, nil
	case finish == "length":
		r.stop = stopLength
	}
	for i := range calls {
		c := &calls[i]
		if c.ID == "" { // some servers leave it out
			c.ID = fmt.Sprintf("call_%d_%d", len(p.messages), i)
		}
		if strings.TrimSpace(c.Function.Arguments) == "" {
			c.Function.Arguments = "{}"
		}
		r.calls = append(r.calls, Call{ID: c.ID, Name: c.Function.Name, Args: json.RawMessage(c.Function.Arguments)})
		if !json.Valid([]byte(c.Function.Arguments)) {
			c.Function.Arguments = "{}" // servers parse the history again and would reject it
		}
	}
	if r.text = text.String(); r.text != "" || len(calls) > 0 {
		p.messages = append(p.messages, oaMessage{Role: "assistant", Content: r.text, ToolCalls: calls})
	}
	return r, nil
}

// oaError extracts the message of an error body, or returns the body itself.
func oaError(body []byte) string {
	var e struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &e) == nil && e.Error.Message != "" {
		return e.Error.Message
	}
	return strings.TrimSpace(string(body))
}
