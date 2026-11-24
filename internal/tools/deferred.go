package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// ---------------------------------------------------------------------------
// Deferred tool loading (Claude Code Tool Search / ThowiLabs MCP pattern).
//
// A session starts with only the core tool schemas loaded. Every other
// registered tool is deferred: the model sees its name plus a one-line
// summary in the deferred-tools index (DeferredIndex) instead of its full
// schema, and activates it on demand with the tool_search meta-tool.
// Activation is additive for the rest of the session and appends in sorted
// order, so the request prefix stays stable for provider prompt caching.
// Select/SelectAvailable keep returning the full set for hosts that do not
// opt into deferred loading; InitialAvailable is the deferred-aware entry
// point used by the chat and the subagent runtime.
// ---------------------------------------------------------------------------

// CoreToolNames is the always-loaded set: the tools a coding session uses
// constantly, plus the tool_search meta-tool itself. Everything else in the
// registry starts deferred.
var CoreToolNames = []string{
	"shell", "read", "write", "edit", "glob", "grep",
	"skill", "question", "todowrite", "subagent", "tool_search",
}

var coreToolSet = func() map[string]bool {
	set := make(map[string]bool, len(CoreToolNames))
	for _, name := range CoreToolNames {
		set[name] = true
	}
	return set
}()

// IsCoreTool reports whether a tool belongs to the always-loaded core set.
func IsCoreTool(name string) bool { return coreToolSet[name] }

// IsDeferredTool reports whether a registered tool starts deferred.
func IsDeferredTool(name string) bool {
	if coreToolSet[name] {
		return false
	}
	_, ok := registry[name]
	return ok
}

// InitialAvailable returns the starting tool set for a session: the core
// tools whose runtime prerequisites are satisfied. Deferred tools join the
// set later through tool_search materialization.
func InitialAvailable(prompt string, env Env) []string {
	out := make([]string, 0, len(CoreToolNames))
	for _, name := range Names() {
		if !coreToolSet[name] {
			continue
		}
		d, ok := registry[name]
		if !ok || !availableInEnv(name, d, env) {
			continue
		}
		out = append(out, name)
	}
	return out
}

// ActiveSet builds the execution gate set for a session: everything already
// activated plus the core set, which is never gated.
func ActiveSet(activated []string) map[string]bool {
	set := make(map[string]bool, len(activated)+len(CoreToolNames))
	for _, name := range CoreToolNames {
		set[name] = true
	}
	for _, name := range activated {
		set[name] = true
	}
	return set
}

// DeferredToolError is the corrective error returned when the model calls a
// deferred tool before activating it: it names the exact recovery action
// instead of failing opaquely.
func DeferredToolError(name string) error {
	return fmt.Errorf("tool %s is deferred and not active in this session yet: call tool_search with names [%q] to activate it, then call %s again; do not guess its arguments", name, name, name)
}

// IndexEntry describes one dynamic (MCP) tool for the deferred index and
// for tool_search results. Schema is the full wire schema as JSON text; it
// is only consumed by tool_search, the index uses Name and Summary.
type IndexEntry struct {
	Name    string
	Summary string
	Schema  string
}

// deferredSummaries are the curated one-liners shown in the index for the
// built-in deferred tools. Keeping them hand-written (instead of truncating
// the full descriptions) keeps the index small and stable.
var deferredSummaries = map[string]string{
	"browser":              "Automate a real browser: navigate, click, type, read pages, screenshot",
	"code_context":         "Assemble a repository context pack for a symbol or file",
	"code_format_validate": "Check formatting validity of source files",
	"code_graph":           "Query the code graph (imports, calls, structure)",
	"code_intel_status":    "Status and health of the code-intelligence index",
	"code_references":      "Find references to a symbol across the repository",
	"code_scip_search":     "SCIP-based precise code search",
	"code_semantic":        "Semantic symbol search over the repository",
	"code_symbols":         "List symbols (functions, types, methods) in files",
	"code_validate":        "Validate source files with the code-intelligence engine",
	"confirm_write":        "Materialize a file stashed by a blocked write (confirm-XXXX code)",
	"create_goal":          "Create a durable goal for this chat thread",
	"extract_image_text":   "OCR: extract text from an image file",
	"get_goal":             "Read the current durable goal and its status",
	"gitzip":               "Export or import repository snapshots as zip archives",
	"goal_complete":        "Mark the durable goal complete with a final summary",
	"knowledge_read":       "Read a topic from the local knowledge base",
	"knowledge_search":     "Search the local knowledge base",
	"knowledge_topics":     "List the topics in the local knowledge base",
	"memory_read":          "Read the persistent memory file",
	"memory_write":         "Update the persistent memory file",
	"patch":                "Apply a unified diff patch to files",
	"plan_exit":            "Exit plan mode and present the plan for approval",
	"ssh_remote":           "Run commands and transfer files on vault SSH servers",
	"update_goal":          "Update the durable goal status (active/blocked)",
	"webfetch":             "Fetch a URL and return its content as readable text",
	"websearch":            "Search the web for current information",
}

