package chat

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
)

const anthropicMaxTokens = 64000

var errNoAnthropicKey = errors.New("no Anthropic API key is set; add one under Settings > AI chat")

type anthropicProvider struct {
	system   []anthropic.BetaTextBlockParam
	tools    []anthropic.BetaToolUnionParam
	messages []anthropic.BetaMessageParam
}

func newAnthropic(system string, tools []Tool) *anthropicProvider {
	p := &anthropicProvider{system: []anthropic.BetaTextBlockParam{{Text: system}}}
	for _, t := range tools {
		schema := anthropic.BetaToolInputSchemaParam{ExtraFields: map[string]any{}}
		for k, v := range t.Schema {
			switch k {
			case "type": // always "object"
			case "properties":
				schema.Properties = v
			default:
				schema.ExtraFields[k] = v
			}
		}
		p.tools = append(p.tools, anthropic.BetaToolUnionParam{OfTool: &anthropic.BetaToolParam{
			Name:        t.Name,
			Description: anthropic.String(t.Description),
			InputSchema: schema,
		}})
	}
	return p
}

func (p *anthropicProvider) addUser(m Message) {
	var blocks []anthropic.BetaContentBlockParamUnion
	for _, img := range m.Images {
		blocks = append(blocks, anthropic.NewBetaImageBlock(anthropic.BetaBase64ImageSourceParam{
			Data: img.Data, MediaType: anthropic.BetaBase64ImageSourceMediaType(img.MediaType),
		}))
	}
	p.messages = append(p.messages, anthropic.NewBetaUserMessage(append(blocks, anthropic.NewBetaTextBlock(m.Text))...))
}

func (p *anthropicProvider) addResults(results []Result) {
	var blocks []anthropic.BetaContentBlockParamUnion
	for _, r := range results {
		blocks = append(blocks, anthropic.NewBetaToolResultBlock(r.ID, r.Text, r.IsError))
	}
	p.messages = append(p.messages, anthropic.NewBetaUserMessage(blocks...))
}

// anthropicClient only uses what the user configured in Theseus, not ANTHROPIC_* variables.
func anthropicClient(ep Endpoint) anthropic.Client {
	opts := []option.RequestOption{
		option.WithoutEnvironmentDefaults(), option.WithAPIKey(ep.Key), option.WithHTTPClient(ep.client()), option.WithMaxRetries(ep.Retries),
	}
	if ep.BaseURL != "" {
		opts = append(opts, option.WithBaseURL(ep.BaseURL))
	}
	for k, v := range ep.Headers {
		opts = append(opts, option.WithHeader(k, v))
	}
	return anthropic.NewClient(opts...)
}

func (p *anthropicProvider) next(ctx context.Context, ep Endpoint, h Handler) (reply, error) {
	if ep.Key == "" {
		return reply{}, errNoAnthropicKey
	}
	if ep.Model == "" {
		ep.Model = DefaultAnthropicModel
	}
	client := anthropicClient(ep)
	params := anthropic.BetaMessageNewParams{
		Model:        ep.Model,
		MaxTokens:    int64(cmp.Or(ep.MaxOutput, anthropicMaxTokens)),
		System:       p.system,
		Tools:        p.tools,
		Messages:     p.messages,
		CacheControl: anthropic.NewBetaCacheControlEphemeralParam(),
	}
	if adaptiveRE.MatchString(ep.Model) { // else the reasoning is not shown
		params.Thinking = anthropic.BetaThinkingConfigParamUnion{OfAdaptive: &anthropic.BetaThinkingConfigAdaptiveParam{
			Display: anthropic.BetaThinkingConfigAdaptiveDisplaySummarized,
		}}
	}
	if ep.Effort != "" {
		params.OutputConfig.Effort = anthropic.BetaOutputConfigEffort(ep.Effort)
	}
	if ep.BaseURL == "" && hasFallback(ep.Model) {
		params.Betas = []anthropic.AnthropicBeta{anthropic.AnthropicBetaServerSideFallback2026_07_01}
		params.Fallbacks = anthropic.BetaFallbacksParamOfDefault()
	}

	stream := client.Beta.Messages.NewStreaming(ctx, params)
	defer stream.Close()
	var msg anthropic.BetaMessage
	for stream.Next() {
		ev := stream.Current()
		if err := msg.Accumulate(ev); err != nil {
			return reply{}, err
		}
		if d, ok := ev.AsAny().(anthropic.BetaRawContentBlockDeltaEvent); ok {
			switch t := d.Delta.AsAny().(type) {
			case anthropic.BetaTextDelta:
				h.OnText(t.Text)
			case anthropic.BetaThinkingDelta:
				h.reasoning(t.Thinking)
			}
		}
	}
	if err := stream.Err(); err != nil {
		return reply{}, err
	}

	r := reply{usage: Usage{
		Input:  int(msg.Usage.InputTokens + msg.Usage.CacheReadInputTokens + msg.Usage.CacheCreationInputTokens),
		Output: int(msg.Usage.OutputTokens),
	}}
	switch msg.StopReason {
	case "":
		return reply{}, errors.New("the model service closed the stream before the answer was complete")
	case anthropic.BetaStopReasonRefusal:
		// the partial output must not be kept
		return reply{stop: stopRefused, usage: r.usage}, nil
	case anthropic.BetaStopReasonModelContextWindowExceeded:
		return reply{stop: stopContext, usage: r.usage}, nil
	case anthropic.BetaStopReasonMaxTokens:
		r.stop = stopLength
	}
	if len(msg.Content) == 0 {
		return r, nil // an empty assistant message would be rejected later
	}
	// thinking blocks must go back unchanged, so keep the whole message
	p.messages = append(p.messages, msg.ToParam())
	for _, b := range msg.Content {
		switch b := b.AsAny().(type) {
		case anthropic.BetaTextBlock:
			r.text += b.Text
		case anthropic.BetaToolUseBlock:
			args := json.RawMessage(b.JSON.Input.Raw())
			if len(args) == 0 {
				args = json.RawMessage("{}")
			}
			r.calls = append(r.calls, Call{ID: b.ID, Name: b.Name, Args: args})
		}
	}
	return r, nil
}

// adaptiveRE matches the models that take adaptive thinking; older ones reject it.
var adaptiveRE = regexp.MustCompile(`^claude-(fable|mythos|opus|sonnet|haiku)-(5|4-[6-9])`)

// hasFallback reports whether the API can answer with another model when this
// one's safety classifiers decline a request. Other models reject or ignore it.
func hasFallback(model string) bool {
	for _, prefix := range []string{"claude-opus-5", "claude-fable-5", "claude-sonnet-5-5"} {
		if strings.HasPrefix(model, prefix) {
			return true
		}
	}
	return false
}
