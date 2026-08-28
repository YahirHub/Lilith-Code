package openai

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/lilith/li/internal/providers"
	"github.com/lilith/li/internal/providers/commandcode"
	"github.com/lilith/li/internal/secrets"
)

func TestCommandCodeNativeTransportBuildsEnvelopeAndStreamsTools(t *testing.T) {
	t.Setenv(commandcode.VersionEnv, "9.9.9")
	dir := t.TempDir()
	if err := secrets.SetAPIKey(dir, commandcode.ID, "secret"); err != nil {
		t.Fatal(err)
	}

	workingDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	expectedProjectSlug := commandCodeProjectSlug(workingDir)
	var gotEnvelope commandCodeEnvelope
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/alpha/generate" {
			t.Errorf("path = %q", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer secret" {
			t.Errorf("Authorization = %q", got)
		}
		if got := r.Header.Get("x-command-code-version"); got != "9.9.9" {
			t.Errorf("version = %q", got)
		}
		if got := r.Header.Get("x-project-slug"); got != expectedProjectSlug {
			t.Errorf("project slug = %q, want %q", got, expectedProjectSlug)
		}
		if err := json.NewDecoder(r.Body).Decode(&gotEnvelope); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		emit := func(event map[string]any) {
			data, _ := json.Marshal(event)
			_, _ = fmt.Fprintf(w, "data: %s\n", data)
		}
		emit(map[string]any{"type": "reasoning-delta", "text": "plan"})
		emit(map[string]any{"type": "reasoning-end"})
		emit(map[string]any{"type": "tool-input-start", "id": "call-1", "toolName": "read_files"})
		emit(map[string]any{"type": "tool-input-delta", "id": "call-1", "delta": `{"path":`})
		emit(map[string]any{"type": "tool-input-delta", "id": "call-1", "delta": `"README.md"}`})
		emit(map[string]any{"type": "tool-call", "toolCallId": "call-1", "toolName": "read_files", "input": map[string]any{"path": "README.md"}})
		emit(map[string]any{"type": "finish", "finishReason": "tool_calls"})
	}))
	defer server.Close()

	provider := providers.Provider{
		ID: commandcode.ID, Name: commandcode.Name, BaseURL: server.URL,
		Auth: providers.AuthAPIKey, Transport: providers.TransportCommandCode,
		Models: []providers.Model{{ID: "gpt-5.6-sol", MaxOutputTokens: 12345}},
	}
	client := &Client{HTTP: server.Client(), Dir: dir, StreamIdleTimeout: time.Second, PartialResponseIdleTimeout: -1}
	call := ToolCall{ID: "old-call", Type: "function"}
	call.Function.Name = "write_file"
	call.Function.Arguments = `{"path":"a.txt"}`
	request := Request{
		Provider: provider, Model: "gpt-5.6-sol", Stream: true,
		Messages: []Message{
			{Role: "system", Content: "system one"},
			{Role: "system", Content: "system two"},
			{Role: "user", Content: "hola"},
			{Role: "assistant", Content: "prev", ReasoningContent: "thought", ToolCalls: []ToolCall{call}},
			{Role: "tool", ToolCallID: "old-call", Name: "write_file", Content: "ok"},
		},
		Tools: []any{map[string]any{"type": "function", "function": map[string]any{
			"name": "read_files", "description": "read", "parameters": map[string]any{"type": "object"},
		}}},
		ReasoningEffort: "high",
	}

	var thinking strings.Builder
	var finalCalls []ToolCall
	var sawPartial bool
	var done bool
	for chunk := range client.Stream(context.Background(), request) {
		if chunk.Err != nil {
			t.Fatal(chunk.Err)
		}
		thinking.WriteString(chunk.Thinking)
		if chunk.Partial && len(chunk.ToolCalls) > 0 {
			sawPartial = true
		}
		if !chunk.Partial && len(chunk.ToolCalls) > 0 {
			finalCalls = chunk.ToolCalls
		}
		if chunk.Done {
			done = true
		}
	}
	if !done || thinking.String() != "plan" || !sawPartial {
		t.Fatalf("stream done=%v thinking=%q partial=%v", done, thinking.String(), sawPartial)
	}
	if len(finalCalls) != 1 || finalCalls[0].ID != "call-1" || finalCalls[0].Function.Name != "read_files" || finalCalls[0].Function.Arguments != `{"path":"README.md"}` {
		t.Fatalf("tool calls = %#v", finalCalls)
	}
	if gotEnvelope.Params.System != "system one\n\nsystem two" || gotEnvelope.Params.MaxTokens != 12345 || !gotEnvelope.Params.Stream || gotEnvelope.Params.ReasoningEffort != "high" {
		t.Fatalf("params = %#v", gotEnvelope.Params)
	}
	if gotEnvelope.ThreadID == "" {
		t.Fatal("threadId vacío")
	}
	if len(gotEnvelope.Params.Tools) != 1 || gotEnvelope.Params.Tools[0].Name != "read_files" {
		t.Fatalf("tools = %#v", gotEnvelope.Params.Tools)
	}
	if len(gotEnvelope.Params.Messages) != 3 {
		t.Fatalf("messages = %#v", gotEnvelope.Params.Messages)
	}
}

func TestCommandCodeStreamRequiresTerminalEvent(t *testing.T) {
	t.Setenv(commandcode.VersionEnv, "9.9.9")
	dir := t.TempDir()
	_ = secrets.SetAPIKey(dir, commandcode.ID, "secret")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("data: {\"type\":\"text-delta\",\"text\":\"partial\"}\n"))
	}))
	defer server.Close()
	client := &Client{HTTP: server.Client(), Dir: dir, StreamIdleTimeout: time.Second, PartialResponseIdleTimeout: -1}
	provider := providers.Provider{ID: commandcode.ID, BaseURL: server.URL, Auth: providers.AuthAPIKey, Transport: providers.TransportCommandCode}
	out := make(chan Chunk, 8)
	sink := &countingSink{ctx: context.Background(), out: out}
	err := client.streamCommandCode(context.Background(), Request{Provider: provider, Model: "gpt-5.6-sol", Stream: true}, sink)
	if err == nil {
		t.Fatal("se esperaba error por EOF sin finish/finish-step")
	}
}

func TestCommandCodeStreamAcceptsLegacyFinishStep(t *testing.T) {
	client := &Client{StreamIdleTimeout: time.Second, PartialResponseIdleTimeout: -1}
	out := make(chan Chunk, 8)
	sink := &countingSink{ctx: context.Background(), out: out}
	body := io.NopCloser(strings.NewReader("data: {\"type\":\"text-delta\",\"text\":\"ok\"}\n" +
		"data: {\"type\":\"finish-step\"}\n"))
	if err := client.consumeCommandCodeStream(context.Background(), body, sink); err != nil {
		t.Fatalf("finish-step legacy: %v", err)
	}
}
