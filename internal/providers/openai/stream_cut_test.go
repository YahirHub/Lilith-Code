package openai

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lilith/li/internal/providers"
)

// cutServer answers every chat request with one partial delta and then
// closes the stream without the terminal [DONE] marker, like a backend
// that dies mid-generation (OOM on an oversized image, container kill).
func cutServer(t *testing.T, calls *atomic.Int32, succeedFrom int32) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/chat/completions" {
			w.WriteHeader(http.StatusOK)
			return
		}
		attempt := calls.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintln(w, `data: {"choices":[{"delta":{"content":"Lo que veo: "},"finish_reason":null}]}`)
		fmt.Fprintln(w)
		if attempt >= succeedFrom {
			fmt.Fprintln(w, `data: {"choices":[{"delta":{"content":"una foto."},"finish_reason":null}]}`)
			fmt.Fprintln(w)
			fmt.Fprintln(w, `data: {"choices":[{"delta":{},"finish_reason":"stop"}]}`)
			fmt.Fprintln(w)
			fmt.Fprintln(w, "data: [DONE]")
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func TestStreamCutAfterPartialSurfacesTerminalError(t *testing.T) {
	t.Parallel()

	var calls atomic.Int32
	server := cutServer(t, &calls, 1<<30) // never succeeds

	client := &Client{HTTP: server.Client()}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	chunks := collectChunks(client.Stream(ctx, Request{
		Provider: providers.Provider{ID: "test", BaseURL: server.URL, Auth: providers.AuthNone},
		Model:    "test",
		Messages: []Message{{Role: "user", Content: "describe la imagen"}},
		Stream:   true,
	}))

	if got := calls.Load(); got != 2 {
		t.Fatalf("attempts = %d, want 2 (initial + one bounded retry)", got)
	}
	var termErr error
	for _, chunk := range chunks {
		if chunk.Err != nil {
			termErr = chunk.Err
		}
	}
	if termErr == nil {
		t.Fatalf("no terminal error chunk: the cut was swallowed by retries (chunks=%#v)", chunks)
	}
	if !errors.Is(termErr, io.ErrUnexpectedEOF) {
		t.Fatalf("terminal error = %v, want it to wrap io.ErrUnexpectedEOF", termErr)
	}
	if !strings.Contains(termErr.Error(), "se cortó") {
		t.Fatalf("terminal error must tell the user the answer was cut mid-way, got: %v", termErr)
	}
}

func TestStreamCutOnceThenSuccessRecovers(t *testing.T) {
	t.Parallel()

	var calls atomic.Int32
	server := cutServer(t, &calls, 2) // first attempt cuts, second completes

	client := &Client{HTTP: server.Client()}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	chunks := collectChunks(client.Stream(ctx, Request{
		Provider: providers.Provider{ID: "test", BaseURL: server.URL, Auth: providers.AuthNone},
		Model:    "test",
		Messages: []Message{{Role: "user", Content: "describe la imagen"}},
		Stream:   true,
	}))

	if got := calls.Load(); got != 2 {
		t.Fatalf("attempts = %d, want 2", got)
	}
	var sawDone, sawReset bool
	for _, chunk := range chunks {
		if chunk.Err != nil {
			t.Fatalf("error inesperado: %v", chunk.Err)
		}
		if chunk.Done {
			sawDone = true
		}
		if chunk.Retry != nil && chunk.Retry.Reset {
			sawReset = true
		}
	}
	if !sawDone {
		t.Fatal("the recovered attempt must finish with Done")
	}
	if !sawReset {
		t.Fatal("the retry must carry Retry.Reset so the TUI discards the cut partial")
	}
}
