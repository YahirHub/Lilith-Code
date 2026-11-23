package openai

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/lilith/li/internal/logx"
	"github.com/lilith/li/internal/providers"
	"github.com/lilith/li/internal/providers/commandcode"
)

type commandCodeEnvelope struct {
	Config         commandCodeConfig `json:"config"`
	Memory         string            `json:"memory"`
	Taste          string            `json:"taste"`
	Skills         any               `json:"skills"`
	PermissionMode string            `json:"permissionMode"`
	Params         commandCodeParams `json:"params"`
	ThreadID       string            `json:"threadId"`
}

type commandCodeConfig struct {
	WorkingDir    string `json:"workingDir"`
	Date          string `json:"date"`
	Environment   string `json:"environment"`
	Structure     []any  `json:"structure"`
	IsGitRepo     bool   `json:"isGitRepo"`
	CurrentBranch string `json:"currentBranch"`
	MainBranch    string `json:"mainBranch"`
	GitStatus     string `json:"gitStatus"`
	RecentCommits []any  `json:"recentCommits"`
}

type commandCodeParams struct {
	Model           string               `json:"model"`
	Messages        []commandCodeMessage `json:"messages"`
	Tools           []commandCodeTool    `json:"tools"`
	System          string               `json:"system"`
	MaxTokens       int                  `json:"max_tokens"`
	Stream          bool                 `json:"stream"`
	ReasoningEffort string               `json:"reasoning_effort,omitempty"`
}

type commandCodeMessage struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

