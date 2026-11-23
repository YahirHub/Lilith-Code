package openai

import (
	"encoding/base64"
	"encoding/json"
)

// ContentPart is one multimodal segment of a Message. Text parts carry plain
// text; image parts carry base64 image bytes plus their MIME type. This is
// the same conceptual model OpenCode uses for tool results and user input:
// content is a list of parts, and each protocol transport projects the parts
// to its own wire format (OpenAI image_url data URLs, Responses input_image,
// Anthropic-style image sources for CommandCode).
type ContentPart struct {
	Type      string // "text" or "image"
	Text      string // for Type == "text"
	ImageMime string // for Type == "image", e.g. "image/png"
	ImageData string // for Type == "image", base64-encoded bytes (no data: prefix)
}

// TextPart builds a text content part.
func TextPart(text string) ContentPart { return ContentPart{Type: "text", Text: text} }

// ImagePart builds an image content part from raw bytes.
func ImagePart(mime string, data []byte) ContentPart {
	return ContentPart{Type: "image", ImageMime: mime, ImageData: base64.StdEncoding.EncodeToString(data)}
}

// DataURL renders the image part as a data: URL, the form OpenAI Chat
// Completions and the Responses API accept.
func (p ContentPart) DataURL() string {
	if p.Type != "image" {
		return ""
	}
	return "data:" + p.ImageMime + ";base64," + p.ImageData
}

// HasImages reports whether the message carries at least one image part.
func (m Message) HasImages() bool {
	for _, p := range m.Parts {
		if p.Type == "image" && p.ImageData != "" {
			return true
		}
	}
	return false
}

// MarshalJSON keeps the historical wire shape (content as a plain string)
// when a message has no parts, and switches content to the OpenAI multimodal
// array form only when parts are present. Providers that predate multimodal
// arrays therefore see byte-identical payloads for text-only conversations.
func (m Message) MarshalJSON() ([]byte, error) {
	type messageAlias Message
	if len(m.Parts) == 0 {
		return json.Marshal((*messageAlias)(&m))
	}
	content := make([]any, 0, len(m.Parts)+1)
	if m.Content != "" {
		content = append(content, map[string]any{"type": "text", "text": m.Content})
	}
	for _, p := range m.Parts {
		switch p.Type {
		case "image":
			content = append(content, map[string]any{
				"type":      "image_url",
				"image_url": map[string]any{"url": p.DataURL()},
			})
		default:
			content = append(content, map[string]any{"type": "text", "text": p.Text})
		}
	}
	wire := struct {
		Role             string     `json:"role"`
		Content          []any      `json:"content"`
		ReasoningContent string     `json:"reasoning_content,omitempty"`
		ToolCalls        []ToolCall `json:"tool_calls,omitempty"`
		ToolCallID       string     `json:"tool_call_id,omitempty"`
		Name             string     `json:"name,omitempty"`
	}{
		Role:             m.Role,
		Content:          content,
		ReasoningContent: m.ReasoningContent,
		ToolCalls:        m.ToolCalls,
		ToolCallID:       m.ToolCallID,
		Name:             m.Name,
	}
	return json.Marshal(wire)
}

// ExpandImageMessages rewrites a history so no non-user message carries
// image parts: each such message is emitted with its image parts removed
// (text and text parts kept) and the images follow immediately as a user
// message. Chat Completions only renders images from user messages — a
// tool message with a multimodal content array is silently dropped by
// servers such as llama.cpp, which is why OpenCode extracts tool media
// into user attachments (lowerToolMessages). Client.do applies this to
// every request, so all transports (modelkit drivers, legacy
// non-streaming, Codex, CommandCode) receive the already-split history.
func ExpandImageMessages(msgs []Message) []Message {
	out := make([]Message, 0, len(msgs))
	for _, m := range msgs {
		if m.Role == "user" || !m.HasImages() {
			out = append(out, m)
			continue
		}
		images := make([]ContentPart, 0, len(m.Parts))
		rest := make([]ContentPart, 0, len(m.Parts))
		for _, p := range m.Parts {
			if p.Type == "image" && p.ImageData != "" {
				images = append(images, p)
			} else {
				rest = append(rest, p)
			}
		}
		m.Parts = rest
		if len(m.Parts) == 0 {
			m.Parts = nil
		}
		out = append(out, m)
		out = append(out, Message{Role: "user", Parts: images})
	}
	return out
}
