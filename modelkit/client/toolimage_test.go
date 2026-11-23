package client

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ThowiLabs/modelkit"
)

// A tool result carrying an image must serialize as a text-only tool
// message followed by a user message with the image_url parts. Chat
// Completions servers (llama.cpp included) discard images nested inside
// a tool message, which is why OpenCode moves tool media into user
// attachments (lowerToolMessages).
func TestOpenAIChatToolImagesBecomeUserAttachments(t *testing.T) {
	d := NewOpenAIChat(Config{})
	body := d.buildBody(modelkit.Request{
		Model: "test",
		Messages: []modelkit.Message{
			{Role: modelkit.RoleAssistant, ToolCalls: []modelkit.ToolCall{
				{ID: "call_1", Name: "read", Arguments: `{"path":"shot.jpg"}`},
			}},
			{Role: modelkit.RoleTool, ToolCallID: "call_1", Name: "read",
				Content: "[image jpeg, 3400000 bytes — attached as visual content]",
				Parts:   []modelkit.Part{{Type: "image", ImageMime: "image/jpeg", ImageData: "aGVsbG8="}}},
		},
	})
	msgs, ok := body["messages"].([]chatMessage)
	if !ok || len(msgs) != 3 {
		t.Fatalf("messages = %#v, want 3 (assistant, tool, user)", body["messages"])
	}
	toolRaw, _ := json.Marshal(msgs[1])
	if msgs[1].Role != "tool" {
		t.Fatalf("msgs[1].Role = %q, want tool", msgs[1].Role)
	}
	if _, isString := msgs[1].Content.(string); !isString {
		t.Fatalf("tool content must stay a plain string, got %T (%s)", msgs[1].Content, toolRaw)
	}
	if strings.Contains(string(toolRaw), "image_url") {
		t.Fatalf("tool message must not contain image_url: %s", toolRaw)
	}
	if msgs[2].Role != "user" {
		t.Fatalf("msgs[2].Role = %q, want user (attachments message)", msgs[2].Role)
	}
	userRaw, _ := json.Marshal(msgs[2])
	if !strings.Contains(string(userRaw), `"image_url"`) ||
		!strings.Contains(string(userRaw), "data:image/jpeg;base64,aGVsbG8=") {
		t.Fatalf("user attachments message lacks the image_url data URL: %s", userRaw)
	}
}

// A user message keeps its images inline, unchanged.
func TestOpenAIChatUserImagesStayInline(t *testing.T) {
	d := NewOpenAIChat(Config{})
	body := d.buildBody(modelkit.Request{
		Model: "test",
		Messages: []modelkit.Message{
			{Role: modelkit.RoleUser, Content: "mira esto",
				Parts: []modelkit.Part{{Type: "image", ImageMime: "image/png", ImageData: "aGVsbG8="}}},
		},
	})
	msgs := body["messages"].([]chatMessage)
	if len(msgs) != 1 || msgs[0].Role != "user" {
		t.Fatalf("messages = %#v, want a single user message", body["messages"])
	}
	raw, _ := json.Marshal(msgs[0])
	if !strings.Contains(string(raw), `"image_url"`) {
		t.Fatalf("user message lost its inline image: %s", raw)
	}
}