func indexSummary(name string, d Definition) string {
	if s := strings.TrimSpace(deferredSummaries[name]); s != "" {
		return s
	}
	if s := strings.TrimSpace(d.PromptSnippet); s != "" {
		return s
	}
	desc := strings.TrimSpace(d.Description)
	if i := strings.Index(desc, ". "); i > 0 {
		desc = desc[:i]
	}
	return truncateIndexText(desc, 110)
}

func truncateIndexText(text string, max int) string {
	text = strings.Join(strings.Fields(text), " ")
	if len(text) <= max {
		return text
	}
	return strings.TrimSpace(text[:max]) + "…"
}

// DeferredIndex renders the cheap name+one-line index of every deferred
// tool available in env, plus the given dynamic (MCP) entries. It carries no
// schemas: the whole block costs a few hundred tokens regardless of how
// large the deferred schemas are. Returns "" when nothing is deferred.
func DeferredIndex(env Env, dynamic []IndexEntry) string {
	var lines []string
	for _, name := range Names() {
		if !IsDeferredTool(name) {
			continue
		}
		d, _ := registry[name]
		if !availableInEnv(name, d, env) {
			continue
		}
		lines = append(lines, "- "+name+": "+indexSummary(name, d))
	}
	for _, entry := range dynamic {
		name := strings.TrimSpace(entry.Name)
		if name == "" {
			continue
		}
		lines = append(lines, "- "+name+": "+truncateIndexText(entry.Summary, 110))
	}
	if len(lines) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("<deferred_tools>\n")
	b.WriteString("These tools exist but start deferred: only this index (name + one line) is loaded, not their schemas. To use one, call tool_search with its name (or a short query) to activate it; activation lasts for the rest of the session and its full schema then joins your tool set. Never guess a deferred tool's arguments.\n")
	b.WriteString(strings.Join(lines, "\n"))
	b.WriteString("\n</deferred_tools>")
	return b.String()
}

// maxToolSearchActivations caps how many tools one tool_search call may
// activate, mirroring the 3-5 references Claude Code's tool search returns
// (with headroom for exact name lists).
const maxToolSearchActivations = 8

type toolCandidate struct {
	name    string
	summary string
	schema  string
}

func deferredCandidates(env Env) []toolCandidate {
	var out []toolCandidate
	for _, name := range Names() {
		if !IsDeferredTool(name) {
			continue
		}
		d, _ := registry[name]
		if !availableInEnv(name, d, env) {
			continue
		}
		raw, err := json.Marshal(Schemas([]string{name})[0])
		if err != nil {
			continue
		}
		out = append(out, toolCandidate{name: name, summary: indexSummary(name, d), schema: string(raw)})
	}
	if env.DynamicIndex != nil {
		for _, entry := range env.DynamicIndex() {
			name := strings.TrimSpace(entry.Name)
			if name == "" {
				continue
			}
			out = append(out, toolCandidate{name: name, summary: truncateIndexText(entry.Summary, 110), schema: entry.Schema})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].name < out[j].name })
	return out
}

