package tui

import (
	"encoding/json"
	"strings"
)

type adaptiveGuidanceCategory uint8

const (
	guidanceMalformedTool adaptiveGuidanceCategory = iota
	guidanceFileWorkflow
	guidanceShellFileWrite
	guidanceToolSelection
	guidanceSequential
	guidanceCategoryCount
)

const adaptiveGuidanceSuccessesToDecay = 3

type adaptiveGuidanceState struct {
	scores          [guidanceCategoryCount]uint8
	successStreak   uint8
	lastFailure     string
	repeatedFailure uint8
}

func adaptiveGuidanceKey(providerID, modelID string) string {
	providerID = strings.TrimSpace(providerID)
	modelID = strings.TrimSpace(modelID)
	if providerID == "" || modelID == "" {
		return ""
	}
	return providerID + "\x1f" + modelID
}

func (m *ChatModel) adaptiveGuidanceState(create bool) *adaptiveGuidanceState {
	if m == nil {
		return nil
	}
	providerID := strings.TrimSpace(m.turnProvider)
	modelID := strings.TrimSpace(m.turnModel)
	if (providerID == "" || modelID == "") && m.ctx != nil {
		active := m.ctx.Providers.Active()
		if providerID == "" {
			providerID = active.ProviderID
		}
		if modelID == "" {
			modelID = active.ModelID
		}
	}
	key := adaptiveGuidanceKey(providerID, modelID)
	if key == "" {
		return nil
	}
	if state := m.guidanceByModel[key]; state != nil {
		return state
	}
	if !create {
		return nil
	}
	if m.guidanceByModel == nil {
		m.guidanceByModel = make(map[string]*adaptiveGuidanceState)
	}
	state := &adaptiveGuidanceState{}
	m.guidanceByModel[key] = state
	return state
}

func (m *ChatModel) adaptiveGuidanceBlock() string {
	state := m.adaptiveGuidanceState(false)
	if state == nil {
		return ""
	}
	return state.promptBlock()
}

func (m *ChatModel) observeAdaptiveToolResult(toolName, content string) bool {
	return m.observeAdaptiveToolUse(toolName, "", content)
}

func (m *ChatModel) observeAdaptiveToolUse(toolName, arguments, content string) bool {
	state := m.adaptiveGuidanceState(false)
	if state == nil {
		_, _, failed, _ := classifyAdaptiveToolUse(toolName, arguments, content)
		if !failed {
			return false
		}
		state = m.adaptiveGuidanceState(true)
	}
	if state == nil {
		return false
	}
	changed := state.observeUse(toolName, arguments, content)
	if changed {
		m.invalidateContextUsage()
	}
	return changed
}

func (s *adaptiveGuidanceState) observe(toolName, content string) bool {
	return s.observeUse(toolName, "", content)
}

func (s *adaptiveGuidanceState) observeUse(toolName, arguments, content string) bool {
	before := s.scores
	category, signature, failed, neutral := classifyAdaptiveToolUse(toolName, arguments, content)
	if failed {
		s.successStreak = 0
		if s.scores[category] < 2 {
			s.scores[category]++
		}
		if signature != "" && signature == s.lastFailure {
			if s.repeatedFailure < 255 {
				s.repeatedFailure++
			}
		} else {
			s.lastFailure = signature
			s.repeatedFailure = 1
		}
		if s.repeatedFailure >= 2 && s.scores[guidanceSequential] < 1 {
			s.scores[guidanceSequential] = 1
		}
		if s.repeatedFailure >= 3 {
			s.scores[guidanceSequential] = 2
		}
		return before != s.scores
	}
	if neutral {
		return false
	}

	// A correct tool operation demonstrates that the temporary assistance can be
	// relaxed. Decay slowly so one lucky call does not immediately remove a rule
	// that was activated by repeated failures.
	s.lastFailure = ""
	s.repeatedFailure = 0
	if s.successStreak < 255 {
		s.successStreak++
	}
	if s.successStreak < adaptiveGuidanceSuccessesToDecay {
		return false
	}
	s.successStreak = 0
	for i := range s.scores {
		if s.scores[i] > 0 {
			s.scores[i]--
		}
	}
	return before != s.scores
}

func classifyAdaptiveToolUse(toolName, arguments, content string) (adaptiveGuidanceCategory, string, bool, bool) {
	if strings.EqualFold(strings.TrimSpace(toolName), "run_terminal_command") {
		if command := terminalCommandArgument(arguments); looksLikeShellFileGeneration(command) {
			return guidanceShellFileWrite, "shell_file_generation", true, false
		}
	}
	return classifyAdaptiveToolResult(toolName, content)
}

func terminalCommandArgument(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	var args struct {
		Command string `json:"command"`
	}
	if err := json.Unmarshal([]byte(raw), &args); err != nil {
		return ""
	}
	return strings.TrimSpace(args.Command)
}

func looksLikeShellFileGeneration(command string) bool {
	command = strings.TrimSpace(command)
	if command == "" {
		return false
	}
	lower := strings.ToLower(command)
	for _, marker := range []string{
		"set-content", "add-content", "out-file", "writealltext", "appendalltext",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}

	// Redirection by itself is common and valid for command output (for example
	// generating a patch). Escalate only when it is paired with the classic
	// inline-content writers that weak coding models use as a replacement for
	// Lilith's native file tools.
	if strings.Contains(command, ">") {
		for _, writer := range []string{"cat ", "cat\t", "echo ", "echo\t", "printf ", "printf\t", "tee ", "tee\t"} {
			if strings.Contains(lower, writer) {
				return true
			}
		}
	}
	if strings.Contains(command, "<<") && (strings.Contains(lower, "cat ") || strings.Contains(lower, "tee ")) {
		return true
	}
	return false
}

