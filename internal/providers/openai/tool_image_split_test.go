package openai

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/lilith/li/internal/providers"
)

func readCall() ToolCall {
	tc := ToolCall{ID: "call_1", Type: "function"}
	tc.Function.Name = "read"
	tc.Function.Arguments = `{"path":"shot.jpg"}`
	return tc
}

func TestExpandImageMessages(t *testing.T) {
	msgs := []Message{
		{Role: "assistant", ToolCalls: []ToolCall{readCall()}},
		{Role: "tool", ToolCallID: "call_1", Name: "read",
			Content: "[image jpeg, 3400000 bytes — attached as visual content]",
			Parts:   []ContentPart{ImagePart("image/jpeg", []byte{1, 2, 3})}},
		{Role: "user", Content: "gracias"},
	}
	out := ExpandImageMessages(msgs)
	if len(out) != 4 {
		t.Fatalf("expanded = %d messages, want 4: %+v", len(out), out)
	}
	toolMsg := out[1]
	if toolMsg.Role != "tool" || len(toolMsg.Parts) != 0 {
		t.Fatalf("tool message must stay text-only, got %+v", toolMsg)
	}
	raw, err := json.Marshal(toolMsg)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "image_url") {
		t.Fatalf("tool message JSON must not contain image_url: %s", raw)
	}
	var toolWire struct {
		Content any `json:"content"`
	}
	if err := json.Unmarshal(raw, &toolWire); err != nil {
		t.Fatal(err)
	}
	if _, isString := toolWire.Content.(string); !isString {
		t.Fatalf("tool content must be a plain string, got %T", toolWire.Content)
	}
	att := out[2]
	if att.Role != "user" || !att.HasImages() {
		t.Fatalf("attachments message must be a user message with the image, got %+v", att)
	}
	raw, err = json.Marshal(att)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"image_url"`) || !strings.Contains(string(raw), "data:image/jpeg;base64,") {
		t.Fatalf("attachments message lacks the image_url data URL: %s", raw)
	}
	if out[3].Role != "user" || out[3].Content != "gracias" {
		t.Fatalf("trailing user message changed: %+v", out[3])
	}
	// The caller's slice must not be mutated.
	if len(msgs[1].Parts) != 1 {
		t.Fatal("ExpandImageMessages mutated the input message parts")
	}
}

// End-to-end payload check on the generic (modelkit) route: a history
// whose tool result carries an image must reach the server as a
// text-only tool message followed by a user message with image_url —
// never as image_url inside the tool message (llama.cpp drops those).
func TestStreamPayloadToolImageSplit(t *testing.T) {
	t.Parallel()

	var captured []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			w.WriteHeader(http.StatusOK)
			return
		}
		captured, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintln(w, `data: {"choices":[{"delta":{"content":"ok"},"finish_reason":null}]}`)
		fmt.Fprintln(w)
		fmt.Fprintln(w, `data: {"choices":[{"delta":{},"finish_reason":"stop"}]}`)
		fmt.Fprintln(w)
		fmt.Fprintln(w, "data: [DONE]")
	}))
	defer server.Close()

	client := &Client{HTTP: server.Client()}
	chunks := collectChunks(client.Stream(context.Background(), Request{
		Provider: providers.Provider{ID: "test", BaseURL: server.URL, Auth: providers.AuthNone},
		Model:    "test",
		Messages: []Message{
			{Role: "assistant", ToolCalls: []ToolCall{readCall()}},
			{Role: "tool", ToolCallID: "call_1", Name: "read",
				Content: "[image jpeg — attached as visual content]",
				Parts:   []ContentPart{ImagePart("image/jpeg", []byte{1, 2, 3})}},
		},
		Stream: true,
	}))
	for _, chunk := range chunks {
		if chunk.Err != nil {
			t.Fatalf("error inesperado: %v", chunk.Err)
		}
	}

	var body struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(captured, &body); err != nil {
		t.Fatalf("payload no es JSON válido: %v (%s)", err, captured)
	}
	if len(body.Messages) != 3 {
		t.Fatalf("payload messages = %d, want 3: %s", len(body.Messages), captured)
	}
	toolMsg := body.Messages[1]
	if toolMsg.Role != "tool" {
		t.Fatalf("messages[1].role = %q, want tool", toolMsg.Role)
	}
	var toolContent string
	if err := json.Unmarshal(toolMsg.Content, &toolContent); err != nil {
		t.Fatalf("tool content must be a plain string, got %s", toolMsg.Content)
	}
	if strings.Contains(string(captured), `"role":"tool","content":[{"type":"image_url"`) {
		t.Fatalf("image_url nested in the tool message: %s", captured)
	}
	userMsg := body.Messages[2]
	if userMsg.Role != "user" || !strings.Contains(string(userMsg.Content), `"image_url"`) {
		t.Fatalf("messages[2] must be the user attachments message with image_url, got role=%q content=%s", userMsg.Role, userMsg.Content)
	}
}
