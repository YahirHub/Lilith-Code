package tui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/lilith/li/internal/codeintel"
	ligoal "github.com/lilith/li/internal/goal"
	"github.com/lilith/li/internal/media"
	models "github.com/lilith/li/internal/models"
	planstate "github.com/lilith/li/internal/plan"
	"github.com/lilith/li/internal/subagents"
	"github.com/lilith/li/internal/tools"
	tuistyle "github.com/lilith/li/internal/tui/uikit/style"
)

func (m *ChatModel) selectedAgentMode() planstate.Mode {
	if m == nil || m.plans == nil {
		return planstate.Build
	}
	return m.plans.Mode()
}

func (m *ChatModel) effectiveAgentMode() planstate.Mode {
	if m != nil && m.activeTurnID != 0 && m.turnAgentMode != "" {
		return m.turnAgentMode
	}
	return m.selectedAgentMode()
}

func (m *ChatModel) setAgentMode(mode planstate.Mode) bool {
	if m.plans == nil {
		m.plans = planstate.NewManager(nil)
	}
	_, changed, err := m.plans.SetMode(mode)
	if err != nil || !changed {
		m.syncAgentModePresentation()
		return false
	}
	m.syncAgentModePresentation()
	m.invalidateContextUsage()
	if m.activeTurnID != 0 {
		// Do not promote a partial assistant stream into a stable session snapshot
		// merely because Tab changed the NEXT agent. A tiny live checkpoint stores
		// the selected mode while preserving crash-recovery semantics of the turn.
		m.forceLivePersist()
	} else {
		m.persist()
	}
	if m.ctx.Width > 0 && m.ctx.Height > 0 {
		m.Resize(m.ctx.Width, m.ctx.Height)
	}
	return true
}

// Tab is the fast authoring toggle: Goal captures a durable objective and
// immediately hands execution back to Build. Plan remains explicitly available
// through /plan without making the common Goal ↔ Build path a three-step cycle.
var primaryAgentModes = []planstate.Mode{planstate.Build, planstate.Goal}

func (m *ChatModel) cycleAgentMode(delta int) bool {
	current := m.selectedAgentMode()
	if current == planstate.Plan {
		return m.setAgentMode(planstate.Build)
	}
	index := 0
	for i, mode := range primaryAgentModes {
		if mode == current {
			index = i
			break
		}
	}
	index = (index + delta) % len(primaryAgentModes)
	if index < 0 {
		index += len(primaryAgentModes)
	}
	return m.setAgentMode(primaryAgentModes[index])
}

func (m *ChatModel) syncAgentModePresentation() {
	switch m.selectedAgentMode() {
	case planstate.Plan:
		m.textarea.Prompt = "plan ❯ "
		m.textarea.Placeholder = "Describe qué quieres planificar…  Tab: Build"
		m.textarea.FocusedStyle.Prompt = tuistyle.NewStyle().Foreground(m.ctx.Styles.Theme.Secondary).Bold(true)
	case planstate.Goal:
		m.textarea.Prompt = "goal ❯ "
		m.textarea.Placeholder = "Define el objetivo persistente…  Tab: Build"
		m.textarea.FocusedStyle.Prompt = tuistyle.NewStyle().Foreground(m.ctx.Styles.Theme.Success).Bold(true)
	default:
		m.textarea.Prompt = "build ❯ "
		m.textarea.Placeholder = "Escribe un mensaje…  Tab: Goal"
		m.textarea.FocusedStyle.Prompt = tuistyle.NewStyle().Foreground(m.ctx.Styles.Theme.Primary).Bold(true)
	}
}

func (m *ChatModel) planStatePointer() *planstate.State {
	if m.plans == nil {
		return nil
	}
	state := m.plans.Snapshot()
	return &state
}

func (m *ChatModel) codeIntelFor(root string) *codeintel.Manager {
	if strings.TrimSpace(root) == "" {
		root = m.project
	}
	if m.codeIntel != nil && filepath.Clean(m.codeIntel.Root()) == filepath.Clean(root) {
		return m.codeIntel
	}
	return codeintel.New(root, m.ctx.ConfigDir)
}

func (m *ChatModel) toolEnv(root string, mode planstate.Mode) tools.Env {
	return m.toolEnvWithAgentEvents(root, mode, nil)
}

