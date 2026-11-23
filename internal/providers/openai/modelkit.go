package openai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/ThowiLabs/modelkit"
	mkclient "github.com/ThowiLabs/modelkit/client"

	"github.com/lilith/li/internal/providers"
)

// This file is the phase-3 bridge between Lilith's provider client and the
// modelkit drivers. Since this migration, the generic route of Client.do
// (everything that is not the Codex subscription transport or the
// CommandCode native transport) is served by a modelkit driver selected
// from Provider.Transport:
//
//   - "" / TransportOpenAI: OpenAI Chat Completions, also used for every
//     OpenAI-compatible gateway (arbitrary BaseURL and headers).
//   - TransportResponses: OpenAI Responses API.
//   - TransportAnthropic: Anthropic Messages API.
//   - TransportGemini: Google Gemini generateContent.
//
// The adapter keeps Lilith's contracts on top of the drivers: API key
// resolution from the secrets store, the 300 s/900 s timeout policy of
// phase 2, inline <think> separation, Thinking/ThinkingDone transitions,
// partial tool-call snapshots for the TUI, a single final sanitized
// ToolCalls chunk, and error texts in Lilith's "HTTP <code>: <body>"
// shape so the retry classifiers in Stream/retry keep working unchanged.

// streamViaModelkit runs one generic-route attempt through a modelkit
// driver and translates its chunk stream into Lilith Chunks on out.
func (c *Client) streamViaModelkit(ctx context.Context, req Request, out *countingSink) error {
	driver, err := c.modelkitDriver(req)
	if err != nil {
		return err
	}
	mkReq := modelkit.Request{
		Model:    req.Model,
		Messages: toModelkitMessages(req.Messages),
		Tools:    toModelkitTools(req.Tools),
	}
	if req.Provider.Transport == providers.TransportAnthropic {
		// The Messages API rejects requests without max_tokens. Use the
		// catalogued output limit for the selected model when known; the
		// driver falls back to a conservative default otherwise. The chat
		// route deliberately keeps not sending it, as the legacy client
		// never did (several gateways mishandle it, see note 150).
		for _, m := range req.Provider.Models {
			if m.ID == req.Model && m.MaxOutputTokens > 0 {
				mkReq.MaxTokens = m.MaxOutputTokens
				break
			}
		}
	}

	dctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ch, err := driver.Stream(dctx, mkReq)
	if err != nil {
		return translateDriverError(err)
	}

	idle := c.streamIdleTimeout()
	var timer *time.Timer
	var timeout <-chan time.Time
	if idle > 0 {
		timer = time.NewTimer(idle)
		timeout = timer.C
		defer timer.Stop()
	}
	resetTimer := func() {
		if timer == nil {
			return
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(idle)
	}

	var parser reasoningStreamParser
	thinkingActive := false
	structuredSeen := false
	var calls []ToolCall

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timeout:
			cancel()
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("stream sin actividad durante %s", idle.Round(time.Second))
		case mk, ok := <-ch:
			if !ok {
				// Drivers always end with ChunkDone or ChunkError; a bare
				// close means the stream was cut.
				return errors.New("modelkit: stream closed without a terminal chunk")
			}
			resetTimer()
			switch mk.Kind {
			case modelkit.ChunkText:
				if err := emitReasoningPieces(ctx, out, parser.Feed(mk.Text), structuredSeen, &thinkingActive); err != nil {
					return err
				}
			case modelkit.ChunkReasoning:
				structuredSeen = true
				out.send(Chunk{Thinking: mk.Text})
				thinkingActive = true
			case modelkit.ChunkToolCall:
				if mk.ToolCall == nil {
					continue
				}
				if thinkingActive {
					out.send(Chunk{ThinkingDone: true})
					thinkingActive = false
				}
				calls = append(calls, ToolCall{
					ID:   mk.ToolCall.ID,
					Type: "function",
					Function: struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					}{Name: mk.ToolCall.Name, Arguments: mk.ToolCall.Arguments},
				})
				// Partial snapshot so the TUI can paint the call live; the
				// authoritative sanitized set goes out once at ChunkDone.
				snapshot := make([]ToolCall, len(calls))
				copy(snapshot, calls)
				out.send(Chunk{ToolCalls: snapshot, Partial: true})
			case modelkit.ChunkError:
				return translateDriverError(mk.Err)
			case modelkit.ChunkDone:
				if err := emitReasoningPieces(ctx, out, parser.Flush(), structuredSeen, &thinkingActive); err != nil {
					return err
				}
				if thinkingActive {
					out.send(Chunk{ThinkingDone: true})
					thinkingActive = false
				}
				if len(calls) > 0 {
					out.send(Chunk{ToolCalls: SanitizeToolCalls(calls)})
				}
				return nil
			}
		}
	}
}

