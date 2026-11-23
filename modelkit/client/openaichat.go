package client

import (
	"context"
	"encoding/json"
	"errors"
	"io"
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
		var attachments []chatMessage
		if m.HasImages() {
			images := make([]any, 0, len(m.Parts))
			for _, part := range m.Parts {
				if part.Type == "image" && part.ImageData != "" {
					images = append(images, map[string]any{
						"type":      "image_url",
						"image_url": map[string]any{"url": "data:" + part.ImageMime + ";base64," + part.ImageData},
					})
				}
			}
			if m.Role == modelkit.RoleUser {
				content := make([]any, 0, len(images)+1)
				if m.Content != "" {
					content = append(content, map[string]any{"type": "text", "text": m.Content})
				}
				cm.Content = append(content, images...)
			} else {
				// Chat Completions only renders images carried by user
				// messages: a tool message with a multimodal content array
				// is silently dropped by servers such as llama.cpp. Keep
				// this message text-only and move its images to a user
				// message right after it — the attachments pattern
				// OpenCode applies to tool results (lowerToolMessages).
				attachments = append(attachments, chatMessage{Role: "user", Content: images})
			}
		}
		for _, tc := range m.ToolCalls {
			cm.ToolCalls = append(cm.ToolCalls, chatToolCall{
				ID: tc.ID, Type: "function",
				Function: chatFunction{Name: tc.Name, Arguments: tc.Arguments},
			})
		}
		msgs = append(msgs, cm)
		msgs = append(msgs, attachments...)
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
	Error *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
	// Some gateways report errors as a flat {"message": "..."} object
	// instead of the {"error": {...}} wrapper.
	Message string `json:"message,omitempty"`
	Choices []struct {
		Delta struct {
			Content          string                `json:"content"`
			ReasoningContent string                `json:"reasoning_content"`
			Reasoning        string                `json:"reasoning"`
			Thinking         string                `json:"thinking"`
			Analysis         string                `json:"analysis"`
			Thought          string                `json:"thought"`
			ReasoningDetails []chatReasoningDetail `json:"reasoning_details"`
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
	return stream(ctx, func(out chan<- modelkit.Chunk) (string, error) {
		defer resp.Body.Close()
		acc := toolstream.New[int]()
		finish := ""
		terminal := false
		var streamErr error
		scanErr := scanSSE(resp.Body, func(data string) bool {
			if data == "[DONE]" {
				terminal = true
				return false
			}
			var chunk chatStreamChunk
			if err := json.Unmarshal([]byte(data), &chunk); err != nil {
				return true
			}
			if chunk.Error != nil {
				streamErr = errors.New(chunk.Error.Message)
				return false
			}
			if chunk.Message != "" && len(chunk.Choices) == 0 {
				streamErr = errors.New(chunk.Message)
				return false
			}
			for _, choice := range chunk.Choices {
				if choice.FinishReason != "" {
					finish = choice.FinishReason
					terminal = true
				}
				if choice.Delta.Content != "" {
					if !emit(ctx, out, modelkit.Chunk{Kind: modelkit.ChunkText, Text: choice.Delta.Content}) {
						return false
					}
				}
				reasoning := deltaReasoning(choice.Delta.ReasoningContent, choice.Delta.Reasoning, choice.Delta.Thinking, choice.Delta.Analysis, choice.Delta.Thought, choice.Delta.ReasoningDetails)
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
		if streamErr != nil {
			return "", streamErr
		}
		if scanErr != nil {
			return "", scanErr
		}
		if !terminal {
			// The connection ended without [DONE] or a finish_reason:
			// the generation was cut, it did not complete.
			return "", io.ErrUnexpectedEOF
		}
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
		return finish, nil
	})
}

// chatReasoningDetail is one entry of a reasoning_details array.
type chatReasoningDetail struct {
	Text    string `json:"text"`
	Summary string `json:"summary"`
	Content string `json:"content"`
}

// deltaReasoning merges the reasoning aliases OpenAI-compatible gateways
// use. Exactly one scalar wins to avoid duplicating tokens when a gateway
// sends several aliases at once; reasoning_details are only used when no
// scalar is present, concatenating each detail's text (or summary/content).
func deltaReasoning(content, reasoning, thinking, analysis, thought string, details []chatReasoningDetail) string {
	for _, candidate := range []string{content, reasoning, thinking, analysis, thought} {
		if candidate != "" {
			return candidate
		}
	}
	var b strings.Builder
	for _, detail := range details {
		part := detail.Text
		if part == "" {
			part = detail.Summary
		}
		if part == "" {
			part = detail.Content
		}
		b.WriteString(part)
	}
	return b.String()
}

var _ modelkit.Driver = (*OpenAIChat)(nil)
