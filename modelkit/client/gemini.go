package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/ThowiLabs/modelkit"
	"github.com/ThowiLabs/modelkit/toolstream"
)

// Gemini speaks the Google Gemini generateContent streaming protocol
// (:streamGenerateContent?alt=sse). Gemini delivers functionCall parts
// whole (no argument deltas) and issues no call ids, so the driver
// synthesizes ids and finishes each call as it arrives.
type Gemini struct{ Config Config }

// NewGemini creates a Gemini driver.
func NewGemini(cfg Config) *Gemini {
	if cfg.BaseURL == "" {
		cfg.BaseURL = "https://generativelanguage.googleapis.com"
	}
	return &Gemini{Config: cfg}
}

func (d *Gemini) url(model string) string {
	base := d.Config.base()
	if strings.HasSuffix(base, "/v1beta") || strings.HasSuffix(base, "/v1") {
		return fmt.Sprintf("%s/models/%s:streamGenerateContent?alt=sse", base, model)
	}
	return fmt.Sprintf("%s/v1beta/models/%s:streamGenerateContent?alt=sse", base, model)
}

func (d *Gemini) buildBody(req modelkit.Request) map[string]any {
	var system []string
	var contents []map[string]any
	for _, m := range req.Messages {
		switch m.Role {
		case modelkit.RoleSystem:
			system = append(system, m.Content)
		case modelkit.RoleTool:
			name := m.Name
			if name == "" {
				name = "tool"
			}
			contents = append(contents, map[string]any{
				"role": "user",
				"parts": []map[string]any{{
					"functionResponse": map[string]any{"name": name, "response": map[string]any{"result": m.Content}},
				}},
			})
			if m.HasImages() {
				// functionResponse carries no media; send the images as a
				// user content right after it.
				var imgParts []map[string]any
				for _, part := range m.Parts {
					if part.Type == "image" && part.ImageData != "" {
						imgParts = append(imgParts, map[string]any{
							"inline_data": map[string]any{"mime_type": part.ImageMime, "data": part.ImageData},
						})
					}
				}
				if len(imgParts) > 0 {
					contents = append(contents, map[string]any{
						"role": "user", "parts": imgParts,
					})
				}
			}
		case modelkit.RoleAssistant:
			var parts []map[string]any
			if m.Content != "" {
				parts = append(parts, map[string]any{"text": m.Content})
			}
			for _, tc := range m.ToolCalls {
				parts = append(parts, map[string]any{
					"functionCall": map[string]any{"name": tc.Name, "args": parseArgsObject(tc.Arguments)},
				})
			}
			contents = append(contents, map[string]any{"role": "model", "parts": parts})
		default:
			parts := []map[string]any{{"text": m.Content}}
			for _, part := range m.Parts {
				if part.Type == "image" && part.ImageData != "" {
					parts = append(parts, map[string]any{
						"inline_data": map[string]any{"mime_type": part.ImageMime, "data": part.ImageData},
					})
				}
			}
			contents = append(contents, map[string]any{
				"role": "user", "parts": parts,
			})
		}
	}
	body := map[string]any{"contents": contents}
	if len(system) > 0 {
		body["systemInstruction"] = map[string]any{"parts": []map[string]any{{"text": strings.Join(system, "\n")}}}
	}
	if len(req.Tools) > 0 {
		decls := make([]map[string]any, 0, len(req.Tools))
		for _, t := range req.Tools {
			decls = append(decls, map[string]any{
				"name": t.Name, "description": t.Description, "parameters": geminiSchema(toolParameters(t)),
			})
		}
		body["tools"] = []map[string]any{{"functionDeclarations": decls}}
	}
	gen := map[string]any{}
	if req.MaxTokens > 0 {
		gen["maxOutputTokens"] = req.MaxTokens
	}
	if req.Temperature != nil {
		gen["temperature"] = *req.Temperature
	}
	if len(gen) > 0 {
		body["generationConfig"] = gen
	}
	for k, v := range d.Config.ExtraBody {
		body[k] = v
	}
	return body
}

// geminiSchema projects a JSON Schema onto Gemini's OpenAPI subset: drop
// JSON-Schema-only keywords and uppercase type names.
func geminiSchema(raw json.RawMessage) any {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return map[string]any{"type": "OBJECT"}
	}
	return projectGemini(v)
}

func projectGemini(v any) any {
	switch node := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(node))
		for k, val := range node {
			switch k {
			case "$schema", "$defs", "definitions", "additionalProperties", "propertyNames":
				continue
			case "type":
				if s, ok := val.(string); ok {
					out[k] = strings.ToUpper(s)
					continue
				}
				out[k] = val
			default:
				out[k] = projectGemini(val)
			}
		}
		return out
	case []any:
		for i := range node {
			node[i] = projectGemini(node[i])
		}
		return node
	default:
		return v
	}
}

type geminiChunk struct {
	Error *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
	Candidates []struct {
		Content struct {
			Parts []struct {
				Text         string `json:"text"`
				FunctionCall *struct {
					Name string          `json:"name"`
					Args json.RawMessage `json:"args"`
				} `json:"functionCall"`
			} `json:"parts"`
		} `json:"content"`
		FinishReason string `json:"finishReason"`
	} `json:"candidates"`
}

// Stream implements modelkit.Driver.
func (d *Gemini) Stream(ctx context.Context, req modelkit.Request) (<-chan modelkit.Chunk, error) {
	auth := map[string]string{}
	if d.Config.APIKey != "" {
		auth["x-goog-api-key"] = d.Config.APIKey
	}
	resp, err := d.Config.post(ctx, d.url(req.Model), d.buildBody(req), auth)
	if err != nil {
		return nil, err
	}
	return stream(ctx, func(out chan<- modelkit.Chunk) (string, error) {
		defer resp.Body.Close()
		acc := toolstream.New[int]()
		finish := "STOP"
		counter := 0
		var streamErr error
		scanErr := scanSSE(resp.Body, func(data string) bool {
			var chunk geminiChunk
			if err := json.Unmarshal([]byte(data), &chunk); err != nil {
				return true
			}
			if chunk.Error != nil {
				streamErr = errors.New(chunk.Error.Message)
				return false
			}
			for _, cand := range chunk.Candidates {
				if cand.FinishReason != "" {
					finish = cand.FinishReason
				}
				for _, part := range cand.Content.Parts {
					if part.Text != "" {
						if !emit(ctx, out, modelkit.Chunk{Kind: modelkit.ChunkText, Text: part.Text}) {
							return false
						}
					}
					if part.FunctionCall != nil {
						counter++
						key := counter
						acc.Start(key, fmt.Sprintf("call_%d", key), part.FunctionCall.Name, string(part.FunctionCall.Args))
						call, ok, ferr := acc.Finish(key, nil)
						if ferr != nil {
							emitErr(ctx, out, ferr)
							continue
						}
						if ok {
							c := call
							if !emit(ctx, out, modelkit.Chunk{Kind: modelkit.ChunkToolCall, ToolCall: &c}) {
								return false
							}
						}
					}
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
		// Gemini has no terminal marker distinct from finishReason, and a
		// clean EOF after content is a normal end for this protocol (some
		// gateways close right after a functionCall chunk). Unlike Chat
		// Completions, a missing finishReason is not treated as truncation.
		return finish, nil
	})
}

var _ modelkit.Driver = (*Gemini)(nil)
