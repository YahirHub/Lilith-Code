// Package tools implements the tool-call surface of Lilith. The generic
// tool set mirrors OpenCode's canonical tools (shell, read, edit, write,
// patch, glob, grep, webfetch, websearch, question, todowrite, skill,
// subagent) alongside Lilith's own tools (ssh_remote, gitzip, browser,
// code_intel_*, goal_*, knowledge_*, memory_* and the MCP runtime). Sessions
// start with only the core tool schemas loaded; the rest are deferred and
// activated on demand through the tool_search meta-tool (deferred.go), the
// pattern Claude Code's Tool Search and the ThowiLabs MCP use. Every call
// passes through tool-input repair (repair.go) before it is validated or
// executed.
package tools

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/lilith/li/internal/agents"
	"github.com/lilith/li/internal/codeintel"
	ligoal "github.com/lilith/li/internal/goal"
	"github.com/lilith/li/internal/interaction"
	"github.com/lilith/li/internal/knowledge"
	"github.com/lilith/li/internal/media"
	planstate "github.com/lilith/li/internal/plan"
	"github.com/lilith/li/internal/skills"
	litodo "github.com/lilith/li/internal/todo"
)

// Env is the execution environment handed to every tool.
type Env struct {
	// Root is the project directory; every path is resolved inside it.
	Root string
	// CodeIntel is the repository-aware syntax/semantic engine shared by the session.
	CodeIntel *codeintel.Manager
	// ConfigDir is Lilith's global configuration directory (~/.li). Tools
	// that depend on user configuration (for example web_search) use it
	// without exposing secrets to the model.
	ConfigDir string
	// ModelID identifies the model that will receive this turn's results.
	ModelID string
	// VisionCapable reports whether the active model accepts image input
	// (models.SupportsVision). Capability-aware tools use it to decide
	// between real multimodal delivery and explicit text fallbacks.
	VisionCapable bool
	// AttachMedia, when set, receives media produced by a tool (for example
	// an image loaded by read_files) so the host can deliver it to the model
	// as real multimodal content parts instead of a text placeholder.
	AttachMedia func(media.Attachment)
	// Materialize adds tool names to the active set (used by tool_search).
	Materialize func(names []string)
	// Skills is the already-discovered skill catalog for this session. Skill
	// tools never scan arbitrary user locations on their own.
	Skills []skills.Skill
	// Agents is the discovered Claude-compatible subagent catalog.
	Agents []agents.Agent
	// RunAgent starts/resumes one isolated subagent. The tools package owns only
	// the wire contract; the runtime callback is supplied by the chat/subagent
	// host to avoid coupling the registry to provider/session implementations.
	RunAgent func(ctx context.Context, req AgentRequest) (AgentResult, error)
	// Todos is the session-local authoritative task plan used by todo_write.
	Todos *litodo.Manager
	// Plan is the session-local Build/Plan/Goal mode state used by plan-specific tools.
	Plan *planstate.Manager
	// Goal is the durable Codex-style objective bound to this chat thread.
	Goal *ligoal.Manager
	// Knowledge is the process-wide read-only reference base. Its index remains
	// lazy and independent from project files and Agent Skills.
	Knowledge *knowledge.Base
	// MemoryDir is set only when persistent memory is enabled for the current
	// main/subagent context. Dedicated memory tools are hidden otherwise.
	MemoryDir string
	// AgentMode is the mode snapshotted for THIS turn. It intentionally differs
	// from Plan.Mode() when the user presses Tab while a turn is running.
	AgentMode planstate.Mode
	// ToolVisible is an optional capability filter applied consistently to lazy
	// selection, tool_search materialization and direct execution. Plan mode uses
	// it as a hard read-only ceiling rather than relying on prompt obedience.
	ToolVisible func(name string, def Definition) bool
	// BeforeTool/AfterTool host Claude-compatible lifecycle hooks without
	// coupling the registry to settings or the TUI. BeforeTool may replace args.
	BeforeTool func(ctx context.Context, name string, args map[string]any) (map[string]any, error)
	AfterTool  func(ctx context.Context, name string, args map[string]any, output string, runErr error) (string, error)
	// ValidateTool performs argument-aware runtime policy checks immediately
	// before execution (for example the Plan-mode shell allowlist).
	ValidateTool func(name string, def Definition, args map[string]any) error
	// RequestSecret asks the local TUI for a masked value. The value bypasses the
	// model, tool arguments, transcript and session persistence.
	RequestSecret func(ctx context.Context, secretKind interaction.SecretKind, title, message string, confirm bool, minLength int) (string, error)
	// Confirm asks the local user before a sensitive action.
	Confirm func(ctx context.Context, title, message string) (bool, error)
	// Approve exposes scoped decisions for SSH: once, this process session, or
	// always for the current project. Other confirmation flows keep using Confirm.
	Approve func(ctx context.Context, title, message, approvalKey string) (interaction.ApprovalDecision, error)
	// DynamicTool executes schemas supplied outside the static registry (MCP).
	// It is consulted only for unknown names, keeping built-in policy explicit.
	DynamicTool func(ctx context.Context, name string, args map[string]any) (string, error)
	// ActiveTools, when non-nil, is the session's activated tool set used to
	// gate deferred tools: a registered deferred tool (or an MCP tool) that is
	// not in the set is rejected with the corrective DeferredToolError so the
	// model activates it through tool_search first. Core tools are never
	// gated. Nil disables the gate (hosts that always load the full set).
	ActiveTools map[string]bool
	// DynamicIndex lists the dynamic (MCP) tools of this session for the
	// deferred index and for tool_search matching/activation. Nil means the
	// host exposes no dynamic tools.
	DynamicIndex func() []IndexEntry
}

