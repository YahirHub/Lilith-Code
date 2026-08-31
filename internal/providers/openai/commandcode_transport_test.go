package openai

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lilith/li/internal/logx"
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
		Models: []providers.Model{{ID: "gpt-5.6-sol", MaxContextTokens: 200_000, MaxOutputTokens: 12_345}},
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
	if gotEnvelope.Params.System != "system one\n\nsystem two" || gotEnvelope.Params.MaxTokens != 12_345 || !gotEnvelope.Params.Stream || gotEnvelope.Params.ReasoningEffort != "high" {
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

func TestCommandCodeMaxTokensUsesModelOutputWindow(t *testing.T) {
	provider := providers.Provider{
		ID: commandcode.ID,
		Models: []providers.Model{{
			ID:               "xiaomi/mimo-v2.5-pro",
			MaxContextTokens: 1_000_000,
		}},
	}
	if got := commandCodeMaxTokens(provider, "xiaomi/mimo-v2.5-pro"); got != 131_072 {
		t.Fatalf("max_tokens MiMo = %d, se esperaba 131072", got)
	}
	request := Request{Provider: provider, Model: "xiaomi/mimo-v2.5-pro"}
	if got := buildCommandCodeEnvelope(request).Params.MaxTokens; got != 131_072 {
		t.Fatalf("envelope max_tokens = %d, se esperaba 131072", got)
	}
}

func TestCommandCodeMaxTokensUsesKnownOutputAndSafeUnknownFallback(t *testing.T) {
	provider := providers.Provider{Models: []providers.Model{{ID: "future/model", MaxContextTokens: 32_000, MaxOutputTokens: 8_192}}}
	if got := commandCodeMaxTokens(provider, "future/model"); got != 8_192 {
		t.Fatalf("max_tokens conocido = %d, se esperaba output 8192", got)
	}
	provider.Models[0].MaxOutputTokens = 0
	if got := commandCodeMaxTokens(provider, "future/model"); got != 32_000 {
		t.Fatalf("fallback por contexto = %d, se esperaba 32000", got)
	}
	provider.Models[0].MaxContextTokens = 0
	if got := commandCodeMaxTokens(provider, "future/model"); got != 131_072 {
		t.Fatalf("fallback desconocido = %d, se esperaba 131072", got)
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

func TestCommandCodeStreamPreservesStreamedArgumentsWhenFinalInputDropsFields(t *testing.T) {
	client := &Client{StreamIdleTimeout: time.Second, PartialResponseIdleTimeout: -1}
	out := make(chan Chunk, 16)
	sink := &countingSink{ctx: context.Background(), out: out}
	streamed := `{"path":"C:/Users/Admin/Desktop/asd/index.html","content":"<html>\n<body>ok</body>\n</html>"}`
	encode := func(event map[string]any) string {
		data, err := json.Marshal(event)
		if err != nil {
			t.Fatal(err)
		}
		return string(data) + "\n"
	}
	body := io.NopCloser(strings.NewReader(
		encode(map[string]any{"type": "tool-input-start", "id": "call-1", "toolName": "write_file"}) +
			encode(map[string]any{"type": "tool-input-delta", "id": "call-1", "delta": streamed}) +
			encode(map[string]any{"type": "tool-input-end", "id": "call-1"}) +
			encode(map[string]any{"type": "tool-call", "toolCallId": "call-1", "toolName": "write_file", "input": map[string]any{"content": "<html>\n<body>ok</body>\n</html>"}}) +
			encode(map[string]any{"type": "finish-step", "finishReason": "tool-calls"}) +
			encode(map[string]any{"type": "finish", "finishReason": "tool-calls"})))

	if err := client.consumeCommandCodeStream(context.Background(), body, sink); err != nil {
		t.Fatal(err)
	}
	close(out)

	var finalCalls []ToolCall
	for chunk := range out {
		if !chunk.Partial && len(chunk.ToolCalls) > 0 {
			finalCalls = chunk.ToolCalls
		}
	}
	if len(finalCalls) != 1 {
		t.Fatalf("tool calls finales = %#v", finalCalls)
	}
	var args map[string]any
	if err := json.Unmarshal([]byte(finalCalls[0].Function.Arguments), &args); err != nil {
		t.Fatal(err)
	}
	if args["path"] != "C:/Users/Admin/Desktop/asd/index.html" {
		t.Fatalf("path = %#v", args["path"])
	}
	if args["content"] != "<html>\n<body>ok</body>\n</html>" {
		t.Fatalf("content = %#v", args["content"])
	}
}

func TestCommandCodeStreamFinalizesToolInputEndWithoutToolCall(t *testing.T) {
	client := &Client{StreamIdleTimeout: time.Second, PartialResponseIdleTimeout: -1}
	out := make(chan Chunk, 16)
	sink := &countingSink{ctx: context.Background(), out: out}
	encode := func(event map[string]any) string {
		data, err := json.Marshal(event)
		if err != nil {
			t.Fatal(err)
		}
		return string(data) + "\n"
	}
	body := io.NopCloser(strings.NewReader(
		encode(map[string]any{"type": "tool-input-start", "id": "call-1", "toolName": "read_files"}) +
			encode(map[string]any{"type": "tool-input-delta", "id": "call-1", "delta": `{"path":"README.md"}`}) +
			encode(map[string]any{"type": "tool-input-end", "id": "call-1"}) +
			encode(map[string]any{"type": "finish-step", "finishReason": "tool-calls"})))

	if err := client.consumeCommandCodeStream(context.Background(), body, sink); err != nil {
		t.Fatal(err)
	}
	close(out)

	var finalCalls []ToolCall
	for chunk := range out {
		if !chunk.Partial && len(chunk.ToolCalls) > 0 {
			finalCalls = chunk.ToolCalls
		}
	}
	if len(finalCalls) != 1 || finalCalls[0].Function.Arguments != `{"path":"README.md"}` {
		t.Fatalf("tool calls finales = %#v", finalCalls)
	}
}

func TestCommandCodeStreamRejectsIncompleteLiveToolArguments(t *testing.T) {
	client := &Client{StreamIdleTimeout: time.Second, PartialResponseIdleTimeout: -1}
	out := make(chan Chunk, 16)
	sink := &countingSink{ctx: context.Background(), out: out}
	body := io.NopCloser(strings.NewReader(
		`{"type":"tool-input-start","id":"call-1","toolName":"write_file"}` + "\n" +
			`{"type":"tool-input-delta","id":"call-1","delta":"{\\\"path\\\":\\\"a.txt\\\",\\\"content\\\":"}` + "\n" +
			`{"type":"tool-input-end","id":"call-1"}` + "\n" +
			`{"type":"finish-step","finishReason":"tool-calls"}` + "\n"))

	err := client.consumeCommandCodeStream(context.Background(), body, sink)
	if err == nil || !strings.Contains(err.Error(), "argumentos JSON incompletos para write_file") {
		t.Fatalf("error = %v", err)
	}
}

func TestCommandCodeStreamExplainsLengthTruncation(t *testing.T) {
	client := &Client{StreamIdleTimeout: time.Second, PartialResponseIdleTimeout: -1}
	out := make(chan Chunk, 16)
	sink := &countingSink{ctx: context.Background(), out: out}
	body := io.NopCloser(strings.NewReader(
		`{"type":"tool-input-start","id":"call-1","toolName":"write_file"}` + "\n" +
			`{"type":"tool-input-delta","id":"call-1","delta":"{\\\"content\\\":\\\"unfinished"}` + "\n" +
			`{"type":"tool-input-end","id":"call-1"}` + "\n" +
			`{"type":"finish-step","finishReason":"length"}` + "\n"))

	err := client.consumeCommandCodeStream(context.Background(), body, sink, 1_000_000)
	if err == nil || !strings.Contains(err.Error(), "alcanzó el límite de salida del modelo/proveedor") {
		t.Fatalf("error = %v", err)
	}
}

func TestCommandCodeTerminalErrorWritesStructuralDiagnostic(t *testing.T) {
	t.Setenv(commandcode.VersionEnv, "9.9.9")
	dir := t.TempDir()
	if err := secrets.SetAPIKey(dir, commandcode.ID, "diagnostic-secret-key"); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-ndjson")
		emit := func(event map[string]any) {
			data, _ := json.Marshal(event)
			_, _ = fmt.Fprintln(w, string(data))
		}
		emit(map[string]any{"type": "tool-input-start", "id": "call-1", "toolName": "write_file"})
		emit(map[string]any{"type": "tool-input-delta", "id": "call-1", "delta": `{"path":"C:/Users/Admin/Desktop/asd/index.html","content":"private generated body`})
		emit(map[string]any{"type": "tool-input-end", "id": "call-1"})
		emit(map[string]any{"type": "finish-step", "finishReason": "tool-calls"})
	}))
	defer server.Close()

	provider := providers.Provider{
		ID: commandcode.ID, Name: commandcode.Name, BaseURL: server.URL,
		Auth: providers.AuthAPIKey, Transport: providers.TransportCommandCode,
	}
	client := &Client{HTTP: server.Client(), Dir: dir, StreamIdleTimeout: time.Second, PartialResponseIdleTimeout: -1}
	request := Request{
		Provider: provider,
		Model:    "xiaomi/mimo-v2.5-pro",
		Stream:   true,
		Messages: []Message{{Role: "user", Content: "private user prompt"}},
		Tools: []any{map[string]any{"type": "function", "function": map[string]any{
			"name": "write_file", "parameters": map[string]any{"type": "object"},
		}}},
	}
	var terminal error
	for chunk := range client.Stream(context.Background(), request) {
		if chunk.Err != nil {
			terminal = chunk.Err
		}
	}
	if terminal == nil || !strings.Contains(terminal.Error(), "argumentos JSON incompletos") {
		t.Fatalf("terminal error = %v", terminal)
	}
	if !logx.IsReported(terminal) {
		t.Fatal("terminal provider error should be marked as already diagnosed")
	}

	entries, err := os.ReadDir(filepath.Join(dir, logx.ErrorsDirName))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("diagnostic files = %d, want 1", len(entries))
	}
	data, err := os.ReadFile(filepath.Join(dir, logx.ErrorsDirName, entries[0].Name()))
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, forbidden := range []string{"diagnostic-secret-key", "private user prompt", "C:/Users/Admin/Desktop/asd/index.html", "private generated body"} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("diagnostic leaked %q:\n%s", forbidden, text)
		}
	}
	for _, want := range []string{`"provider.commandcode"`, `"tool_0_streamed_arguments"`, `"path"`, `"content"`, `"event_types"`, `"requested_max_tokens"`, `"finish_reason"`} {
		if !strings.Contains(text, want) {
			t.Fatalf("diagnostic missing %q:\n%s", want, text)
		}
	}
}