type commandCodeTool struct {
	Type        string `json:"type"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	InputSchema any    `json:"input_schema"`
}

func buildCommandCodeEnvelope(req Request) commandCodeEnvelope {
	workingDir, err := os.Getwd()
	if err != nil || workingDir == "" {
		workingDir = "/"
	}
	var system []string
	messages := make([]commandCodeMessage, 0, len(req.Messages))
	for _, msg := range req.Messages {
		switch strings.ToLower(strings.TrimSpace(msg.Role)) {
		case "system":
			if strings.TrimSpace(msg.Content) != "" {
				system = append(system, msg.Content)
			}
		case "user":
			if msg.HasImages() {
				parts := make([]any, 0, len(msg.Parts)+1)
				if msg.Content != "" {
					parts = append(parts, map[string]any{"type": "text", "text": msg.Content})
				}
				for _, part := range msg.Parts {
					if part.Type == "image" && part.ImageData != "" {
						parts = append(parts, map[string]any{
							"type": "image",
							"source": map[string]any{
								"type": "base64", "media_type": part.ImageMime, "data": part.ImageData,
							},
						})
					}
				}
				messages = append(messages, commandCodeMessage{Role: "user", Content: parts})
			} else {
				messages = append(messages, commandCodeMessage{Role: "user", Content: msg.Content})
			}
		case "assistant":
			parts := make([]any, 0, 2+len(msg.ToolCalls))
			if msg.Content != "" {
				parts = append(parts, map[string]any{"type": "text", "text": msg.Content})
			}
			if msg.ReasoningContent != "" {
				parts = append(parts, map[string]any{"type": "reasoning", "text": msg.ReasoningContent})
			}
			for _, call := range msg.ToolCalls {
				input := decodeCommandCodeArguments(call.Function.Arguments)
				parts = append(parts, map[string]any{
					"type":       "tool-call",
					"toolCallId": call.ID,
					"toolName":   call.Function.Name,
					"input":      input,
				})
			}
			messages = append(messages, commandCodeMessage{Role: "assistant", Content: parts})
		case "tool":
			parts := []any{map[string]any{
				"type":       "tool-result",
				"toolCallId": msg.ToolCallID,
				"toolName":   msg.Name,
				"output": map[string]any{
					"type":  "text",
					"value": msg.Content,
				},
			}}
			messages = append(messages, commandCodeMessage{Role: "tool", Content: parts})
		}
	}

	maxTokens := commandCodeMaxTokens(req.Provider, req.Model)
	return commandCodeEnvelope{
		Config: commandCodeConfig{
			WorkingDir: workingDir, Date: time.Now().Format("2006-01-02"),
			Environment: commandCodeEnvironment(),
			Structure:   []any{}, RecentCommits: []any{},
		},
		Memory: "", Taste: "", Skills: nil, PermissionMode: "standard",
		Params: commandCodeParams{
			Model: req.Model, Messages: messages, Tools: convertCommandCodeTools(req.Tools),
			System: strings.Join(system, "\n\n"), MaxTokens: maxTokens, Stream: true,
			ReasoningEffort: strings.TrimSpace(req.ReasoningEffort),
		},
		ThreadID: commandCodeUUID(),
	}
}

func commandCodeMaxTokens(provider providers.Provider, modelID string) int {
	// /alpha/generate requires max_tokens. The gateway has a schema ceiling of
	// 200000, but some upstream routes reject values above the selected model's
	// real output window with the generic "Param Incorrect" error instead of
	// clamping them. Use the model's advertised output window when known; this
	// is a provider/model capability, not an additional Lilith policy limit.
	const gatewayMaxTokens = 200_000
	const unknownModelFallback = 131_072

	for _, model := range provider.Models {
		if model.ID != modelID {
			continue
		}
		enriched := providers.Enrich([]providers.Model{model})[0]
		if enriched.MaxOutputTokens > 0 {
			if enriched.MaxOutputTokens < gatewayMaxTokens {
				return enriched.MaxOutputTokens
			}
			return gatewayMaxTokens
		}
		if model.MaxContextTokens > 0 && model.MaxContextTokens < unknownModelFallback {
			return model.MaxContextTokens
		}
		if enriched.Name != "" && enriched.MaxContextTokens > 0 && enriched.MaxContextTokens < unknownModelFallback {
			return enriched.MaxContextTokens
		}
		return unknownModelFallback
	}
	return unknownModelFallback
}

func commandCodeEnvironment() string {
	platform := runtime.GOOS
	if platform == "windows" {
		platform = "win32"
	}
	arch := runtime.GOARCH
	switch arch {
	case "amd64":
		arch = "x64"
	case "386":
		arch = "ia32"
	}
	return platform + "-" + arch
}

func commandCodeUUID() string {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err == nil {
		raw[6] = (raw[6] & 0x0f) | 0x40
		raw[8] = (raw[8] & 0x3f) | 0x80
		return fmt.Sprintf("%x-%x-%x-%x-%x", raw[0:4], raw[4:6], raw[6:8], raw[8:10], raw[10:16])
	}
	return fmt.Sprintf("lilith-%d", time.Now().UnixNano())
}

func commandCodeProjectSlug(workingDir string) string {
	base := strings.ToLower(filepath.Base(filepath.Clean(strings.TrimSpace(workingDir))))
	var out strings.Builder
	separator := false
	for _, r := range base {
		isASCIIAlphaNum := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')
		if !isASCIIAlphaNum {
			if out.Len() > 0 {
				separator = true
			}
			continue
		}
		if separator && out.Len() > 0 {
			out.WriteByte('-')
		}
		separator = false
		out.WriteRune(r)
		if out.Len() >= 64 {
			break
		}
	}
	slug := strings.Trim(out.String(), "-")
	if slug == "" {
		return "lilith-code"
	}
	return slug
}

func decodeCommandCodeArguments(raw string) any {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return map[string]any{}
	}
	var value any
	if json.Unmarshal([]byte(raw), &value) == nil {
		return value
	}
	return raw
}

func convertCommandCodeTools(in []any) []commandCodeTool {
	out := make([]commandCodeTool, 0, len(in))
	for _, raw := range in {
		data, err := json.Marshal(raw)
		if err != nil {
			continue
		}
		var tool map[string]any
		if json.Unmarshal(data, &tool) != nil {
			continue
		}
		if typ, _ := tool["type"].(string); typ != "" && typ != "function" {
			continue
		}
		fn := tool
		if nested, ok := tool["function"].(map[string]any); ok {
			fn = nested
		}
		name, _ := fn["name"].(string)
		if strings.TrimSpace(name) == "" {
			continue
		}
		description, _ := fn["description"].(string)
		schema := fn["parameters"]
		if schema == nil {
			schema = fn["inputSchema"]
		}
		if schema == nil {
			schema = fn["input_schema"]
		}
		if schema == nil {
			schema = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		out = append(out, commandCodeTool{Type: "function", Name: name, Description: description, InputSchema: schema})
	}
	return out
}

func (c *Client) streamCommandCode(ctx context.Context, req Request, out *countingSink) error {
	envelope := buildCommandCodeEnvelope(req)
	body, err := json.Marshal(envelope)
	if err != nil {
		return err
	}
	key, err := c.resolveAPIKey(req.Provider)
	if err != nil {
		return err
	}
	if strings.TrimSpace(key) == "" {
		return errors.New("Command Code requiere una API key. Usa /login o COMMANDCODE_API_KEY")
	}

	for attempt := 0; attempt < 2; attempt++ {
		version := commandcode.ResolveVersion(ctx, c.HTTP, attempt > 0)
		endpoint := strings.TrimRight(req.Provider.BaseURL, "/") + "/alpha/generate"
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
		if err != nil {
			return err
		}
		httpReq.Header.Set("Content-Type", "application/json")
		httpReq.Header.Set("Accept", "text/event-stream, application/x-ndjson, application/json")
		httpReq.Header.Set("Authorization", "Bearer "+key)
		httpReq.Header.Set("x-command-code-version", version)
		httpReq.Header.Set("x-cli-environment", "production")
		httpReq.Header.Set("x-project-slug", commandCodeProjectSlug(envelope.Config.WorkingDir))
		for name, value := range req.Provider.Headers {
			httpReq.Header.Set(name, value)
		}

		resp, err := c.HTTP.Do(httpReq)
		if err != nil {
			return err
		}
		if resp.StatusCode >= 400 {
			data, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
			_ = resp.Body.Close()
			message := commandCodeHTTPError(resp.StatusCode, data, req.Model)
			if attempt == 0 && resp.StatusCode == http.StatusForbidden && commandCodeUpgradeRequired(data) {
				continue
			}
			return errors.New(message)
		}
		return c.consumeCommandCodeStream(ctx, resp.Body, out, envelope.Params.MaxTokens)
	}
	return errors.New("Command Code rechazó la versión de compatibilidad después de actualizarla")
}

func commandCodeUpgradeRequired(data []byte) bool {
	low := strings.ToLower(string(data))
	return strings.Contains(low, "upgrade_required") || strings.Contains(low, "upgrade required")
}

func commandCodeHTTPError(status int, data []byte, model string) string {
	message := strings.TrimSpace(string(data))
	var payload struct {
		Message string `json:"message"`
		Error   any    `json:"error"`
	}
	if json.Unmarshal(data, &payload) == nil {
		if strings.TrimSpace(payload.Message) != "" {
			message = payload.Message
		} else if object, ok := payload.Error.(map[string]any); ok {
			if text, ok := object["message"].(string); ok && strings.TrimSpace(text) != "" {
				message = text
			}
		} else if text, ok := payload.Error.(string); ok && strings.TrimSpace(text) != "" {
			message = text
		}
	}
	if message == "" {
		message = http.StatusText(status)
	}
	return fmt.Sprintf("HTTP %d Command Code: %s [model=%s]", status, message, model)
}

type commandCodeEvent struct {
	Type            string          `json:"type"`
	ID              string          `json:"id"`
	Text            string          `json:"text"`
	Delta           string          `json:"delta"`
	ToolName        string          `json:"toolName"`
	ToolCallID      string          `json:"toolCallId"`
	Input           json.RawMessage `json:"input"`
	Args            json.RawMessage `json:"args"`
	Arguments       json.RawMessage `json:"arguments"`
	Error           any             `json:"error"`
	Message         string          `json:"message"`
	FinishReason    string          `json:"finishReason"`
	RawFinishReason string          `json:"rawFinishReason"`
}

type commandCodePendingCall struct {
	call              ToolCall
	streamedArguments string
}

type commandCodeTraceEvent struct {
	Type       string `json:"type"`
	LineBytes  int    `json:"line_bytes"`
	DeltaBytes int    `json:"delta_bytes,omitempty"`
	InputBytes int    `json:"input_bytes,omitempty"`
	ToolName   string `json:"tool_name,omitempty"`
	HasID      bool   `json:"has_id,omitempty"`
}

type commandCodeTrace struct {
	EventCount         int
	InvalidJSONLines   int
	EventTypes         map[string]int
	RecentEvents       []commandCodeTraceEvent
	LastInvalidJSON    *logx.JSONInspection
	RequestedMaxTokens int
	FinishReason       string
}

type commandCodeDiagnosticSnapshot struct {
	Metadata    map[string]any
	Inspections map[string]logx.JSONInspection
}

type commandCodeDiagnosticError struct {
	cause error
	trace commandCodeDiagnosticSnapshot
}

func (e *commandCodeDiagnosticError) Error() string { return e.cause.Error() }
func (e *commandCodeDiagnosticError) Unwrap() error { return e.cause }

func (t *commandCodeTrace) observe(trimmed string, event commandCodeEvent) {
	if t.EventTypes == nil {
		t.EventTypes = map[string]int{}
	}
	t.EventCount++
	t.EventTypes[event.Type]++
	if event.Type == "finish" || event.Type == "finish-step" {
		reason := strings.TrimSpace(event.FinishReason)
		if reason == "" {
			reason = strings.TrimSpace(event.RawFinishReason)
		}
		if reason != "" {
			t.FinishReason = reason
		}
	}
	rawInput := event.Input
	if len(rawInput) == 0 {
		rawInput = event.Args
	}
	if len(rawInput) == 0 {
		rawInput = event.Arguments
	}
	id := event.ID
	if id == "" {
		id = event.ToolCallID
	}
	t.RecentEvents = append(t.RecentEvents, commandCodeTraceEvent{
		Type: event.Type, LineBytes: len(trimmed), DeltaBytes: len(event.Delta),
		InputBytes: len(rawInput), ToolName: event.ToolName, HasID: strings.TrimSpace(id) != "",
	})
	if len(t.RecentEvents) > 96 {
		copy(t.RecentEvents, t.RecentEvents[len(t.RecentEvents)-96:])
		t.RecentEvents = t.RecentEvents[:96]
	}
}

func (t *commandCodeTrace) observeInvalid(raw string) {
	t.InvalidJSONLines++
	inspection := logx.InspectJSON([]byte(raw))
	t.LastInvalidJSON = &inspection
}

func (t *commandCodeTrace) snapshot(pending map[string]*commandCodePendingCall, order []string, terminalSeen bool) commandCodeDiagnosticSnapshot {
	eventTypes := make(map[string]any, len(t.EventTypes))
	for eventType, count := range t.EventTypes {
		eventTypes[eventType] = count
	}
	recentEvents := make([]any, 0, len(t.RecentEvents))
	for _, event := range t.RecentEvents {
		recentEvents = append(recentEvents, map[string]any{
			"type": event.Type, "line_bytes": event.LineBytes, "delta_bytes": event.DeltaBytes,
			"input_bytes": event.InputBytes, "tool_name": event.ToolName, "has_id": event.HasID,
		})
	}
	metadata := map[string]any{
		"event_count":        t.EventCount,
		"invalid_json_lines": t.InvalidJSONLines,
		"event_types":        eventTypes,
		"recent_events":      recentEvents,
		"terminal_seen":      terminalSeen,
	}
	if t.RequestedMaxTokens > 0 {
		metadata["requested_max_tokens"] = t.RequestedMaxTokens
	}
	if t.FinishReason != "" {
		metadata["finish_reason"] = t.FinishReason
	}
	inspections := map[string]logx.JSONInspection{}
	if t.LastInvalidJSON != nil {
		inspections["last_invalid_stream_line"] = *t.LastInvalidJSON
	}
	toolsMeta := make([]any, 0, len(order))
	for _, id := range order {
		item := pending[id]
		if item == nil {
			continue
		}
		idx := item.call.Index
		toolsMeta = append(toolsMeta, map[string]any{
			"index": idx, "name": item.call.Function.Name,
			"streamed_argument_bytes": len(item.streamedArguments),
			"final_argument_bytes":    len(item.call.Function.Arguments),
		})
		if strings.TrimSpace(item.streamedArguments) != "" {
			inspections[fmt.Sprintf("tool_%d_streamed_arguments", idx)] = logx.InspectJSON([]byte(item.streamedArguments))
		}
		if strings.TrimSpace(item.call.Function.Arguments) != "" {
			inspections[fmt.Sprintf("tool_%d_final_arguments", idx)] = logx.InspectJSON([]byte(item.call.Function.Arguments))
		}
	}
	if len(toolsMeta) > 0 {
		metadata["tool_calls"] = toolsMeta
	}
	return commandCodeDiagnosticSnapshot{Metadata: metadata, Inspections: inspections}
}

func commandCodeTraceError(err error, trace *commandCodeTrace, pending map[string]*commandCodePendingCall, order []string, terminalSeen bool) error {
	if err == nil {
		return nil
	}
	return &commandCodeDiagnosticError{cause: err, trace: trace.snapshot(pending, order, terminalSeen)}
}

func commandCodeJSONObject(raw string) (string, map[string]json.RawMessage, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil, false
	}
	decode := func(candidate string) (string, map[string]json.RawMessage, bool) {
		var object map[string]json.RawMessage
		if json.Unmarshal([]byte(candidate), &object) != nil || object == nil {
			return "", nil, false
		}
		return candidate, object, true
	}
	if normalized, object, ok := decode(trimmed); ok {
		return normalized, object, true
	}
	repaired := escapeJSONStringControls(trimmed)
	return decode(repaired)
}

func commandCodeRawJSONObject(raw json.RawMessage) (string, map[string]json.RawMessage, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", nil, false
	}
	if trimmed[0] == '"' {
		var text string
		if json.Unmarshal(trimmed, &text) != nil {
			return "", nil, false
		}
		return commandCodeJSONObject(text)
	}
	return commandCodeJSONObject(string(trimmed))
}

// commandCodeToolArguments reconciles the redundant final tool-call payload
// with the JSON accumulated from tool-input-delta. The gateway normally sends
// the same object twice, but the redundant final object can arrive empty or incomplete after a
// complete streamed payload. Missing
// top-level fields are therefore filled from the streamed object instead of
// discarding arguments that Lilith already received and rendered.
func commandCodeToolArguments(raw json.RawMessage, streamed string) string {
	streamedJSON, streamedObject, streamedOK := commandCodeJSONObject(streamed)
	finalJSON, finalObject, finalOK := commandCodeRawJSONObject(raw)

	switch {
	case finalOK && streamedOK:
		changed := false
		for key, value := range streamedObject {
			if _, exists := finalObject[key]; exists {
				continue
			}
			finalObject[key] = value
			changed = true
		}
		if !changed {
			return finalJSON
		}
		if merged, err := json.Marshal(finalObject); err == nil {
			return string(merged)
		}
		return streamedJSON
	case finalOK:
		return finalJSON
	case streamedOK:
		return streamedJSON
	default:
		// Keep the raw streamed value so final validation can report a provider
		// truncation instead of silently degrading the call to {}.
		return strings.TrimSpace(streamed)
	}
}

func finalizeCommandCodeCalls(calls []ToolCall) ([]ToolCall, error) {
	if len(calls) == 0 {
		return nil, nil
	}
	out := append([]ToolCall(nil), calls...)
	for i := range out {
		raw := strings.TrimSpace(out[i].Function.Arguments)
		if raw == "" {
			out[i].Function.Arguments = "{}"
			continue
		}
		normalized, _, ok := commandCodeJSONObject(raw)
		if !ok {
			name := strings.TrimSpace(out[i].Function.Name)
			if name == "" {
				name = "tool"
			}
			return nil, fmt.Errorf("Command Code devolvió argumentos JSON incompletos para %s", name)
		}
		out[i].Function.Arguments = normalized
	}
	return out, nil
}

func (c *Client) consumeCommandCodeStream(ctx context.Context, body io.ReadCloser, out *countingSink, requestedMaxTokens ...int) error {
	defer body.Close()
	pending := map[string]*commandCodePendingCall{}
	trace := &commandCodeTrace{}
	if len(requestedMaxTokens) > 0 && requestedMaxTokens[0] > 0 {
		trace.RequestedMaxTokens = requestedMaxTokens[0]
	}
	order := []string{}
	thinkingActive := false
	terminalSeen := false

	ensureCall := func(id, name string) *commandCodePendingCall {
		if strings.TrimSpace(id) == "" {
			id = fmt.Sprintf("commandcode-tool-%d", len(order))
		}
		if item := pending[id]; item != nil {
			if name != "" {
				item.call.Function.Name = name
			}
			return item
		}
		item := &commandCodePendingCall{}
		item.call.ID = id
		item.call.Type = "function"
		item.call.Index = len(order)
		item.call.Function.Name = name
		pending[id] = item
		order = append(order, id)
		return item
	}
	snapshot := func() []ToolCall {
		calls := make([]ToolCall, 0, len(order))
		for _, id := range order {
			calls = append(calls, pending[id].call)
		}
		return calls
	}

	err := scanResponseLines(ctx, body, c.streamIdleTimeout(), func(line []byte) error {
		trimmed := strings.TrimSpace(string(line))
		if trimmed == "" || strings.HasPrefix(trimmed, ":") || trimmed == "[DONE]" {
			return nil
		}
		if strings.HasPrefix(trimmed, "data:") {
			trimmed = strings.TrimSpace(strings.TrimPrefix(trimmed, "data:"))
		}
		if trimmed == "" || trimmed == "[DONE]" {
			return nil
		}
		var event commandCodeEvent
		if json.Unmarshal([]byte(trimmed), &event) != nil || event.Type == "" {
			trace.observeInvalid(trimmed)
			return nil
		}
		trace.observe(trimmed, event)
		switch event.Type {
		case "reasoning-delta":
			delta := event.Text
			if delta == "" {
				delta = event.Delta
			}
			if delta != "" {
				out.send(Chunk{Thinking: delta})
				thinkingActive = true
			}
		case "reasoning-end":
			if thinkingActive {
				out.send(Chunk{ThinkingDone: true})
				thinkingActive = false
			}
		case "text-delta":
			if thinkingActive {
				out.send(Chunk{ThinkingDone: true})
				thinkingActive = false
			}
			delta := event.Text
			if delta == "" {
				delta = event.Delta
			}
			if delta != "" {
				out.send(Chunk{Delta: delta})
			}
		case "tool-input-start":
			ensureCall(event.ID, event.ToolName)
		case "tool-input-delta":
			item := ensureCall(event.ID, event.ToolName)
			item.streamedArguments += event.Delta
			item.call.Function.Arguments = item.streamedArguments
			out.send(Chunk{ToolCalls: snapshot(), Partial: true})
		case "tool-input-end":
			item := ensureCall(event.ID, event.ToolName)
			item.call.Function.Arguments = commandCodeToolArguments(nil, item.streamedArguments)
			out.send(Chunk{ToolCalls: snapshot(), Partial: true})
		case "tool-call":
			id := event.ToolCallID
			if id == "" {
				id = event.ID
			}
			item := ensureCall(id, event.ToolName)
			raw := event.Input
			if len(raw) == 0 {
				raw = event.Args
			}
			if len(raw) == 0 {
				raw = event.Arguments
			}
			fallback := item.streamedArguments
			if fallback == "" {
				fallback = item.call.Function.Arguments
			}
			item.call.Function.Arguments = commandCodeToolArguments(raw, fallback)
			out.send(Chunk{ToolCalls: snapshot(), Partial: true})
		case "finish", "finish-step":
			terminalSeen = true
			return errSSEDone
		case "error":
			message := event.Message
			if message == "" && event.Error != nil {
				data, _ := json.Marshal(event.Error)
				message = string(data)
			}
			if message == "" {
				message = "error desconocido"
			}
			return fmt.Errorf("Command Code: %s", message)
		}
		return nil
	})
	if err != nil && !errors.Is(err, errSSEDone) {
		return commandCodeTraceError(err, trace, pending, order, terminalSeen)
	}
	if !terminalSeen {
		return commandCodeTraceError(io.ErrUnexpectedEOF, trace, pending, order, terminalSeen)
	}
	if thinkingActive {
		out.send(Chunk{ThinkingDone: true})
	}
	if len(order) > 0 {
		calls, err := finalizeCommandCodeCalls(snapshot())
		if err != nil {
			if strings.EqualFold(trace.FinishReason, "length") {
				name := "tool"
				if first := pending[order[0]]; first != nil && strings.TrimSpace(first.call.Function.Name) != "" {
					name = first.call.Function.Name
				}
				err = fmt.Errorf("Command Code alcanzó el límite de salida del modelo/proveedor mientras generaba argumentos JSON para %s", name)
			}
			return commandCodeTraceError(err, trace, pending, order, terminalSeen)
		}
		out.send(Chunk{ToolCalls: calls})
	}
	return nil
}
