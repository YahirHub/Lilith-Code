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

// Anthropic speaks the Anthropic Messages streaming protocol:
// content_block_start opens a tool_use block, argument JSON arrives as
// input_json_delta parts, and content_block_stop closes the block.
type Anthropic struct{ Config Config }

// NewAnthropic creates an Anthropic Messages driver.
func NewAnthropic(cfg Config) *Anthropic {
	if cfg.BaseURL == "" {
		cfg.BaseURL = "https://api.anthropic.com"
	}
	return &Anthropic{Config: cfg}
}

func (d *Anthropic) url() string {
	base := d.Config.base()
	if strings.HasSuffix(base, "/v1") {
		return base + "/messages"
	}
	return base + "/v1/messages"
}

func (d *Anthropic) buildBody(req modelkit.Request) map[string]any {
	var system []string
	var msgs []map[string]any
	for _, m := range req.Messages {
		switch m.Role {
		case modelkit.RoleSystem:
			system = append(system, m.Content)
		case modelkit.RoleTool:
			blocks := []map[string]any{{
				"type": "tool_result", "tool_use_id": m.ToolCallID, "content": m.Content,
			}}
			// A text tool_result cannot carry images; add them as image
			// blocks in the same user message, right after the result.
			for _, part := range m.Parts {
				if part.Type == "image" && part.ImageData != "" {
					blocks = append(blocks, map[string]any{
						"type": "image",
						"source": map[string]any{
							"type": "base64", "media_type": part.ImageMime, "data": part.ImageData,
						},
					})
				}
			}
			msgs = append(msgs, map[string]any{
				"role": "user", "content": blocks,
			})
		case modelkit.RoleAssistant:
			var blocks []map[string]any
			if m.Content != "" {
				blocks = append(blocks, map[string]any{"type": "text", "text": m.Content})
			}
			for _, tc := range m.ToolCalls {
				blocks = append(blocks, map[string]any{
					"type": "tool_use", "id": tc.ID, "name": tc.Name, "input": parseArgsObject(tc.Arguments),
				})
			}
			msgs = append(msgs, map[string]any{"role": "assistant", "content": blocks})
		default:
			blocks := []map[string]any{{"type": "text", "text": m.Content}}
			for _, part := range m.Parts {
				if part.Type == "image" && part.ImageData != "" {
					blocks = append(blocks, map[string]any{
						"type": "image",
						"source": map[string]any{
							"type": "base64", "media_type": part.ImageMime, "data": part.ImageData,
						},
					})
				}
			}
			msgs = append(msgs, map[string]any{
				"role": "user", "content": blocks,
			})
		}
	}
	maxTokens := req.MaxTokens
	if maxTokens <= 0 {
		maxTokens = 1024 // required by the Messages API
	}
	body := map[string]any{
		"model": req.Model, "messages": msgs, "max_tokens": maxTokens, "stream": true,
	}
	if len(system) > 0 {
		body["system"] = strings.Join(system, "\n")
	}
	if len(req.Tools) > 0 {
		tools := make([]map[string]any, 0, len(req.Tools))
		for _, t := range req.Tools {
			tools = append(tools, map[string]any{
				"name": t.Name, "description": t.Description, "input_schema": toolParameters(t),
			})
		}
		body["tools"] = tools
	}
	if req.Temperature != nil {
		body["temperature"] = *req.Temperature
	}
	for k, v := range d.Config.ExtraBody {
		body[k] = v
	}
	return body
}

type anthropicEvent struct {
	Type  string `json:"type"`
	Index int    `json:"index"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
	ContentBlock *struct {
		Type  string          `json:"type"`
		ID    string          `json:"id"`
		Name  string          `json:"name"`
		Input json.RawMessage `json:"input"`
	} `json:"content_block"`
	Delta *struct {
		Type        string `json:"type"`
		Text        string `json:"text"`
		Thinking    string `json:"thinking"`
		PartialJSON string `json:"partial_json"`
		StopReason  string `json:"stop_reason"`
	} `json:"delta"`
}

// Stream implements modelkit.Driver.
func (d *Anthropic) Stream(ctx context.Context, req modelkit.Request) (<-chan modelkit.Chunk, error) {
	auth := map[string]string{"anthropic-version": "2023-06-01"}
	if d.Config.APIKey != "" {
		auth["x-api-key"] = d.Config.APIKey
	}
	resp, err := d.Config.post(ctx, d.url(), d.buildBody(req), auth)
	if err != nil {
		return nil, err
	}
	return stream(ctx, func(out chan<- modelkit.Chunk) (string, error) {
		defer resp.Body.Close()
		acc := toolstream.New[int]()
		finish := "stop"
		terminal := false
		var streamErr error
		scanErr := scanSSE(resp.Body, func(data string) bool {
			var ev anthropicEvent
			if err := json.Unmarshal([]byte(data), &ev); err != nil {
				return true
			}
			switch ev.Type {
			case "error":
				if ev.Error != nil {
					streamErr = errors.New(ev.Error.Message)
				} else {
					streamErr = errors.New("anthropic stream error")
				}
				return false
			case "content_block_start":
				if ev.ContentBlock != nil && ev.ContentBlock.Type == "tool_use" {
					acc.Start(ev.Index, ev.ContentBlock.ID, ev.ContentBlock.Name, "")
				}
			case "content_block_delta":
				if ev.Delta == nil {
					return true
				}
				switch ev.Delta.Type {
				case "text_delta":
					return emit(ctx, out, modelkit.Chunk{Kind: modelkit.ChunkText, Text: ev.Delta.Text})
				case "thinking_delta":
					return emit(ctx, out, modelkit.Chunk{Kind: modelkit.ChunkReasoning, Text: ev.Delta.Thinking})
				case "input_json_delta":
					acc.Append(ev.Index, ev.Delta.PartialJSON)
				}
			case "content_block_stop":
				call, ok, ferr := acc.Finish(ev.Index, nil)
				if ferr != nil {
					emitErr(ctx, out, ferr)
					return true
				}
				if ok {
					c := call
					return emit(ctx, out, modelkit.Chunk{Kind: modelkit.ChunkToolCall, ToolCall: &c})
				}
			case "message_delta":
				if ev.Delta != nil && ev.Delta.StopReason != "" {
					finish = ev.Delta.StopReason
				}
			case "message_stop":
				terminal = true
				calls, errs := acc.FinishAll()
				for _, c := range calls {
					call := c
					if !emit(ctx, out, modelkit.Chunk{Kind: modelkit.ChunkToolCall, ToolCall: &call}) {
						return false
					}
				}
				for _, e := range errs {
					emitErr(ctx, out, e)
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
			return "", io.ErrUnexpectedEOF
		}
		return finish, nil
	})
}

var _ modelkit.Driver = (*Anthropic)(nil)
