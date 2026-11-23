package openai

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/lilith/li/internal/providers"
)

// These tests pin the phase-3 routing: Client.Stream/do must reach each
// modelkit driver through the adapter with the provider's Transport, and
// driver errors must come back in Lilith's "HTTP <code>: <body>" shape.

func TestModelkitChatRouteEmitsPartialAndFinalToolCalls(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			t.Errorf("ruta inesperada: %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintln(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"edit","arguments":"{\"path\":\"a.go\""}}]},"finish_reason":null}]}`)
		fmt.Fprintln(w)
		fmt.Fprintln(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":",\"oldString\":\"x\"}"}}]},"finish_reason":null}]}`)
		fmt.Fprintln(w)
		fmt.Fprintln(w, `data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`)
		fmt.Fprintln(w)
		fmt.Fprintln(w, "data: [DONE]")
	}))
	defer server.Close()

	client := &Client{HTTP: server.Client()}
	chunks := collectChunks(client.Stream(context.Background(), Request{
		Provider: providers.Provider{ID: "test", BaseURL: server.URL, Auth: providers.AuthNone},
		Model:    "test",
		Messages: []Message{{Role: "user", Content: "hola"}},
		Stream:   true,
	}))

	var sawPartial, sawDone bool
	var final []ToolCall
	for _, chunk := range chunks {
		if chunk.Err != nil {
			t.Fatalf("error inesperado: %v", chunk.Err)
		}
		if chunk.Partial && len(chunk.ToolCalls) > 0 {
			sawPartial = true
		}
		if !chunk.Partial && len(chunk.ToolCalls) > 0 {
			final = chunk.ToolCalls
		}
		if chunk.Done {
			sawDone = true
		}
	}
	if !sawPartial || !sawDone {
		t.Fatalf("partial=%v done=%v chunks=%#v", sawPartial, sawDone, chunks)
	}
	if len(final) != 1 || final[0].ID != "call_1" || final[0].Function.Name != "edit" ||
		final[0].Function.Arguments != `{"path":"a.go","oldString":"x"}` {
		t.Fatalf("tool calls finales inesperadas: %+v", final)
	}
}

func TestModelkitAnthropicRoute(t *testing.T) {
	// No t.Parallel: t.Setenv no lo permite.

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" {
			t.Errorf("ruta inesperada: %s", r.URL.Path)
		}
		if r.Header.Get("x-api-key") != "sk-test" {
			t.Errorf("x-api-key inesperada: %q", r.Header.Get("x-api-key"))
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintln(w, `data: {"type":"message_start","message":{"id":"msg_1"}}`)
		fmt.Fprintln(w)
		fmt.Fprintln(w, `data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`)
		fmt.Fprintln(w)
		fmt.Fprintln(w, `data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hola"}}`)
		fmt.Fprintln(w)
		fmt.Fprintln(w, `data: {"type":"content_block_stop","index":0}`)
		fmt.Fprintln(w)
		fmt.Fprintln(w, `data: {"type":"message_delta","delta":{"stop_reason":"end_turn"}}`)
		fmt.Fprintln(w)
		fmt.Fprintln(w, `data: {"type":"message_stop"}`)
	}))
	defer server.Close()

	t.Setenv("LILITH_TEST_ANTHROPIC_KEY", "sk-test")
	client := &Client{HTTP: server.Client(), Dir: t.TempDir()}
	chunks := collectChunks(client.Stream(context.Background(), Request{
		Provider: providers.Provider{
			ID: "anthropic", BaseURL: server.URL, Auth: providers.AuthEnv, APIKeyEnv: "LILITH_TEST_ANTHROPIC_KEY",
			Transport: providers.TransportAnthropic,
			Models:    []providers.Model{{ID: "claude-test", MaxOutputTokens: 4096}},
		},
		Model:    "claude-test",
		Messages: []Message{{Role: "user", Content: "hola"}},
		Stream:   true,
	}))

	var text strings.Builder
	var sawDone bool
	for _, chunk := range chunks {
		if chunk.Err != nil {
			t.Fatalf("error inesperado: %v", chunk.Err)
		}
		text.WriteString(chunk.Delta)
		if chunk.Done {
			sawDone = true
		}
	}
	if text.String() != "hola" || !sawDone {
		t.Fatalf("text=%q done=%v chunks=%#v", text.String(), sawDone, chunks)
	}
}