func (m *ChatModel) toolEnvWithAgentEvents(root string, mode planstate.Mode, events subagents.EventSink) tools.Env {
	if root == "" {
		root, _ = os.Getwd()
	}
	agentCatalog := m.loadAgents()
	skillCatalog := m.loadSkillsForAgents()
	providerID, modelID := m.turnProvider, m.turnModel
	if providerID == "" || modelID == "" {
		active := m.ctx.Providers.Active()
		providerID, modelID = active.ProviderID, active.ModelID
	}
	parentMessages := m.forkContextMessages(mode)
	parentTools := append([]string(nil), m.activeTools...)
	codeIntel := m.codeIntelFor(root)
	var toolLifecycleMu sync.Mutex
	env := tools.Env{
		Root:      root,
		CodeIntel: codeIntel,
		ConfigDir: m.ctx.ConfigDir,
		Todos:     m.todos,
		MemoryDir: m.mainMemoryDir(),
		Plan:      m.plans,
		Goal:      m.goals,
		Knowledge: m.knowledge,
		AgentMode: mode,
		Agents:    agentCatalog,
	}
	env.ModelID = modelID
	env.VisionCapable = models.SupportsVision(modelID)
	env.AttachMedia = func(att media.Attachment) {
		m.toolMediaMu.Lock()
		defer m.toolMediaMu.Unlock()
		m.toolMedia = append(m.toolMedia, att)
	}
	if m.ctx.Interactions != nil {
		env.RequestSecret = m.ctx.Interactions.RequestSecretKind
		env.Confirm = m.ctx.Interactions.RequestConfirm
		env.Approve = m.ctx.Interactions.RequestApproval
	}
	env.RunAgent = func(ctx context.Context, req tools.AgentRequest) (tools.AgentResult, error) {
		cfg := subagents.Config{
			Client: m.ctx.Client, Providers: m.ctx.Providers, ConfigDir: m.ctx.ConfigDir, Root: root, StoreProject: m.project,
			ParentProviderID: providerID, ParentModelID: modelID, ParentMode: mode,
			ParentMessages: parentMessages, ParentToolNames: parentTools, Skills: skillCatalog, Knowledge: m.knowledge,
			Agents: agentCatalog, CodeIntel: codeIntel, Depth: 1, Events: events, BackgroundContext: m.sessionCtx, ParentMCP: m.mcpRuntime,
			PluginHooks: m.loadClaudePluginHooks(),
		}
		if m.ctx.Interactions != nil {
			cfg.RequestSecret = m.ctx.Interactions.RequestSecretKind
			cfg.Confirm = m.ctx.Interactions.RequestConfirm
			cfg.Approve = m.ctx.Interactions.RequestApproval
		}
		return subagents.Dispatch(ctx, cfg, req, backgroundTasksAllowed())
	}
	env.BeforeTool = func(ctx context.Context, name string, args map[string]any) (map[string]any, error) {
		toolLifecycleMu.Lock()
		defer toolLifecycleMu.Unlock()
		runner := m.toolHookRunner()
		// Capture before either the tool or any Pre/PostToolUse hook can mutate
		// the workspace. Hooks are external commands, so even a nominally
		// read-only tool needs a checkpoint when hooks are configured. A capture
		// failure is recorded but does not block the user's work; /rewind still
		// offers conversation-only restoration.
		if m.rewindToolMayMutate(name) || runner.Count() > 0 {
			_ = m.ensureActiveRewindWorkspace()
		}
		if runner.Count() == 0 {
			return args, nil
		}
		input := m.hookInput("PreToolUse")
		input["tool_name"] = claudeToolName(name)
		input["tool_input"] = args
		res, err := runner.Run(ctx, "PreToolUse", claudeToolName(name), input)
		if err != nil {
			return nil, err
		}
		if res.Blocked {
			return nil, fmt.Errorf("tool bloqueada por hook: %s", res.Reason)
		}
		if res.SystemMessage != "" { /* delivered through logs/transcript only when safe */
		}
		if res.UpdatedInput != nil {
			return res.UpdatedInput, nil
		}
		return args, nil
	}
	env.AfterTool = func(ctx context.Context, name string, args map[string]any, output string, runErr error) (string, error) {
		toolLifecycleMu.Lock()
		defer toolLifecycleMu.Unlock()
		runner := m.toolHookRunner()
		if runner.Count() == 0 {
			return output, nil
		}
		event := "PostToolUse"
		if runErr != nil {
			event = "PostToolUseFailure"
		}
		input := m.hookInput(event)
		input["tool_name"] = claudeToolName(name)
		input["tool_input"] = args
		if runErr != nil {
			input["error"] = runErr.Error()
		} else {
			input["tool_response"] = output
		}
		res, err := runner.Run(ctx, event, claudeToolName(name), input)
		if err != nil {
			return output, err
		}
		if res.Blocked {
			return output, fmt.Errorf("resultado bloqueado por hook: %s", res.Reason)
		}
		if res.UpdatedOutput != "" {
			return res.UpdatedOutput, nil
		}
		if res.AdditionalContext != "" {
			output += "\n\n<hook_context>\n" + res.AdditionalContext + "\n</hook_context>"
		}
		return output, nil
	}
	env.ToolVisible = func(name string, def tools.Definition) bool {
		return !m.toolDeniedForTurn(name) && planstate.ToolVisible(mode, name, def.Mutating)
	}
	env.ValidateTool = func(name string, def tools.Definition, args map[string]any) error {
		if m.toolDeniedForTurn(name) {
			return fmt.Errorf("tool %s is disabled by the active skill", name)
		}
		return planstate.ValidateTool(mode, name, def.Mutating, args)
	}
	env.DynamicTool = func(ctx context.Context, name string, args map[string]any) (string, error) {
		if m.toolDeniedForTurn(name) {
			return "", fmt.Errorf("tool %s is disabled by the active skill", name)
		}
		return m.callMCP(ctx, mode, name, args)
	}
	env.ActiveTools = m.activeToolGate()
	env.DynamicIndex = m.dynamicToolIndex
	return env
}

