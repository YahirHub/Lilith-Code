package client

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ThowiLabs/modelkit"
)

func TestOpenAIChatStreamingToolCall(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/chat/completions") {
			t.Errorf("path=%s", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer test-key" {
			t.Errorf("auth=%q", got)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Hi \"}}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_1\",\"function\":{\"name\":\"edit\",\"arguments\":\"{\\\"path\\\":\\\"a.go\\\",\"}}]}}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"function\":{\"arguments\":\"\\\"old\\\":\\\"x\\\"}\"}}]}}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	d := NewOpenAIChat(Config{BaseURL: srv.URL + "/v1", APIKey: "test-key"})
	ch, err := d.Stream(context.Background(), modelkit.Request{
		Model:    "test-model",
		Messages: []modelkit.Message{{Role: modelkit.RoleUser, Content: "hi"}},
		Tools:    []modelkit.ToolDef{{Name: "edit", Description: "edit", Parameters: []byte(`{"type":"object"}`)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	text, _, calls, err := modelkit.Collect(ch)
	if err != nil {
		t.Fatal(err)
	}
	if text != "Hi " {
		t.Fatalf("text=%q", text)
	}
	if len(calls) != 1 || calls[0].Name != "edit" || !strings.Contains(calls[0].Arguments, `"old":"x"`) {
		t.Fatalf("calls=%+v", calls)
	}
}

func TestAnthropicStreamingToolCall(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("x-api-key"); got != "k" {
			t.Errorf("x-api-key=%q", got)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"tool_use\",\"id\":\"toolu_1\",\"name\":\"edit\",\"input\":{}}}\n\n")
		fmt.Fprint(w, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"{\\\"path\\\":\"}}\n\n")
		fmt.Fprint(w, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"\\\"a.go\\\"}\"}}\n\n")
		fmt.Fprint(w, "event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n")
		fmt.Fprint(w, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
	}))
	defer srv.Close()

	d := NewAnthropic(Config{BaseURL: srv.URL, APIKey: "k"})
	ch, err := d.Stream(context.Background(), modelkit.Request{
		Model:    "claude-test",
		Messages: []modelkit.Message{{Role: modelkit.RoleUser, Content: "hi"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _, calls, err := modelkit.Collect(ch)
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 || calls[0].ID != "toolu_1" || !strings.Contains(calls[0].Arguments, `"a.go"`) {
		t.Fatalf("calls=%+v", calls)
	}
}

func TestGeminiFunctionCall(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Path, ":streamGenerateContent") {
			t.Errorf("path=%s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"ok \"},{\"functionCall\":{\"name\":\"read\",\"args\":{\"path\":\"x.go\"}}}]}}]}\n\n")
	}))
	defer srv.Close()

	d := NewGemini(Config{BaseURL: srv.URL, APIKey: "k"})
	ch, err := d.Stream(context.Background(), modelkit.Request{
		Model:    "gemini-test",
		Messages: []modelkit.Message{{Role: modelkit.RoleUser, Content: "hi"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	text, _, calls, err := modelkit.Collect(ch)
	if err != nil {
		t.Fatal(err)
	}
	if text != "ok " || len(calls) != 1 || calls[0].Name != "read" || calls[0].ID == "" {
		t.Fatalf("text=%q calls=%+v", text, calls)
	}
}

func TestResponsesStreamingToolCall(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"type\":\"response.output_item.added\",\"item\":{\"type\":\"function_call\",\"id\":\"item_1\",\"call_id\":\"call_1\",\"name\":\"edit\",\"arguments\":\"\"}}\n\n")
		fmt.Fprint(w, "data: {\"type\":\"response.function_call_arguments.delta\",\"item_id\":\"item_1\",\"delta\":\"{\\\"path\\\":\"}\n\n")
		fmt.Fprint(w, "data: {\"type\":\"response.function_call_arguments.delta\",\"item_id\":\"item_1\",\"delta\":\"\\\"a.go\\\"}\"}\n\n")
		fmt.Fprint(w, "data: {\"type\":\"response.output_item.done\",\"item\":{\"type\":\"function_call\",\"id\":\"item_1\",\"call_id\":\"call_1\",\"name\":\"edit\",\"arguments\":\"{\\\"path\\\":\\\"a.go\\\"}\"}}\n\n")
		fmt.Fprint(w, "data: {\"type\":\"response.completed\",\"response\":{}}\n\n")
	}))
	defer srv.Close()

	d := NewOpenAIResponses(Config{BaseURL: srv.URL + "/v1", APIKey: "k"})
	ch, err := d.Stream(context.Background(), modelkit.Request{
		Model:    "gpt-test",
		Messages: []modelkit.Message{{Role: modelkit.RoleUser, Content: "hi"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _, calls, err := modelkit.Collect(ch)
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 || calls[0].ID != "call_1" || !strings.Contains(calls[0].Arguments, `"a.go"`) {
		t.Fatalf("calls=%+v", calls)
	}
}