// Definition describes one callable tool.
type Definition struct {
	Name        string
	Description string
	// PromptSnippet is the short one-line description included in the system
	// prompt when this tool is active. The full Description already travels in
	// the tool schema, so keeping this short avoids paying for the same text twice.
	PromptSnippet string
	// PromptGuidelines are concise usage rules that only enter the prompt while
	// this tool is active. This mirrors pi.dev's promptSnippet/promptGuidelines
	// pattern and keeps lazy tool selection useful for prompt tokens too.
	PromptGuidelines []string
	// Parameters is a JSON Schema object.
	Parameters any
	// Mutating marks tools that write files or run commands.
	Mutating bool
	// Available dynamically hides a tool when its prerequisites are not met.
	// A hidden tool is omitted from lazy discovery and rejected if a model
	// nevertheless tries to call it. Nil means always available.
	Available func(env Env) bool
	Run       func(ctx context.Context, args map[string]any, env Env) (string, error)
}

var registry = map[string]Definition{}
var order []string

func register(d Definition) {
	registry[d.Name] = d
	order = append(order, d.Name)
	sort.Strings(order)
}

// Get returns a tool definition by name.
func Get(name string) (Definition, bool) {
	d, ok := registry[name]
	return d, ok
}

// Names returns every registered tool name, sorted.
func Names() []string { return append([]string(nil), order...) }

func availableInEnv(name string, d Definition, env Env) bool {
	if d.Available != nil && !d.Available(env) {
		return false
	}
	if env.ToolVisible != nil && !env.ToolVisible(name, d) {
		return false
	}
	return true
}

// PromptInfo returns compact prompt metadata for the active tool set. Unknown
// tools and empty snippets are ignored; guidelines are de-duplicated while
// preserving tool order.
func PromptInfo(names []string) (toolLines []string, guidelines []string) {
	seenGuideline := map[string]bool{}
	for _, name := range names {
		d, ok := registry[name]
		if !ok {
			continue
		}
		if snippet := strings.TrimSpace(d.PromptSnippet); snippet != "" {
			toolLines = append(toolLines, name+": "+snippet)
		}
		for _, guideline := range d.PromptGuidelines {
			g := strings.TrimSpace(guideline)
			if g == "" || seenGuideline[g] {
				continue
			}
			seenGuideline[g] = true
			guidelines = append(guidelines, g)
		}
	}
	return toolLines, guidelines
}

// Schema is the OpenAI-compatible wire shape of a tool.
type Schema struct {
	Type     string `json:"type"`
	Function struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Parameters  any    `json:"parameters"`
	} `json:"function"`
}

// Schemas converts the given tool names into wire schemas, skipping unknowns.
func Schemas(names []string) []Schema {
	out := make([]Schema, 0, len(names))
	for _, n := range names {
		d, ok := registry[n]
		if !ok {
			continue
		}
		var s Schema
		s.Type = "function"
		s.Function.Name = d.Name
		s.Function.Description = d.Description
		s.Function.Parameters = d.Parameters
		out = append(out, s)
	}
	return out
}