// modelkitDriver builds the driver for the request's provider, resolving
// the API key exactly like the legacy client did.
func (c *Client) modelkitDriver(req Request) (modelkit.Driver, error) {
	p := req.Provider
	key, err := c.resolveAPIKey(p)
	if err != nil {
		return nil, err
	}
	headers := make(map[string]string, len(p.Headers))
	for k, v := range p.Headers {
		headers[k] = v
	}
	cfg := mkclient.Config{
		BaseURL:    p.BaseURL,
		Headers:    headers,
		HTTPClient: c.modelkitHTTPClient(),
	}
	if key != "" {
		if strings.TrimSpace(p.APIKeyHeader) == "" {
			// Protocol-native auth: Bearer for the OpenAI family,
			// x-api-key for Anthropic, x-goog-api-key for Gemini.
			cfg.APIKey = key
		} else {
			prefix := p.APIKeyPrefix
			if prefix == "" && strings.EqualFold(p.APIKeyHeader, "Authorization") {
				prefix = "Bearer "
			}
			headers[p.APIKeyHeader] = prefix + key
		}
	}
	if effort := strings.TrimSpace(req.ReasoningEffort); effort != "" {
		// The legacy chat route sent reasoning_effort as a top-level body
		// field; every modelkit driver merges ExtraBody the same way.
		cfg.ExtraBody = map[string]any{"reasoning_effort": effort}
	}
	switch p.Transport {
	case providers.TransportResponses:
		return mkclient.NewOpenAIResponses(cfg), nil
	case providers.TransportAnthropic:
		return mkclient.NewAnthropic(cfg), nil
	case providers.TransportGemini:
		return mkclient.NewGemini(cfg), nil
	default:
		return mkclient.NewOpenAICompatible(cfg), nil
	}
}

func (c *Client) modelkitHTTPClient() *http.Client {
	if c != nil && c.HTTP != nil {
		return c.HTTP
	}
	return nil
}

// translateDriverError rewrites modelkit HTTP errors into Lilith's
// historical "HTTP <code>: <body>" shape. Stream's retry classification
// (isTransientHTTP, IsReasoningContentCarryForwardError, reportProviderError)
// matches on that prefix, and the body excerpt rides along so the
// reasoning_content carry-forward detector keeps working.
func translateDriverError(err error) error {
	if err == nil {
		return nil
	}
	var httpErr *mkclient.HTTPError
	if errors.As(err, &httpErr) {
		return fmt.Errorf("HTTP %d: %s", httpErr.StatusCode, httpErr.Body)
	}
	return err
}

// toModelkitMessages converts Lilith messages to the common model,
// carrying multimodal parts and reasoning_content across.
func toModelkitMessages(msgs []Message) []modelkit.Message {
	out := make([]modelkit.Message, 0, len(msgs))
	for _, m := range msgs {
		mm := modelkit.Message{
			Role:       modelkit.Role(m.Role),
			Content:    m.Content,
			Reasoning:  m.ReasoningContent,
			ToolCallID: m.ToolCallID,
			Name:       m.Name,
		}
		for _, tc := range m.ToolCalls {
			mm.ToolCalls = append(mm.ToolCalls, modelkit.ToolCall{
				ID:        tc.ID,
				Name:      tc.Function.Name,
				Arguments: tc.Function.Arguments,
			})
		}
		for _, part := range m.Parts {
			mm.Parts = append(mm.Parts, modelkit.Part{
				Type:      part.Type,
				Text:      part.Text,
				ImageMime: part.ImageMime,
				ImageData: part.ImageData,
			})
		}
		out = append(out, mm)
	}
	return out
}

// toModelkitTools converts the wire tool schemas Lilith assembles
// ([]any of {"type":"function","function":{...}} objects) into ToolDefs.
func toModelkitTools(tools []any) []modelkit.ToolDef {
	out := make([]modelkit.ToolDef, 0, len(tools))
	for _, t := range tools {
		raw, err := json.Marshal(t)
		if err != nil {
			continue
		}
		var wire struct {
			Function *struct {
				Name        string          `json:"name"`
				Description string          `json:"description"`
				Parameters  json.RawMessage `json:"parameters"`
			} `json:"function"`
			Name        string          `json:"name"`
			Description string          `json:"description"`
			Parameters  json.RawMessage `json:"parameters"`
		}
		if err := json.Unmarshal(raw, &wire); err != nil {
			continue
		}
		switch {
		case wire.Function != nil && wire.Function.Name != "":
			out = append(out, modelkit.ToolDef{
				Name:        wire.Function.Name,
				Description: wire.Function.Description,
				Parameters:  wire.Function.Parameters,
			})
		case wire.Name != "":
			out = append(out, modelkit.ToolDef{
				Name:        wire.Name,
				Description: wire.Description,
				Parameters:  wire.Parameters,
			})
		}
	}
	return out
}
