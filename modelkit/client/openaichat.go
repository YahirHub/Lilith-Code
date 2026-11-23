package client

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/ThowiLabs/modelkit"
	"github.com/ThowiLabs/modelkit/toolstream"
)

// OpenAIChat speaks the OpenAI Chat Completions streaming protocol. It is
// also the generic OpenAI-compatible driver: point BaseURL at any gateway
// and add vendor headers via Config.Headers / Config.ExtraBody.
type OpenAIChat struct{ Config Config }

// NewOpenAIChat creates a Chat Completions driver.
func NewOpenAIChat(cfg Config) *OpenAIChat { return &OpenAIChat{Config: cfg} }

// NewOpenAICompatible creates a driver for an arbitrary OpenAI-compatible
// endpoint (DeepSeek, Groq, OpenRouter, local servers, ...).
func NewOpenAICompatible(cfg Config) *OpenAIChat { return &OpenAIChat{Config: cfg} }

type chatMessage struct {
	Role             string         `json:"role"`
	Content          any            `json:"content,omitempty"`
	ReasoningContent string         `json:"reasoning_content,omitempty"`
	ToolCalls        []chatToolCall `json:"tool_calls,omitempty"`
	ToolCallID       string         `json:"tool_call_id,omitempty"`
	Name             string         `json:"name,omitempty"`
}

type chatToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function chatFunction `json:"function"`
}

type chatFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

func (d *OpenAIChat) buildBody(req modelkit.Request) map[string]any {
	msgs := make([]chatMessage, 0, len(req.Messages))
	for _, m := range req.Messages {
		cm := chatMessage{Role: string(m.Role), Content: m.Content, ReasoningContent: m.Reasoning, ToolCallID: m.ToolCallID, Name: m.Name}
		if m.HasImages() {
			content := make([]any, 0, len(m.Parts)+1)
			if m.Content != "" {
				content = append(content, map[string]any{"type": "text", "text": m.Content})
			}
			for _, part := range m.Parts {
				if part.Type == "image" {
					content = append(content, map[string]any{
						"type":      "image_url",
						"image_url": map[string]any{"url": "data:" + part.ImageMime + ";base64," + part.ImageData},
					})
				}
			}
			cm.Content = content
		}
		for _, tc := range m.ToolCalls {
			cm.ToolCalls = append(cm.ToolCalls, chatToolCall{
				ID: tc.ID, Type: "function",
				Function: chatFunction{Name: tc.Name, Arguments: tc.Arguments},
			})
		}
		msgs = append(msgs, cm)
	}
	body := map[string]any{
		"model":    req.Model,
		"messages": msgs,
		"stream":   true,
	}
	if len(req.Tools) > 0 {
		tools := make([]map[string]any, 0, len(req.Tools))
		for _, t := range req.Tools {
			tools = append(tools, map[string]any{
				"type": "function",
				"function": map[string]any{
					"name":        t.Name,
					"description": t.Description,
					"parameters":  toolParameters(t),
				},
			})
		}
		body["tools"] = tools
		body["tool_choice"] = "auto"
	}
	if req.MaxTokens > 0 {
		body["max_tokens"] = req.MaxTokens
	}
	if req.Temperature != nil {
		body["temperature"] = *req.Temperature
	}
	for k, v := range d.Config.ExtraBody {
		body[k] = v
	}
	return body
}

type chatStreamChunk struct {
	Choices []struct {
		Delta struct {
			Content          string `json:"content"`
			ReasoningContent string `json:"reasoning_content"`
			Reasoning        string `json:"reasoning"`
			ToolCalls        []struct {
				Index    int    `json:"index"`
				ID       string `json:"id"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
}

// Stream implements modelkit.Driver.
func (d *OpenAIChat) Stream(ctx context.Context, req modelkit.Request) (<-chan modelkit.Chunk, error) {
	auth := map[string]string{}
	if d.Config.APIKey != "" {
		auth["Authorization"] = "Bearer " + d.Config.APIKey
	}
	resp, err := d.Config.post(ctx, d.Config.base()+"/chat/completions", d.buildBody(req), auth)
	if err != nil {
		return nil, err
	}
	return stream(ctx, func(out chan<- modelkit.Chunk) string {
		defer resp.Body.Close()
		acc := toolstream.New[int]()
		finish := ""
		scanSSE(resp.Body, func(data string) bool {
			if data == "[DONE]" {
				return false
			}
			var chunk chatStreamChunk
			if err := json.Unmarshal([]byte(data), &chunk); err != nil {
				return true
			}
			for _, choice := range chunk.Choices {
				if choice.FinishReason != "" {
					finish = choice.FinishReason
				}
				if choice.Delta.Content != "" {
					if !emit(ctx, out, modelkit.Chunk{Kind: modelkit.ChunkText, Text: choice.Delta.Content}) {
						return false
					}
				}
				reasoning := choice.Delta.ReasoningContent
				if reasoning == "" {
					reasoning = choice.Delta.Reasoning
				}
				if reasoning != "" {
					if !emit(ctx, out, modelkit.Chunk{Kind: modelkit.ChunkReasoning, Text: reasoning}) {
						return false
					}
				}
				for _, tc := range choice.Delta.ToolCalls {
					// OpenAI Chat encodes identity on the first delta for
					// an index; AppendOrStart covers exactly that shape.
					_ = acc.AppendOrStart(tc.Index, tc.ID, tc.Function.Name, tc.Function.Arguments)
				}
			}
			return true
		})
		// No per-tool stop events exist in this protocol: close everything.
		calls, errs := acc.FinishAll()
		for _, c := range calls {
			call := c
			if !emit(ctx, out, modelkit.Chunk{Kind: modelkit.ChunkToolCall, ToolCall: &call}) {
				break
			}
		}
		for _, e := range errs {
			emitErr(ctx, out, e)
		}
		if strings.TrimSpace(finish) == "" {
			finish = "stop"
		}
		return finish
	})
}

var _ modelkit.Driver = (*OpenAIChat)(nil)