func TestModelkitGeminiRoute(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Path, "/v1beta/models/gemini-test:streamGenerateContent") {
			t.Errorf("ruta inesperada: %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintln(w, `data: {"candidates":[{"content":{"parts":[{"text":"hola "}]}}]}`)
		fmt.Fprintln(w)
		fmt.Fprintln(w, `data: {"candidates":[{"content":{"parts":[{"text":"mundo"}]},"finishReason":"STOP"}]}`)
	}))
	defer server.Close()

	client := &Client{HTTP: server.Client()}
	chunks := collectChunks(client.Stream(context.Background(), Request{
		Provider: providers.Provider{ID: "google", BaseURL: server.URL, Auth: providers.AuthNone, Transport: providers.TransportGemini},
		Model:    "gemini-test",
		Messages: []Message{{Role: "user", Content: "hola"}},
		Stream:   true,
	}))

	var text strings.Builder
	var sawDone bool
	for _, chunk := range chunks {
		if chunk.Err != nil {
			t.Fatalf("error inesperado: %v", chunk.Err)
		}
		text.WriteString(chunk.Delta)
		if chunk.Done {
			sawDone = true
		}
	}
	if text.String() != "hola mundo" || !sawDone {
		t.Fatalf("text=%q done=%v", text.String(), sawDone)
	}
}

func TestModelkitResponsesRoute(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/responses" {
			t.Errorf("ruta inesperada: %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintln(w, `data: {"type":"response.output_text.delta","delta":"hola"}`)
		fmt.Fprintln(w)
		fmt.Fprintln(w, `data: {"type":"response.completed","response":{}}`)
	}))
	defer server.Close()

	client := &Client{HTTP: server.Client()}
	chunks := collectChunks(client.Stream(context.Background(), Request{
		Provider: providers.Provider{ID: "openai", BaseURL: server.URL, Auth: providers.AuthNone, Transport: providers.TransportResponses},
		Model:    "gpt-test",
		Messages: []Message{{Role: "user", Content: "hola"}},
		Stream:   true,
	}))

	var text strings.Builder
	var sawDone bool
	for _, chunk := range chunks {
		if chunk.Err != nil {
			t.Fatalf("error inesperado: %v", chunk.Err)
		}
		text.WriteString(chunk.Delta)
		if chunk.Done {
			sawDone = true
		}
	}
	if text.String() != "hola" || !sawDone {
		t.Fatalf("text=%q done=%v", text.String(), sawDone)
	}
}

func TestModelkitDriverErrorUsesLilithHTTPShape(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		fmt.Fprint(w, `{"error":{"message":"upstream caido"}}`)
	}))
	defer server.Close()

	client := &Client{HTTP: server.Client()}
	out := make(chan Chunk, 1)
	err := client.do(context.Background(), Request{
		Provider: providers.Provider{ID: "test", BaseURL: server.URL, Auth: providers.AuthNone, Transport: providers.TransportAnthropic},
		Model:    "claude-test",
		Messages: []Message{{Role: "user", Content: "hola"}},
		Stream:   true,
	}, &countingSink{out: out})
	if err == nil || !strings.HasPrefix(err.Error(), "HTTP 502: ") || !strings.Contains(err.Error(), "upstream caido") {
		t.Fatalf("se esperaba error con forma HTTP 502, obtuvo %v", err)
	}
	if !isTransientHTTP(err) {
		t.Fatalf("HTTP 502 debe seguir clasificando transitorio: %v", err)
	}
}
