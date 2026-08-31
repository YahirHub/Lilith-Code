package tui

import (
	"strings"
	"testing"

	planstate "github.com/lilith/li/internal/plan"
	"github.com/lilith/li/internal/providers/openai"
)

func TestAdaptiveGuidanceStartsEmptyAndLeavesSystemPromptUntouched(t *testing.T) {
	m := newInputTestChat(t)
	m.history = []openai.Message{{Role: "user", Content: "crea index.html"}}
	m.turnProvider = "test"
	m.turnModel = "modelo"
	m.activeTools = []string{"create_file", "str_replace", "run_terminal_command"}

	clean := m.prepareRequestMessages(planstate.Build)
	if len(clean) < 2 {
		t.Fatalf("prepared messages=%d", len(clean))
	}
	cleanSystem := clean[0].Content
	if m.observeAdaptiveToolUse("run_terminal_command", `{"command":"go test ./..."}`, "shell: bash\nexit_code: 0") {
		t.Fatal("a valid tool call must not activate guidance")
	}
	if m.guidanceByModel != nil {
		t.Fatalf("clean models should not allocate adaptive state: %#v", m.guidanceByModel)
	}
	for _, msg := range clean {
		if strings.Contains(msg.Content, "<adaptive_model_guidance>") {
			t.Fatalf("clean model must receive no adaptive guidance: %#v", clean)
		}
	}

	m.observeAdaptiveToolResult("create_file", "error: empty path")
	guided := m.prepareRequestMessages(planstate.Build)
	if guided[0].Content != cleanSystem {
		t.Fatalf("adaptive guidance must not rewrite the cacheable system prompt\n--- clean ---\n%s\n--- guided ---\n%s", cleanSystem, guided[0].Content)
	}
	found := false
	for _, msg := range guided {
		if msg.Role == "user" && strings.Contains(msg.Content, "<adaptive_model_guidance>") {
			found = true
			if !strings.Contains(msg.Content, "retry that same tool") {
				t.Fatalf("missing targeted malformed-call guidance: %q", msg.Content)
			}
		}
	}
	if !found {
		t.Fatalf("adaptive guidance was not attached to runtime user state: %#v", guided)
	}
}

func TestAdaptiveGuidanceIsScopedByProviderAndModel(t *testing.T) {
	m := newInputTestChat(t)
	m.turnProvider = "commandcode"
	m.turnModel = "minimax/free"
	m.observeAdaptiveToolResult("create_file", "FILE_EXISTS: index.html already exists")
	if got := m.adaptiveGuidanceBlock(); !strings.Contains(got, "FILE_EXISTS is a create_file redirect") {
		t.Fatalf("weak model guidance missing: %q", got)
	}

	m.turnProvider = "commandcode"
	m.turnModel = "claude-opus"
	if got := m.adaptiveGuidanceBlock(); got != "" {
		t.Fatalf("guidance leaked into another model: %q", got)
	}

	m.turnProvider = "openai"
	m.turnModel = "minimax/free"
	if got := m.adaptiveGuidanceBlock(); got != "" {
		t.Fatalf("guidance leaked across providers: %q", got)
	}

	m.turnProvider = "commandcode"
	m.turnModel = "minimax/free"
	if got := m.adaptiveGuidanceBlock(); !strings.Contains(got, "FILE_EXISTS is a create_file redirect") {
		t.Fatalf("original provider/model state was not retained: %q", got)
	}
}

func TestAdaptiveGuidanceEscalatesRepeatedFailureAndDecaysAfterSuccess(t *testing.T) {
	var state adaptiveGuidanceState
	if !state.observe("create_file", "error: empty path") {
		t.Fatal("first malformed call should activate guidance")
	}
	first := state.promptBlock()
	if !strings.Contains(first, "retry that same tool") || strings.Contains(first, "one tool operation at a time") {
		t.Fatalf("unexpected level-1 guidance: %q", first)
	}

	if !state.observe("create_file", "error: empty path") {
		t.Fatal("repeated malformed call should escalate guidance")
	}
	second := state.promptBlock()
	for _, want := range []string{"one complete JSON object", "one tool operation at a time"} {
		if !strings.Contains(second, want) {
			t.Fatalf("repeated failure missing %q: %q", want, second)
		}
	}

	for i := 0; i < adaptiveGuidanceSuccessesToDecay; i++ {
		state.observe("read_files", "== index.html ==\nok")
	}
	mid := state.promptBlock()
	if !strings.Contains(mid, "retry that same tool") {
		t.Fatalf("guidance should decay gradually, not disappear after first success streak: %q", mid)
	}
	if strings.Contains(mid, "one tool operation at a time") {
		t.Fatalf("sequential escalation should decay after successful operations: %q", mid)
	}

	for i := 0; i < adaptiveGuidanceSuccessesToDecay; i++ {
		state.observe("str_replace", "updated index.html")
	}
	if got := state.promptBlock(); got != "" {
		t.Fatalf("guidance should fully disappear after sustained success: %q", got)
	}
}

func TestAdaptiveGuidanceClassifiesOnlyToolDisciplineFailures(t *testing.T) {
	var state adaptiveGuidanceState
	if state.observe("run_terminal_command", "error: compiler failed") {
		t.Fatal("ordinary engineering failures must not activate guidance")
	}
	if got := state.promptBlock(); got != "" {
		t.Fatalf("ordinary error unexpectedly activated guidance: %q", got)
	}

	state.observe("run_terminal_command", "error: incomplete shell heredoc blocked before execution: use write_file or append_file")
	if got := state.promptBlock(); !strings.Contains(got, "Do not generate file contents through terminal") {
		t.Fatalf("shell-file misuse guidance missing: %q", got)
	}
}

func TestAdaptiveGuidanceDetectsShellFileGenerationEvenWhenCommandSucceeds(t *testing.T) {
	var state adaptiveGuidanceState
	args := `{"command":"cat > index.html <<'EOF'\\n<h1>hola</h1>\\nEOF"}`
	if !state.observeUse("run_terminal_command", args, "shell: bash (/bin/bash)\nexit_code: 0") {
		t.Fatal("successful shell file generation should still activate adaptive guidance")
	}
	if got := state.promptBlock(); !strings.Contains(got, "Do not generate file contents through terminal") {
		t.Fatalf("shell-generation guidance missing: %q", got)
	}

	var clean adaptiveGuidanceState
	buildArgs := `{"command":"go test ./..."}`
	if clean.observeUse("run_terminal_command", buildArgs, "shell: bash (/bin/bash)\nexit_code: 0") {
		t.Fatal("normal terminal work must not activate adaptive guidance")
	}
	if got := clean.promptBlock(); got != "" {
		t.Fatalf("normal terminal work unexpectedly activated guidance: %q", got)
	}
}

func TestAdaptiveGuidanceResetsWithConversation(t *testing.T) {
	m := newInputTestChat(t)
	m.turnProvider = "test"
	m.turnModel = "modelo"
	m.observeAdaptiveToolResult("create_file", "error: empty path")
	if m.adaptiveGuidanceBlock() == "" {
		t.Fatal("guidance should be active before clear")
	}
	m.Clear()
	if m.guidanceByModel != nil {
		t.Fatalf("clear must discard adaptive model state: %#v", m.guidanceByModel)
	}
}