func classifyAdaptiveToolResult(toolName, content string) (adaptiveGuidanceCategory, string, bool, bool) {
	name := strings.ToLower(strings.TrimSpace(toolName))
	text := strings.TrimSpace(content)
	lower := strings.ToLower(text)
	if text == "" {
		return 0, "", false, true
	}

	switch {
	case strings.HasPrefix(text, "FILE_EXISTS:"):
		return guidanceFileWorkflow, "file_exists", true, false
	case strings.HasPrefix(text, "OVERWRITE_REQUIRED:"):
		return guidanceFileWorkflow, "overwrite_required", true, false
	case strings.HasPrefix(text, "USE_CREATE_FILE:"):
		return guidanceFileWorkflow, "use_create_file", true, false
	case strings.HasPrefix(text, "WRITE_BLOCKED:"):
		return guidanceFileWorkflow, "write_blocked", true, false
	case strings.Contains(lower, "write_file accepts at most") ||
		strings.Contains(lower, "use append_file in smaller complete sections"):
		return guidanceFileWorkflow, "file_payload_too_large", true, false
	case name == "run_terminal_command" && (strings.Contains(lower, "incomplete shell heredoc blocked") ||
		strings.Contains(lower, "incomplete powershell here-string blocked") ||
		strings.Contains(lower, "inline file-writing command blocked")):
		return guidanceShellFileWrite, "shell_file_write", true, false
	case strings.Contains(lower, "argumentos json inválidos") ||
		strings.Contains(lower, "invalid json arguments"):
		return guidanceMalformedTool, "invalid_json", true, false
	case strings.Contains(lower, "empty path") ||
		strings.Contains(lower, "provide at least one path") ||
		strings.Contains(lower, "invalid placeholder path"):
		return guidanceMalformedTool, "missing_path", true, false
	case name == "run_terminal_command" && (strings.Contains(lower, "comando vacío") || strings.Contains(lower, "empty command")):
		return guidanceMalformedTool, "missing_command", true, false
	case strings.Contains(lower, "unknown tool:"):
		return guidanceToolSelection, "unknown_tool", true, false
	case strings.Contains(lower, "tool unavailable:"):
		return guidanceToolSelection, "tool_unavailable", true, false
	}

	// Errors unrelated to tool-use discipline (a compiler failure, a missing
	// credential, network trouble, etc.) neither escalate nor decay guidance.
	// The adaptive system should react to model/tool protocol mistakes, not to
	// ordinary failures encountered while doing real engineering work.
	if strings.HasPrefix(lower, "error:") {
		return 0, "", false, true
	}
	return 0, "", false, false
}

func (s *adaptiveGuidanceState) promptBlock() string {
	if s == nil {
		return ""
	}
	active := false
	for _, score := range s.scores {
		if score > 0 {
			active = true
			break
		}
	}
	if !active {
		return ""
	}

	var b strings.Builder
	b.WriteString("\n\n<adaptive_model_guidance>\n")
	b.WriteString("Temporary guidance activated only because Lilith observed recoverable tool-use mistakes from this provider/model. Follow these rules until Lilith removes them after successful operations:\n")
	if level := s.scores[guidanceMalformedTool]; level > 0 {
		b.WriteString("- If a tool call is rejected for missing or invalid arguments, retry that same tool with all required fields; do not switch strategies merely to bypass validation.\n")
		if level > 1 {
			b.WriteString("- Before each tool call, emit one complete JSON object and verify required path/command fields are non-empty.\n")
		}
	}
	if level := s.scores[guidanceFileWorkflow]; level > 0 {
		b.WriteString("- FILE_EXISTS/OVERWRITE_REQUIRED are redirects, not permission to delete a file. Keep existing files and use read_files plus str_replace/apply_diff for edits; use write_file overwrite=true only for an intentional whole-file replacement.\n")
		if level > 1 {
			b.WriteString("- Never run rm/del solely to make create_file succeed. For large generated files, use native write_file/append_file in bounded complete sections.\n")
		}
	}
	if level := s.scores[guidanceShellFileWrite]; level > 0 {
		b.WriteString("- Do not generate file contents through terminal cat/echo/printf, heredocs, PowerShell here-strings or output redirection. Use create_file/write_file/append_file or the editing tools.\n")
		if level > 1 {
			b.WriteString("- Reserve run_terminal_command for commands such as builds, tests, git and program execution; file content belongs in native file tools.\n")
		}
	}
	if level := s.scores[guidanceToolSelection]; level > 0 {
		b.WriteString("- Use only tool names currently exposed in the tool schemas. If a tool is unavailable or unknown, choose an exposed equivalent instead of inventing aliases.\n")
		if level > 1 {
			b.WriteString("- When uncertain which capability exists, use tool_search rather than guessing a tool name.\n")
		}
	}
	if s.scores[guidanceSequential] > 0 {
		b.WriteString("- Until the repeated errors stop, perform one tool operation at a time and wait for its result before choosing the next operation.\n")
	}
	b.WriteString("</adaptive_model_guidance>\n\n")
	return b.String()
}
