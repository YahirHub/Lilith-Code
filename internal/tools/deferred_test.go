package tools

import (
	"context"
	"strings"
	"testing"

	planstate "github.com/lilith/li/internal/plan"
)

func TestInitialAvailableIsCoreOnly(t *testing.T) {
	got := InitialAvailable("implementa la funcionalidad", Env{})
	if len(got) == 0 {
		t.Fatal("initial set must not be empty")
	}
	for _, name := range got {
		if !IsCoreTool(name) {
			t.Fatalf("initial set contains non-core tool %s: %v", name, got)
		}
	}
	joined := "," + strings.Join(got, ",") + ","
	for _, want := range []string{"shell", "read", "write", "edit", "glob", "grep", "todowrite", "tool_search"} {
		if !strings.Contains(joined, ","+want+",") {
			t.Fatalf("initial set missing core tool %s: %v", want, got)
		}
	}
	if len(got) > len(CoreToolNames) {
		t.Fatalf("initial set larger than the core set: %v", got)
	}
}

func TestInitialAvailablePlanModeIncludesQuestion(t *testing.T) {
	env := Env{Plan: planstate.NewManager(nil), AgentMode: planstate.Plan}
	got := InitialAvailable("planifica el cambio", env)
	joined := "," + strings.Join(got, ",") + ","
	if !strings.Contains(joined, ",question,") {
		t.Fatalf("plan-mode initial set must include question: %v", got)
	}
	for _, name := range got {
		if !IsCoreTool(name) {
			t.Fatalf("plan-mode initial set contains non-core tool %s: %v", name, got)
		}
	}
}

func TestDeferredIndexListsDeferredButNotCore(t *testing.T) {
	idx := DeferredIndex(Env{ConfigDir: t.TempDir()}, nil)
	for _, want := range []string{"<deferred_tools>", "- browser:", "- ssh_remote:", "- confirm_write:", "- webfetch:", "tool_search"} {
		if !strings.Contains(idx, want) {
			t.Fatalf("index missing %q:\n%s", want, idx)
		}
	}
	for _, notWant := range []string{"\n- shell:", "\n- read:", "\n- write:", "\n- tool_search:"} {
		if strings.Contains(idx, notWant) {
			t.Fatalf("index must not list core tool %q:\n%s", notWant, idx)
		}
	}
	// Without a ConfigDir, browser and ssh_remote are unavailable and must
	// stay out of the index.
	idx = DeferredIndex(Env{}, nil)
	if strings.Contains(idx, "- browser:") || strings.Contains(idx, "- ssh_remote:") {
		t.Fatalf("index listed unavailable tools:\n%s", idx)
	}
}

func TestToolSearchActivatesByNameAndReturnsSchema(t *testing.T) {
	var materialized []string
	env := Env{ConfigDir: t.TempDir(), Materialize: func(names []string) {
		materialized = append(materialized, names...)
	}}
	out, err := Execute(context.Background(), "tool_search", map[string]any{
		"names": []any{"browser"},
	}, env)
	if err != nil {
		t.Fatal(err)
	}
	if len(materialized) != 1 || materialized[0] != "browser" {
		t.Fatalf("materialized=%v; want [browser]", materialized)
	}
	if !strings.Contains(out, "Activated 1 tool(s)") || !strings.Contains(out, `"name":"browser"`) {
		t.Fatalf("tool_search output must carry the activated schema:\n%s", out)
	}
}

func TestToolSearchQueryMatching(t *testing.T) {
	var materialized []string
	env := Env{ConfigDir: t.TempDir(), Materialize: func(names []string) {
		materialized = append(materialized, names...)
	}}
	if _, err := Execute(context.Background(), "tool_search", map[string]any{"query": "ssh"}, env); err != nil {
		t.Fatal(err)
	}
	if len(materialized) != 1 || materialized[0] != "ssh_remote" {
		t.Fatalf("query ssh materialized=%v; want [ssh_remote]", materialized)
	}

	materialized = nil
	if _, err := Execute(context.Background(), "tool_search", map[string]any{"query": "zip"}, env); err != nil {
		t.Fatal(err)
	}
	if len(materialized) != 1 || materialized[0] != "gitzip" {
		t.Fatalf("query zip materialized=%v; want [gitzip]", materialized)
	}
}

func TestToolSearchNoMatchListsCandidates(t *testing.T) {
	materialized := []string{}
	env := Env{ConfigDir: t.TempDir(), Materialize: func(names []string) {
		materialized = append(materialized, names...)
	}}
	out, err := Execute(context.Background(), "tool_search", map[string]any{"query": "xyzzy-nada"}, env)
	if err != nil {
		t.Fatal(err)
	}
	if len(materialized) != 0 {
		t.Fatalf("no-match search materialized %v", materialized)
	}
	if !strings.Contains(out, "activated nothing") || !strings.Contains(out, "browser") {
		t.Fatalf("no-match output must list candidates:\n%s", out)
	}
}

