// Package client contains streaming drivers for the major LLM wire
// protocols, all emitting modelkit's common Chunk stream and accumulating
// tool calls through toolstream + partialjson — the architecture OpenCode
// uses in packages/ai/src/protocols:
//
//   - OpenAIChat:        POST /chat/completions (SSE, tool_calls[].index)
//   - OpenAICompatible:  same protocol, arbitrary baseURL/headers
//   - OpenAIResponses:   POST /responses (output_item / function_call events)
//   - Anthropic:         POST /v1/messages (content_block / input_json_delta)
//   - Gemini:            POST /v1beta/models/{model}:streamGenerateContent
package client

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"modelkit"
)

// Config configures a driver.
type Config struct {
	// BaseURL is the API base, e.g. "https://api.openai.com/v1".
	BaseURL string
	// APIKey is sent with the protocol's native auth header
	// (Authorization: Bearer for OpenAI-family, x-api-key for Anthropic,
	// x-goog-api-key for Gemini) unless Headers already set it.
	APIKey string
	// Headers are extra headers sent with every request.
	Headers map[string]string
	// ExtraBody is merged into the request JSON body (top level). Useful
	// for OpenAI-compatible gateways with vendor extensions.
	ExtraBody map[string]any
	// HTTPClient, when nil, is http.DefaultClient.
	HTTPClient *http.Client
}

func (c Config) httpClient() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return http.DefaultClient
}

func (c Config) base() string { return strings.TrimRight(c.BaseURL, "/") }

// post issues a streaming POST and returns the response (status < 300) or an
// error carrying the response body excerpt.
func (c Config) post(ctx context.Context, url string, body any, auth map[string]string) (*http.Response, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	for k, v := range auth {
		req.Header.Set(k, v)
	}
	for k, v := range c.Headers {
		req.Header.Set(k, v)
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		defer resp.Body.Close()
		excerpt, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("modelkit: POST %s: %s: %s", url, resp.Status, strings.TrimSpace(string(excerpt)))
	}
	return resp, nil
}

// scanSSE dispatches each SSE event's joined data payload to fn until EOF
// or fn returns false.
func scanSSE(r io.Reader, fn func(data string) bool) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	var data strings.Builder
	flush := func() bool {
		if data.Len() == 0 {
			return true
		}
		payload := data.String()
		data.Reset()
		return fn(payload)
	}
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			if !flush() {
				return
			}
			continue
		}
		if strings.HasPrefix(line, "data:") {
			payload := strings.TrimPrefix(line, "data:")
			payload = strings.TrimPrefix(payload, " ")
			if data.Len() > 0 {
				data.WriteByte('\n')
			}
			data.WriteString(payload)
		}
	}
	flush()
}

// stream runs fn in a goroutine feeding out; fn emits chunks and returns the
// terminal finish reason. Errors become ChunkError.
func stream(ctx context.Context, fn func(out chan<- modelkit.Chunk) string) (<-chan modelkit.Chunk, error) {
	out := make(chan modelkit.Chunk, 32)
	go func() {
		defer close(out)
		finish := fn(out)
		select {
		case out <- modelkit.Chunk{Kind: modelkit.ChunkDone, FinishReason: finish}:
		case <-ctx.Done():
		}
	}()
	return out, nil
}

func emit(ctx context.Context, out chan<- modelkit.Chunk, c modelkit.Chunk) bool {
	select {
	case out <- c:
		return true
	case <-ctx.Done():
		return false
	}
}

func emitErr(ctx context.Context, out chan<- modelkit.Chunk, err error) {
	emit(ctx, out, modelkit.Chunk{Kind: modelkit.ChunkError, Err: err})
}

// toolParameters returns the tool's JSON Schema, defaulting to an empty
// object schema.
func toolParameters(t modelkit.ToolDef) json.RawMessage {
	if len(t.Parameters) > 0 {
		return json.RawMessage(t.Parameters)
	}
	return json.RawMessage(`{"type":"object","properties":{}}`)
}

// parseArgsObject parses tool-call arguments into a value for protocols
// that embed arguments as objects (Anthropic tool_use, Gemini functionCall).
func parseArgsObject(args string) any {
	if strings.TrimSpace(args) == "" {
		return map[string]any{}
	}
	var v any
	if err := json.Unmarshal([]byte(args), &v); err == nil {
		return v
	}
	return map[string]any{"_raw": args}
}