func init() {
	register(Definition{
		Name: "tool_search",
		Description: "Search the deferred tool index and activate tools for this session. Most of Lilith's tools start deferred: " +
			"only their names and one-line summaries (the deferred-tools index in the system prompt) are visible, not their schemas. " +
			"Pass `names` to activate exact tools, or `query` to activate the best-matching deferred tools. Activated tools join the " +
			"session's tool set from the next request and stay active; this call also returns their full schemas so you can call them " +
			"correctly right away. Activation is additive: it never removes tools. Do not call a deferred tool before activating it.",
		PromptSnippet: "Search the deferred index and activate tools (browser, ssh_remote, code-intel, MCP…) for this session",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"names": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Exact deferred tool names to activate, e.g. [\"browser\"] or [\"mcp__server__tool\"]."},
				"query": map[string]any{"type": "string", "description": "Short capability query matched against deferred tool names and summaries, e.g. \"ssh remote\" or \"web search\"."},
			},
		},
		Run: runToolSearch,
	})
}

func runToolSearch(_ context.Context, args map[string]any, env Env) (string, error) {
	query := strings.ToLower(strings.TrimSpace(str(args, "query")))
	var wanted []string
	if raw, ok := args["names"].([]any); ok {
		for _, item := range raw {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				wanted = append(wanted, strings.TrimSpace(s))
			}
		}
	}
	if query == "" && len(wanted) == 0 {
		return "", fmt.Errorf("tool_search needs a query or a names list: pass the exact deferred tool names to activate, or a short capability query")
	}

	candidates := deferredCandidates(env)
	byName := make(map[string]toolCandidate, len(candidates))
	for _, c := range candidates {
		byName[strings.ToLower(c.name)] = c
	}

	activated := make([]toolCandidate, 0, maxToolSearchActivations)
	seen := map[string]bool{}
	var notes []string
	activate := func(c toolCandidate) {
		if seen[c.name] || len(activated) >= maxToolSearchActivations {
			return
		}
		seen[c.name] = true
		activated = append(activated, c)
	}

	for _, name := range wanted {
		if c, ok := byName[strings.ToLower(name)]; ok {
			activate(c)
			continue
		}
		if IsCoreTool(name) {
			notes = append(notes, name+" is a core tool and already active")
			continue
		}
		if _, ok := Get(name); ok {
			notes = append(notes, name+" is registered but unavailable in this session")
			continue
		}
		notes = append(notes, name+" is not a known tool")
	}

	if query != "" {
		type scored struct {
			c     toolCandidate
			score int
		}
		var matches []scored
		for _, c := range candidates {
			score := 0
			lname := strings.ToLower(c.name)
			switch {
			case lname == query:
				score = 100
			case strings.HasPrefix(lname, query):
				score = 80
			case strings.Contains(lname, query):
				score = 60
			case strings.Contains(strings.ToLower(c.summary), query):
				score = 40
			}
			if score > 0 {
				matches = append(matches, scored{c, score})
			}
		}
		sort.Slice(matches, func(i, j int) bool {
			if matches[i].score != matches[j].score {
				return matches[i].score > matches[j].score
			}
			return matches[i].c.name < matches[j].c.name
		})
		for _, m := range matches {
			activate(m.c)
		}
	}

	if len(activated) == 0 {
		var b strings.Builder
		b.WriteString("tool_search activated nothing.")
		for _, note := range notes {
			b.WriteString(" " + note + ".")
		}
		b.WriteString(" Deferred tools available to activate:")
		names := make([]string, 0, len(candidates))
		for _, c := range candidates {
			names = append(names, c.name)
		}
		b.WriteString(" " + strings.Join(names, ", ") + ".")
		return b.String(), nil
	}

	activatedNames := make([]string, 0, len(activated))
	for _, c := range activated {
		activatedNames = append(activatedNames, c.name)
	}
	if env.Materialize != nil {
		env.Materialize(activatedNames)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Activated %d tool(s) for the rest of this session: %s.\n", len(activated), strings.Join(activatedNames, ", "))
	if env.Materialize != nil {
		b.WriteString("Their full schemas join your tool set from the next request; they are also reproduced below so you can call them correctly right away.\n")
	} else {
		b.WriteString("This host did not wire session activation, so use the schemas below for this turn only.\n")
	}
	for _, note := range notes {
		b.WriteString("note: " + note + ".\n")
	}
	for _, c := range activated {
		if c.schema == "" {
			continue
		}
		fmt.Fprintf(&b, "\n## %s\n%s\n", c.name, c.schema)
	}
	return b.String(), nil
}
