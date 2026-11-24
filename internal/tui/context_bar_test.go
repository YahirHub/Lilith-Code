package tui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/lilith/li/internal/providers"
	"github.com/lilith/li/internal/providers/openai"
)

func newContextBarTestChat(t *testing.T) *ChatModel {
	t.Helper()
	ctx := &AppContext{
		ConfigDir: t.TempDir(),
		Styles:    NewStyles(DefaultTheme()),
		Providers: providers.Config{
			ActiveProviderID: "test",
			ActiveModelID:    "modelo",
			Providers: []providers.Provider{{
				ID: "test",
				Models: []providers.Model{{
					ID:               "modelo",
					MaxContextTokens: 128_000,
				}},
			}},
		},
	}
	return NewChat(ctx)
}

// El antes/después del aviso de compactación y la barra de estado deben ser
// el mismo número: ambos miden la petición activa completa (sistema +
// instrucciones + esquemas + historial), no solo el historial.
func TestCompactionEstimatesMatchStatusBar(t *testing.T) {
	m := newContextBarTestChat(t)
	m.history = []openai.Message{
		{Role: "user", Content: strings.Repeat("trabajo viejo verificable ", 400)},
		{Role: "assistant", Content: strings.Repeat("resultado viejo ", 400)},
		{Role: "user", Content: "petición reciente uno"},
		{Role: "assistant", Content: "respuesta reciente uno"},
		{Role: "user", Content: "petición reciente dos"},
	}

	barBefore, _ := m.contextUsage()
	if barBefore <= 0 {
		t.Fatal("la barra debe estimar un uso positivo antes de compactar")
	}
	plan, ok := m.compactionPlan(true)
	if !ok {
		t.Fatal("expected compaction plan")
	}
	if plan.TokensBefore != barBefore {
		t.Fatalf("el «antes» del aviso debe ser el número de la barra: aviso=%d barra=%d", plan.TokensBefore, barBefore)
	}

	m.compacting = true
	m.activeCompactionID = 3
	m.applyCompactionResult(compactionResultMsg{
		id: 3, plan: plan, summary: "Resumen del trabajo viejo.",
	})

	if m.sess == nil || len(m.sess.Compactions) != 1 {
		t.Fatalf("compaction archive missing: %+v", m.sess)
	}
	record := m.sess.Compactions[0]

	barAfter, _ := m.contextUsage()
	if record.TokensAfter != barAfter {
		t.Fatalf("el «después» del aviso debe ser el número de la barra tras compactar: aviso=%d barra=%d", record.TokensAfter, barAfter)
	}
	if record.TokensAfter >= record.TokensBefore {
		t.Fatalf("compactar debe bajar el contexto activo mostrado: %d → %d", record.TokensBefore, record.TokensAfter)
	}

	want := fmt.Sprintf("%d → %d", record.TokensBefore, record.TokensAfter)
	found := false
	for _, msg := range m.messages {
		if !strings.Contains(msg.Content, "contexto activo estimado") {
			continue
		}
		found = true
		if !strings.Contains(msg.Content, want) {
			t.Fatalf("aviso %q no contiene %q", msg.Content, want)
		}
	}
	if !found {
		t.Fatal("no se encontró el aviso de compactación")
	}
}

// Tras compactar, el contador de la barra solo refleja el historial activo:
// los mensajes archivados (que viven en el registro de la sesión) no viajan
// en la petición preparada ni cuentan en la estimación.
func TestContextUsageExcludesArchivedMessages(t *testing.T) {
	m := newContextBarTestChat(t)
	archived := strings.Repeat("CONTENIDO-ARCHIVADO ", 2_000)
	m.history = []openai.Message{
		{Role: "user", Content: archived},
		{Role: "assistant", Content: archived},
		{Role: "user", Content: "reciente uno"},
		{Role: "assistant", Content: "respuesta"},
		{Role: "user", Content: "reciente dos"},
	}

	plan, ok := m.compactionPlan(true)
	if !ok {
		t.Fatal("expected compaction plan")
	}
	m.compacting = true
	m.activeCompactionID = 5
	m.applyCompactionResult(compactionResultMsg{
		id: 5, plan: plan, summary: "resumen breve",
	})

	for _, msg := range m.prepareRequestMessages(m.effectiveAgentMode()) {
		if strings.Contains(msg.Content, "CONTENIDO-ARCHIVADO") {
			t.Fatal("el historial archivado no debe viajar en la petición preparada")
		}
	}
	usedAfter, _ := m.contextUsage()
	if usedAfter >= plan.TokensBefore {
		t.Fatalf("el uso tras compactar debe bajar respecto al de antes: antes=%d después=%d", plan.TokensBefore, usedAfter)
	}
}

// Activar una herramienta diferida (tool_search) cambia la firma de
// herramientas activas: la barra debe reflejar los esquemas nuevos sin
// invalidación manual.
func TestContextUsageRefreshesWhenToolsActivate(t *testing.T) {
	m := newContextBarTestChat(t)
	m.appendHistory(openai.Message{Role: "user", Content: "hola"})

	m.activeTools = []string{"shell", "read"}
	usedCore, _ := m.contextUsage()

	m.activeTools = []string{"shell", "read", "browser"}
	usedActivated, _ := m.contextUsage()
	if usedActivated <= usedCore {
		t.Fatalf("activar browser debe subir el uso estimado: núcleo=%d activado=%d", usedCore, usedActivated)
	}
}