func TestToolSearchRequiresQueryOrNames(t *testing.T) {
	_, err := Execute(context.Background(), "tool_search", map[string]any{}, Env{})
	if err == nil || !strings.Contains(err.Error(), "query or a names list") {
		t.Fatalf("expected corrective error, got %v", err)
	}
}

func TestDeferredGateBlocksUntilActivated(t *testing.T) {
	ctx := context.Background()
	gated := Env{ConfigDir: t.TempDir(), ActiveTools: ActiveSet(nil)}
	_, err := Execute(ctx, "browser", map[string]any{"action": "status"}, gated)
	if err == nil || !strings.Contains(err.Error(), "deferred") || !strings.Contains(err.Error(), "tool_search") {
		t.Fatalf("deferred call must fail with the corrective activation error, got %v", err)
	}

	open := Env{ConfigDir: t.TempDir(), ActiveTools: ActiveSet([]string{"browser"})}
	_, err = Execute(ctx, "browser", map[string]any{"action": "definitely-invalid"}, open)
	if err != nil && strings.Contains(err.Error(), "is deferred and not active") {
		t.Fatalf("activated tool still gated: %v", err)
	}

	// Core tools are never gated, even with an empty activation set.
	core := Env{Root: t.TempDir(), ActiveTools: ActiveSet(nil)}
	if _, err := Execute(ctx, "glob", map[string]any{"pattern": "*.go"}, core); err != nil {
		t.Fatalf("core tool glob must not be gated: %v", err)
	}

	// A nil gate (hosts on the full set) never blocks.
	if _, err := Execute(ctx, "browser", map[string]any{"action": "definitely-invalid"}, Env{ConfigDir: t.TempDir()}); err != nil && strings.Contains(err.Error(), "is deferred and not active") {
		t.Fatalf("nil gate must not block: %v", err)
	}
}

func TestMCPGateBlocksUntilActivated(t *testing.T) {
	ctx := context.Background()
	dynamic := func(context.Context, string, map[string]any) (string, error) { return "mcp-ok", nil }

	gated := Env{ActiveTools: ActiveSet(nil), DynamicTool: dynamic}
	_, err := Execute(ctx, "mcp__srv__do", map[string]any{}, gated)
	if err == nil || !strings.Contains(err.Error(), "tool_search") {
		t.Fatalf("MCP call must be gated until activation, got %v", err)
	}

	open := Env{ActiveTools: ActiveSet([]string{"mcp__srv__do"}), DynamicTool: dynamic}
	out, err := Execute(ctx, "mcp__srv__do", map[string]any{}, open)
	if err != nil || out != "mcp-ok" {
		t.Fatalf("activated MCP call failed: out=%q err=%v", out, err)
	}
}

func TestToolSearchActivatesMCPFromDynamicIndex(t *testing.T) {
	var materialized []string
	env := Env{
		Materialize: func(names []string) { materialized = append(materialized, names...) },
		DynamicIndex: func() []IndexEntry {
			return []IndexEntry{{Name: "mcp__srv__do", Summary: "Do a remote thing", Schema: `{"type":"function","function":{"name":"mcp__srv__do"}}`}}
		},
	}
	out, err := Execute(context.Background(), "tool_search", map[string]any{
		"names": []any{"mcp__srv__do"},
	}, env)
	if err != nil {
		t.Fatal(err)
	}
	if len(materialized) != 1 || materialized[0] != "mcp__srv__do" {
		t.Fatalf("materialized=%v; want [mcp__srv__do]", materialized)
	}
	if !strings.Contains(out, `"name":"mcp__srv__do"`) && !strings.Contains(out, `"name": "mcp__srv__do"`) {
		t.Fatalf("tool_search output must carry the MCP schema:\n%s", out)
	}
	idx := DeferredIndex(Env{}, env.DynamicIndex())
	if !strings.Contains(idx, "- mcp__srv__do: Do a remote thing") {
		t.Fatalf("index must list MCP tools by name:\n%s", idx)
	}
}

func TestActiveSetIncludesCoreAndActivations(t *testing.T) {
	set := ActiveSet([]string{"browser", "mcp__srv__do"})
	for _, want := range []string{"shell", "tool_search", "browser", "mcp__srv__do"} {
		if !set[want] {
			t.Fatalf("ActiveSet missing %s", want)
		}
	}
	if set["ssh_remote"] {
		t.Fatal("ActiveSet must not include non-activated deferred tools")
	}
}
