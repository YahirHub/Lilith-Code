package client

import (
	"context"
	"encoding/json"
	"io"

	"github.com/ThowiLabs/modelkit"
	"github.com/ThowiLabs/modelkit/toolstream"
)

// OpenAIResponses speaks the OpenAI Responses API streaming protocol:
// response.output_item.added opens a function_call item,
// response.function_call_arguments.delta accumulates its arguments, and
// response.output_item.done may repeat the completed arguments — the final
// value wins (see toolstream.Finish).
type OpenAIResponses struct{ Config Config }

// NewOpenAIResponses creates a Responses API driver.
func NewOpenAIResponses(cfg Config) *OpenAIResponses { return &OpenAIResponses{Config: cfg} }

func (d *OpenAIResponses) buildBody(req modelkit.Request) map[string]any {
	var input []map[string]any
	for _, m := range req.Messages {
		switch m.Role {
		case modelkit.RoleTool:
			input = append(input, map[string]any{
				"type": "function_call_output", "call_id": m.ToolCallID, "output": m.Content,
			})
			if m.HasImages() {
				// function_call_output is text-only; carry the images in a
				// user message right after it, like OpenCode attachments.
				content := []map[string]any{}
				for _, part := range m.Parts {
					if part.Type == "image" && part.ImageData != "" {
						content = append(content, map[string]any{
							"type": "input_image", "image_url": "data:" + part.ImageMime + ";base64," + part.ImageData,
						})
					}
				}
				if len(content) > 0 {
					input = append(input, map[string]any{
						"type": "message", "role": "user", "content": content,
					})
				}
			}
		default:
			if m.Content != "" || len(m.ToolCalls) == 0 || m.HasImages() {
				partType := "input_text"
				if m.Role == modelkit.RoleAssistant {
					partType = "output_text"
				}
				content := []map[string]any{{"type": partType, "text": m.Content}}
				if m.Role != modelkit.RoleAssistant {
					for _, part := range m.Parts {
						if part.Type == "image" && part.ImageData != "" {
							content = append(content, map[string]any{
								"type": "input_image", "image_url": "data:" + part.ImageMime + ";base64," + part.ImageData,
							})
						}
					}
				}
				input = append(input, map[string]any{
					"type": "message", "role": string(m.Role),
					"content": content,
				})
			}
			for _, tc := range m.ToolCalls {
				input = append(input, map[string]any{
					"type": "function_call", "call_id": tc.ID, "name": tc.Name, "arguments": tc.Arguments,
				})
			}
		}
	}
	body := map[string]any{
		"model": req.Model, "input": input, "stream": true, "store": false,
	}
	if len(req.Tools) > 0 {
		tools := make([]map[string]any, 0, len(req.Tools))
		for _, t := range req.Tools {
			tools = append(tools, map[string]any{
				"type": "function", "name": t.Name, "description": t.Description,
				"parameters": toolParameters(t),
			})
		}
		body["tools"] = tools
	}
	if req.MaxTokens > 0 {
		body["max_output_tokens"] = req.MaxTokens
	}
	if req.Temperature != nil {
		body["temperature"] = *req.Temperature
	}
	for k, v := range d.Config.ExtraBody {
		body[k] = v
	}
	return body
}

type responsesEvent struct {
	Type      string `json:"type"`
	Delta     string `json:"delta"`
	ItemID    string `json:"item_id"`
	Arguments string `json:"arguments"`
	Item      *struct {
		Type      string `json:"type"`
		ID        string `json:"id"`
		CallID    string `json:"call_id"`
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"item"`
}

// Stream implements modelkit.Driver.
func (d *OpenAIResponses) Stream(ctx context.Context, req modelkit.Request) (<-chan modelkit.Chunk, error) {
	auth := map[string]string{}
	if d.Config.APIKey != "" {
		auth["Authorization"] = "Bearer " + d.Config.APIKey
	}
	resp, err := d.Config.post(ctx, d.Config.base()+"/responses", d.buildBody(req), auth)
	if err != nil {
		return nil, err
	}
	return stream(ctx, func(out chan<- modelkit.Chunk) (string, error) {
		defer resp.Body.Close()
		acc := toolstream.New[string]()
		finish := "stop"
		terminal := false
		flushOne := func(key string, final *string) bool {
			call, ok, ferr := acc.Finish(key, final)
			if ferr != nil {
				emitErr(ctx, out, ferr)
				return true
			}
			if ok {
				c := call
				return emit(ctx, out, modelkit.Chunk{Kind: modelkit.ChunkToolCall, ToolCall: &c})
			}
			return true
		}
		scanErr := scanSSE(resp.Body, func(data string) bool {
			var ev responsesEvent
			if err := json.Unmarshal([]byte(data), &ev); err != nil {
				return true
			}
			switch ev.Type {
			case "response.output_text.delta":
				return emit(ctx, out, modelkit.Chunk{Kind: modelkit.ChunkText, Text: ev.Delta})
			case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
				return emit(ctx, out, modelkit.Chunk{Kind: modelkit.ChunkReasoning, Text: ev.Delta})
			case "response.output_item.added":
				if ev.Item != nil && ev.Item.Type == "function_call" {
					acc.Start(ev.Item.ID, ev.Item.CallID, ev.Item.Name, ev.Item.Arguments)
				}
			case "response.function_call_arguments.delta":
				acc.Append(ev.ItemID, ev.Delta)
			case "response.function_call_arguments.done":
				args := ev.Arguments
				acc.Append(ev.ItemID, "") // no-op; final arrives on output_item.done
				_ = args
			case "response.output_item.done":
				if ev.Item != nil && ev.Item.Type == "function_call" {
					args := ev.Item.Arguments
					return flushOne(ev.Item.ID, &args)
				}
			case "response.completed", "response.incomplete", "response.failed":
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
				if ev.Type != "response.completed" {
					finish = "incomplete"
				}
			}
			return true
		})
		if scanErr != nil {
			return "", scanErr
		}
		if !terminal {
			return "", io.ErrUnexpectedEOF
		}
		return finish, nil
	})
}

var _ modelkit.Driver = (*OpenAIResponses)(nil)
