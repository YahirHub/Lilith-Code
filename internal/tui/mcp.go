package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/lilith/li/internal/tui/uikit"

	"github.com/lilith/li/internal/config"
	"github.com/lilith/li/internal/mcp"
	planstate "github.com/lilith/li/internal/plan"
	"github.com/lilith/li/internal/tools"
)

type mcpReadyMsg struct {
	runtime   *mcp.Runtime
	signature string
	errors    []error
}

func mcpConfigSignature(configs map[string]mcp.ServerConfig) string {
	if len(configs) == 0 {
		return ""
	}
	names := make([]string, 0, len(configs))
	for name := range configs {
		names = append(names, name)
	}
	sort.Strings(names)
	ordered := make([]mcp.ServerConfig, 0, len(names))
	for _, name := range names {
		cfg := configs[name]
		cfg.Name = name
		ordered = append(ordered, cfg)
	}
	b, _ := json.Marshal(ordered)
	return string(b)
}

// connectMCP refreshes Claude-compatible MCP connections asynchronously. It is
// called at startup and whenever the user returns from /config so accepting a
// previously-untrusted project takes effect without restarting Lilith.
func (m *ChatModel) connectMCP() uikit.Cmd {
	if m == nil || m.ctx == nil || m.mcpLoading {
		return nil
	}
	settings, _ := config.Load(m.ctx.ConfigDir)
	if !settings.ClaudeCompatibilityEnabled {
		if m.mcpRuntime != nil {
			_ = m.mcpRuntime.Close()
			m.mcpRuntime = nil
		}
		m.mcpSignature = ""
		return nil
	}
	trusted := config.IsProjectTrusted(settings, m.project)
	configs := mcp.LoadClaudeConfig(m.ctx.ConfigDir, m.project, trusted)
	// Configuración MCP propia de Lilith: la sección `mcp` de lilith.json
	// en su carpeta de configuración (esquema similar al de OpenCode) se
	// fusiona y gana en colisiones de nombre.
	mcp.Merge(configs, mcp.LoadLilithConfig(m.ctx.ConfigDir, m.project, trusted))
	mcp.Merge(configs, m.loadClaudePluginMCP())
	sig := mcpConfigSignature(configs)
	if sig == m.mcpSignature && m.mcpRuntime != nil {
		return nil
	}
	if sig == "" {
		if m.mcpRuntime != nil {
			_ = m.mcpRuntime.Close()
			m.mcpRuntime = nil
		}
		m.mcpSignature = ""
		return nil
	}
	m.mcpLoading = true
	base := m.sessionCtx
	if base == nil {
		base = context.Background()
	}
	return func() uikit.Msg {
		ctx, cancel := context.WithTimeout(base, 45*time.Second)
		defer cancel()
		rt := mcp.NewRuntime()
		errs := rt.Connect(ctx, configs)
		return mcpReadyMsg{runtime: rt, signature: sig, errors: errs}
	}
}

// mcpSchemas returns schemas only for the MCP tools the model has already
// activated through tool_search. At session start no MCP schema is sent at
// all — only the tool names ride in the deferred-tools index — so MCP cost
// grows with use instead of with the number of connected servers.
func (m *ChatModel) mcpSchemas(mode planstate.Mode) []any {
	if m == nil || m.mcpRuntime == nil || len(m.activeMCPTools) == 0 {
		return nil
	}
	return m.mcpRuntime.SchemasForNames(m.activeMCPTools, mode == planstate.Plan)
}

// activeToolGate snapshots the execution gate for the tools package: the
// tools active this turn plus the ones tool_search has materialized. It is
// nil while no tool set exists (schema-free greeting turns stay ungated).
func (m *ChatModel) activeToolGate() map[string]bool {
	if len(m.activeTools) == 0 && len(m.activeMCPTools) == 0 {
		return nil
	}
	names := append(append([]string(nil), m.activeTools...), m.activeMCPTools...)
	return tools.ActiveSet(names)
}

// dynamicToolIndex exposes the session's MCP tools to tool_search (with
// schemas, for activation results) — it is only invoked when tool_search
// actually runs, never on the per-request path.
func (m *ChatModel) dynamicToolIndex() []tools.IndexEntry {
	return m.mcpIndexEntries(true)
}

// mcpIndexEntries builds name+one-line entries for every connected MCP
// tool. With withSchema=false (the prompt index) no schema JSON is built.
func (m *ChatModel) mcpIndexEntries(withSchema bool) []tools.IndexEntry {
	if m == nil || m.mcpRuntime == nil {
		return nil
	}
	list := m.mcpRuntime.Tools()
	out := make([]tools.IndexEntry, 0, len(list))
	for _, t := range list {
		entry := tools.IndexEntry{Name: t.FullName, Summary: mcpOneLine(t.Description)}
		if withSchema {
			schema := t.InputSchema
			if schema == nil {
				schema = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			raw, err := json.Marshal(map[string]any{"type": "function", "function": map[string]any{"name": t.FullName, "description": t.Description, "parameters": schema}})
			if err == nil {
				entry.Schema = string(raw)
			}
		}
		out = append(out, entry)
	}
	return out
}

func mcpOneLine(description string) string {
	text := strings.Join(strings.Fields(description), " ")
	if len(text) > 110 {
		text = strings.TrimSpace(text[:110]) + "…"
	}
	return text
}

func (m *ChatModel) callMCP(ctx context.Context, mode planstate.Mode, name string, args map[string]any) (string, error) {
	if m == nil || m.mcpRuntime == nil || !m.mcpRuntime.Has(name) {
		return "", fmt.Errorf("MCP tool unavailable: %s", name)
	}
	if mode == planstate.Plan && !m.mcpRuntime.IsReadOnly(name) {
		return "", fmt.Errorf("Plan mode blocks MCP tool %s because the server does not advertise readOnlyHint", name)
	}
	return m.mcpRuntime.Call(ctx, name, args)
}

func formatMCPErrors(errs []error) string {
	if len(errs) == 0 {
		return ""
	}
	parts := make([]string, 0, len(errs))
	for _, err := range errs {
		if err != nil {
			parts = append(parts, err.Error())
		}
	}
	return strings.Join(parts, "; ")
}