func (m *ChatModel) promptModeBlock(mode planstate.Mode) string {
	if m.plans == nil {
		return ""
	}
	state := m.plans.Snapshot()
	state.Mode = mode
	block := planstate.PromptBlock(state)
	if mode == planstate.Build && strings.TrimSpace(m.turnPlanHandoff) != "" {
		block += planstate.BuildSwitchBlock(m.turnPlanHandoff)
	}
	return block
}

func (m *ChatModel) planWidgetView(_ int) string {
	if m.plans == nil {
		return ""
	}
	state := m.plans.Snapshot()
	// Pending questions have their own compact OpenCode-style dock/launcher.
	// Rendering them here as a second widget would waste precious vertical space.
	if !state.Ready || len(state.Questions) > 0 {
		return ""
	}
	accent := tuistyle.NewStyle().Foreground(m.ctx.Styles.Theme.Secondary).Bold(true)
	muted := m.ctx.Styles.Muted
	return accent.Render("PLAN LISTO") + muted.Render(" · Tab: Build · /plan show")
}

func isPlanQuestionToolName(name string) bool { return name == "question" }
func isPlanExitToolName(name string) bool     { return name == "plan_exit" }

func (m *ChatModel) rememberToolsForMode(mode planstate.Mode, names []string) []string {
	var cache *[]string
	if mode == planstate.Plan {
		cache = &m.planToolCache
	} else {
		cache = &m.buildToolCache
	}
	for _, name := range names {
		*cache = appendUniqueTool(*cache, name)
	}
	sort.Strings(*cache)
	return append([]string(nil), (*cache)...)
}

func (m *ChatModel) selectToolsForPrompt(text string, mode planstate.Mode) []string {
	env := m.toolEnv("", mode)
	// Deferred loading: a fresh session starts with only the core tool
	// schemas. Everything else (code-intel, browser, ssh_remote, goals,
	// memory, knowledge, MCP) starts deferred and joins additively through
	// tool_search materialization; the per-mode caches below remember what
	// has been activated so later turns keep it.
	selected := tools.InitialAvailable(text, env)
	if mode == planstate.Plan {
		// plan_exit is the way out of Plan mode; it stays loaded there even
		// though it is deferred everywhere else.
		selected = appendUniqueTool(selected, "plan_exit")
	}
	if !tools.IsDirectChat(text) && m.skillsEnabled() {
		selected = tools.WithSkillTools(selected, len(m.loadSkills()) > 0)
	}
	if !tools.IsDirectChat(text) && m.goals != nil {
		// State-driven activation exception: while a durable goal exists, its
		// status tools join the set directly — a goal continuation turn must
		// be able to report progress without a discovery round-trip.
		// create_goal is only offered again once the goal is complete;
		// recreating an already-active objective was the source of a provider
		// loop where create_goal appeared on every continuation.
		if state := m.goals.Snapshot(); state != nil {
			for _, name := range []string{"get_goal", "update_goal", "goal_complete"} {
				if _, ok := tools.Get(name); ok {
					selected = appendUniqueTool(selected, name)
				}
			}
			if state.Status == ligoal.Complete {
				if _, ok := tools.Get("create_goal"); ok {
					selected = appendUniqueTool(selected, "create_goal")
				}
			}
		}
	}
	// A greeting before any real work should stay schema-free. Once a coding
	// session has materialized tools, however, keep the set additive instead of
	// replacing it on every prompt. This preserves a stable prompt/tool prefix
	// for provider-side caching while tool_search can still add capabilities.
	var cached []string
	if mode == planstate.Plan {
		cached = m.planToolCache
	} else {
		cached = m.buildToolCache
	}
	if tools.IsDirectChat(text) && len(cached) == 0 {
		return nil
	}
	names := m.rememberToolsForMode(mode, selected)
	return tools.FilterAvailable(names, env)
}

func (m *ChatModel) todoBlockForMode(mode planstate.Mode) string {
	if mode == planstate.Plan {
		return ""
	}
	return m.todoBlock()
}
