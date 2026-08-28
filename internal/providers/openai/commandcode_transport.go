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
			messages = append(messages, commandCodeMessage{Role: "user", Content: msg.Content})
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

	maxTokens := 16_384
	for _, model := range req.Provider.Models {
		if model.ID == req.Model && model.MaxOutputTokens > 0 {
			maxTokens = model.MaxOutputTokens
			break
		}
	}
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
		return c.consumeCommandCodeStream(ctx, resp.Body, out)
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
	Type       string          `json:"type"`
	ID         string          `json:"id"`
	Text       string          `json:"text"`
	Delta      string          `json:"delta"`
	ToolName   string          `json:"toolName"`
	ToolCallID string          `json:"toolCallId"`
	Input      json.RawMessage `json:"input"`
	Args       json.RawMessage `json:"args"`
	Arguments  json.RawMessage `json:"arguments"`
	Error      any             `json:"error"`
	Message    string          `json:"message"`
}

type commandCodePendingCall struct {
	call ToolCall
}

func (c *Client) consumeCommandCodeStream(ctx context.Context, body io.ReadCloser, out *countingSink) error {
	defer body.Close()
	pending := map[string]*commandCodePendingCall{}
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
			return nil
		}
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
			item.call.Function.Arguments += event.Delta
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
			if len(raw) > 0 {
				if raw[0] == '"' {
					var text string
					if json.Unmarshal(raw, &text) == nil {
						item.call.Function.Arguments = text
					}
				} else {
					item.call.Function.Arguments = string(raw)
				}
			}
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
		return err
	}
	if !terminalSeen {
		return io.ErrUnexpectedEOF
	}
	if thinkingActive {
		out.send(Chunk{ThinkingDone: true})
	}
	if len(order) > 0 {
		out.send(Chunk{ToolCalls: SanitizeToolCalls(snapshot())})
	}
	return nil
}
