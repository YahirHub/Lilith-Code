// Package modelkit is a provider-agnostic LLM client toolkit ported
// semantically from OpenCode's AI layer (packages/ai) to Go.
//
// It provides the common wire types (Message, ToolDef, ToolCall, Chunk),
// per-protocol streaming drivers (client package), a tolerant partial-JSON
// parser for streamed tool-call arguments (partialjson), a streaming
// tool-call accumulator (toolstream), schema-driven tool-input repair
// (repair) and an exact find-and-replace file edit implementation with
// OpenCode edit semantics (edit).
package modelkit

import (
	"context"
	"encoding/base64"
)

// Role of a message in a conversation.
type Role string

const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

// ToolCall is one completed (or in-progress) function/tool invocation.
type ToolCall struct {
	// ID is the provider's call id ("" for providers that do not issue one,
	// e.g. Gemini; drivers synthesize one in that case).
	ID string
	// Name is the tool/function name.
	Name string
	// Arguments is the raw JSON object text of the arguments, as accumulated
	// from the stream (possibly repaired).
	Arguments string
}

// Message is one conversation message in the common model.
type Message struct {
	Role    Role
	Content string
	// ToolCalls is set on assistant messages that invoke tools.
	ToolCalls []ToolCall
	// ToolCallID / Name are set on tool-result messages.
	ToolCallID string
	Name       string
	// Reasoning carries provider reasoning/thinking text when present.
	Reasoning string
	// Parts carries multimodal content segments (text/image) for user
	// messages. Drivers project them to each protocol's native image form:
	// OpenAI Chat image_url data URLs, Responses input_image, Anthropic
	// image sources and Gemini inline_data. Empty means text-only Content.
	Parts []Part
}

// Part is one multimodal segment of a Message.
type Part struct {
	Type      string // "text" or "image"
	Text      string // for Type == "text"
	ImageMime string // for Type == "image", e.g. "image/png"
	ImageData string // for Type == "image", base64-encoded bytes (no data: prefix)
}

// TextPart builds a text segment.
func TextPart(text string) Part { return Part{Type: "text", Text: text} }

// ImagePart builds an image segment from raw bytes.
func ImagePart(mime string, data []byte) Part {
	return Part{Type: "image", ImageMime: mime, ImageData: base64.StdEncoding.EncodeToString(data)}
}

// HasImages reports whether the message carries at least one image segment.
func (m Message) HasImages() bool {
	for _, p := range m.Parts {
		if p.Type == "image" && p.ImageData != "" {
			return true
		}
	}
	return false
}

// ToolDef declares a tool the model may call. Parameters is a JSON Schema
// object (as raw JSON) describing the arguments object.
type ToolDef struct {
	Name        string
	Description string
	Parameters  []byte // JSON Schema object; nil means {"type":"object"}
}

// ChunkKind identifies a streaming chunk.
type ChunkKind int

const (
	// ChunkText is a delta of assistant text.
	ChunkText ChunkKind = iota
	// ChunkReasoning is a delta of reasoning/thinking text.
	ChunkReasoning
	// ChunkToolCall is a completed tool call (arguments finalized).
	ChunkToolCall
	// ChunkDone terminates the stream; FinishReason may be set.
	ChunkDone
	// ChunkError carries a terminal stream error in Err.
	ChunkError
)

// Chunk is one event from a driver stream.
type Chunk struct {
	Kind         ChunkKind
	Text         string
	ToolCall     *ToolCall
	FinishReason string
	Err          error
}

// Request is a provider-agnostic generation request.
type Request struct {
	Model       string
	Messages    []Message
	Tools       []ToolDef
	MaxTokens   int
	Temperature *float64
}

// Driver is a per-protocol streaming client. Implementations live in the
// client package (OpenAI Chat, OpenAI Responses, Anthropic Messages,
// Gemini generateContent, and generic OpenAI-compatible).
type Driver interface {
	Stream(ctx context.Context, req Request) (<-chan Chunk, error)
}

// Collect drains a stream into final text, reasoning and tool calls.
func Collect(ch <-chan Chunk) (text string, reasoning string, calls []ToolCall, err error) {
	for c := range ch {
		switch c.Kind {
		case ChunkText:
			text += c.Text
		case ChunkReasoning:
			reasoning += c.Text
		case ChunkToolCall:
			if c.ToolCall != nil {
				calls = append(calls, *c.ToolCall)
			}
		case ChunkError:
			err = c.Err
		}
	}
	return text, reasoning, calls, err
}