// Execute runs a tool by name with decoded arguments.
func Execute(ctx context.Context, name string, args map[string]any, env Env) (out string, err error) {
	defer func() {
		recordToolDiagnostic(name, args, env, out, err)
	}()
	if args == nil {
		args = map[string]any{}
	}
	d, ok := registry[name]
	if !ok {
		if env.DynamicTool != nil && strings.HasPrefix(name, "mcp__") {
			if env.ActiveTools != nil && !env.ActiveTools[name] {
				return "", DeferredToolError(name)
			}
			if env.BeforeTool != nil {
				updated, err := env.BeforeTool(ctx, name, args)
				if err != nil {
					return "", err
				}
				if updated != nil {
					args = updated
				}
			}
			out, runErr := env.DynamicTool(ctx, name, args)
			if env.AfterTool != nil {
				updated, hookErr := env.AfterTool(ctx, name, args, out, runErr)
				if hookErr != nil {
					return updated, hookErr
				}
				out = updated
			}
			return out, runErr
		}
		return "", fmt.Errorf("unknown tool: %s", name)
	}
	if !availableInEnv(name, d, env) {
		return "", fmt.Errorf("tool unavailable: %s", name)
	}
	if env.ActiveTools != nil && IsDeferredTool(name) && !env.ActiveTools[name] {
		return "", DeferredToolError(name)
	}
	// Tool-input repair runs for every call before hooks, policy validation
	// and execution; a required parameter that is still missing or empty
	// afterwards yields a corrective error the model can act on, not a bare
	// engine failure.
	args = RepairToolArgs(d, args)
	if missing := MissingRequired(d, args); len(missing) > 0 {
		return "", CorrectiveArgError(d, missing)
	}
	if env.BeforeTool != nil {
		updated, err := env.BeforeTool(ctx, name, args)
		if err != nil {
			return "", err
		}
		if updated != nil {
			args = updated
		}
	}
	if env.ValidateTool != nil {
		if err := env.ValidateTool(name, d, args); err != nil {
			return "", err
		}
	}
	out, runErr := d.Run(ctx, args, env)
	if env.AfterTool != nil {
		updated, hookErr := env.AfterTool(ctx, name, args, out, runErr)
		if hookErr != nil {
			return updated, hookErr
		}
		out = updated
	}
	return out, runErr
}

// -----------------------------------------------------------------------------
// Tool selection. Select/SelectAvailable keep the historical contract (the
// full registered set) for hosts that do not opt into deferred loading. The
// chat and the subagent runtime instead start from InitialAvailable (core
// set only, deferred.go) and grow the set additively through tool_search
// materialization. Per-tool availability (Available hooks, ToolVisible
// policy) filters what a given runtime may call in both worlds.
// -----------------------------------------------------------------------------

var directChatPattern = regexp.MustCompile(`(?i)^\s*(hola|hello|hi|hey|buenas( (dias|días|tardes|noches))?|gracias|thanks|thank you|ok(ay)?|vale|entendido|perfecto|listo|adios|adiós|bye)[!.?…\s]*$`)

// IsDirectChat reports a pure greeting/acknowledgement.
func IsDirectChat(prompt string) bool {
	return directChatPattern.MatchString(prompt)
}

// Select returns the complete registered set. Deferred-aware hosts use
// InitialAvailable instead; Select remains for callers that explicitly want
// the full catalog.
func Select(prompt string) []string {
	return Names()
}

// SelectAvailable returns the full set minus tools whose runtime
// prerequisites are not satisfied. This is the path used by the chat.
func SelectAvailable(prompt string, env Env) []string {
	names := Select(prompt)
	out := make([]string, 0, len(names))
	for _, name := range names {
		d, ok := registry[name]
		if !ok || !availableInEnv(name, d, env) {
			continue
		}
		out = append(out, name)
	}
	return out
}

// FilterAvailable defensively removes tools that became unavailable after the
// turn started (for example because a search credential was disabled).
func FilterAvailable(names []string, env Env) []string {
	out := make([]string, 0, len(names))
	for _, name := range names {
		d, ok := registry[name]
		if !ok || !availableInEnv(name, d, env) {
			continue
		}
		out = append(out, name)
	}
	return out
}

// WithSkillTools is kept for call-site compatibility: the `skill` tool is
// part of the always-visible set, so no bootstrap additions are needed.
func WithSkillTools(names []string, hasSkills bool) []string {
	return names
}

func str(args map[string]any, key string) string {
	if v, ok := args[key]; ok {
		if s, ok := v.(string); ok {
			return s
		}
		if v != nil {
			return fmt.Sprint(v)
		}
	}
	return ""
}
