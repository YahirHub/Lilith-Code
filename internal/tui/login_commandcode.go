package tui

import (
	"strings"

	"github.com/lilith/li/internal/providers"
	"github.com/lilith/li/internal/providers/commandcode"
	"github.com/lilith/li/internal/secrets"
	"github.com/lilith/li/internal/tui/uikit"
	tuistyle "github.com/lilith/li/internal/tui/uikit/style"
	"github.com/lilith/li/internal/tui/uikit/textinput"
)

// CommandCodeLoginModel connects the native Command Code provider. The field
// may stay empty when Lilith can reuse COMMANDCODE_API_KEY, ~/.commandcode or
// ~/.pi/agent credentials.
type CommandCodeLoginModel struct {
	ctx   *AppContext
	input textinput.Model
	err   string
}

func NewCommandCodeLogin(ctx *AppContext) CommandCodeLoginModel {
	input := textinput.New()
	input.Prompt = "❯ "
	input.Placeholder = "pega tu API key · o Enter para reutilizar tu login existente"
	input.EchoMode = textinput.EchoPassword
	input.EchoCharacter = '•'
	input.CharLimit = customProviderValueLimit
	input.PromptStyle = tuistyle.NewStyle().Foreground(ctx.Styles.Theme.Primary)
	input.TextStyle = tuistyle.NewStyle().Foreground(ctx.Styles.Theme.Foreground)
	input.Focus()
	return CommandCodeLoginModel{ctx: ctx, input: input}
}

func (m CommandCodeLoginModel) Init() uikit.Cmd { return textinput.Blink }

func (m CommandCodeLoginModel) Update(msg uikit.Msg) (uikit.Model, uikit.Cmd) {
	switch v := msg.(type) {
	case uikit.MouseMsg:
		e, ok := mouseLeftPress(v)
		if !ok {
			return m, nil
		}
		_, hits := m.layout()
		hit, ok := hitAt(hits, e.X, e.Y)
		if !ok {
			return m, nil
		}
		switch hit.id {
		case "input":
			cmd := m.input.Focus()
			return m, cmd
		case "connect":
			return m.connect()
		case "back":
			return m, switchTo(NewOnboarding(m.ctx, m.ctx.FirstRun))
		}
	case uikit.KeyMsg:
		switch v.String() {
		case "esc":
			return m, switchTo(NewOnboarding(m.ctx, m.ctx.FirstRun))
		case "enter":
			return m.connect()
		}
	}
	var cmd uikit.Cmd
	m.input, cmd = m.input.Update(msg)
	return m, cmd
}

func (m CommandCodeLoginModel) connect() (uikit.Model, uikit.Cmd) {
	key := strings.TrimSpace(m.input.Value())
	if key != "" {
		if err := secrets.SetAPIKey(m.ctx.ConfigDir, commandcode.ID, key); err != nil {
			m.err = err.Error()
			return m, nil
		}
	}
	cfg, err := providers.LoadWithBundled(m.ctx.ConfigDir)
	if err != nil {
		m.err = err.Error()
		return m, nil
	}
	provider := cfg.FindProvider(commandcode.ID)
	if provider == nil {
		m.err = "El provider Command Code no está registrado."
		return m, nil
	}
	state, err := providers.ConnectionStateFor(m.ctx.ConfigDir, *provider)
	if err != nil {
		m.err = err.Error()
		return m, nil
	}
	if !state.Connected {
		m.err = "No se encontró una credencial. Pega una API key, define " + commandcode.EnvKey + " o inicia sesión con Command Code/Pi."
		return m, nil
	}
	if err := providers.SetActive(m.ctx.ConfigDir, commandcode.ID, ""); err != nil {
		m.err = err.Error()
		return m, nil
	}
	if err := m.ctx.ReloadProviders(); err != nil {
		m.err = err.Error()
		return m, nil
	}
	return m, switchToChatWithSystem("Command Code conectado. Ya puedes cambiar de modelo con /models.")
}

func (m CommandCodeLoginModel) layout() (string, []settingsHit) {
	s := m.ctx.Styles
	w := settingsContentWidth(m.ctx.Width)
	c := newSettingsCanvas(w)
	c.block(settingsHeader(s, "Command Code", "Provider nativo de Command Code: modelos, reasoning y tools usan su protocolo /alpha/generate."))
	c.blank()
	c.line(s.Title.Render("API key"))
	c.line(s.Subtitle.Render(settingsWrapPlain("Puedes pegar una key aquí o dejar el campo vacío para reutilizar COMMANDCODE_API_KEY, ~/.commandcode/auth.json o ~/.pi/agent/auth.json.", w)))
	c.blank()
	copyInput := m.input
	inputWidth := w - 4 - tuistyle.Width(copyInput.Prompt)
	if inputWidth < 1 {
		inputWidth = 1
	}
	copyInput.Width = inputWidth
	c.block(settingsInput(s, settingsInputSpec{ID: "input", Content: copyInput.View(), Width: w, Focused: true}))
	if m.err != "" {
		c.blank()
		c.line(s.Danger.Render("✗ " + settingsWrapPlain(m.err, w)))
	}
	c.blank()
	c.block(settingsButtonGroup(s, w,
		settingsButtonSpec{ID: "connect", Label: "Conectar", Focused: true},
		settingsButtonSpec{ID: "back", Label: "Volver"},
	))
	c.blank()
	c.block(settingsFooter(s, "Enter conectar · clic en botones · Esc volver"))
	return c.render(m.ctx.Width)
}

func (m CommandCodeLoginModel) View() string {
	view, _ := m.layout()
	return view
}

var _ uikit.Model = CommandCodeLoginModel{}
