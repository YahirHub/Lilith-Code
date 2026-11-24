package tui

import (
	"strings"
	"testing"

	planstate "github.com/lilith/li/internal/plan"
	"github.com/lilith/li/internal/tools"
)

// Una sesion fresca arranca solo con el nucleo: ninguna herramienta
// diferida viaja en la primera seleccion.
func TestSelectToolsForPromptStartsWithCoreSet(t *testing.T) {
	m := newInputTestChat(t)
	got := m.selectToolsForPrompt("implementa la funcionalidad nueva", planstate.Build)
	if len(got) == 0 {
		t.Fatal("la seleccion inicial no debe ser vacia")
	}
	for _, name := range got {
		if tools.IsDeferredTool(name) {
			t.Fatalf("la seleccion inicial contiene la diferida %s: %v", name, got)
		}
	}
	joined := "," + strings.Join(got, ",") + ","
	for _, want := range []string{"shell", "read", "write", "edit", "glob", "grep", "tool_search"} {
		if !strings.Contains(joined, ","+want+",") {
			t.Fatalf("falta la herramienta nucleo %s: %v", want, got)
		}
	}
}

// El saludo puro sigue sin esquemas cuando nada se ha materializado.
func TestSelectToolsForPromptGreetingStaysSchemaFree(t *testing.T) {
	m := newInputTestChat(t)
	if got := m.selectToolsForPrompt("hola", planstate.Build); len(got) != 0 {
		t.Fatalf("saludo con cache vacia debe ser schema-free: %v", got)
	}
}

// En modo Plan, plan_exit se mantiene cargado aunque sea diferido en Build.
func TestSelectToolsForPromptPlanModeKeepsPlanExit(t *testing.T) {
	m := newInputTestChat(t)
	got := m.selectToolsForPrompt("planifica el cambio", planstate.Plan)
	joined := "," + strings.Join(got, ",") + ","
	if !strings.Contains(joined, ",plan_exit,") {
		t.Fatalf("plan mode debe conservar plan_exit: %v", got)
	}
	if !strings.Contains(joined, ",question,") {
		t.Fatalf("plan mode debe conservar question: %v", got)
	}
}

// Sin activaciones MCP, requestToolSchemas no paga ningun esquema MCP y
// paga exactamente los esquemas del set activo.
func TestRequestToolSchemasMatchActiveSet(t *testing.T) {
	m := &ChatModel{activeTools: []string{"read", "shell", "tool_search"}}
	if got := m.mcpSchemas(planstate.Build); got != nil {
		t.Fatalf("sin runtime MCP no debe haber esquemas: %v", got)
	}
	schemas := m.requestToolSchemas(planstate.Build)
	if len(schemas) != 3 {
		t.Fatalf("schemas=%d; want 3 (el set activo): %v", len(schemas), schemas)
	}
	m.activeTools = nil
	if got := m.requestToolSchemas(planstate.Build); len(got) != 0 {
		t.Fatalf("sin set activo no debe haber esquemas: %v", got)
	}
}

// El indice de diferidas aparece en el mensaje de sistema preparado.
func TestPreparedMessagesCarryDeferredIndex(t *testing.T) {
	m := newInputTestChat(t)
	m.activeTools = m.selectToolsForPrompt("implementa algo", planstate.Build)
	msgs := m.prepareRequestMessages(planstate.Build)
	if len(msgs) == 0 || msgs[0].Role != "system" {
		t.Fatalf("primer mensaje debe ser system: %#v", msgs)
	}
	if !strings.Contains(msgs[0].Content, "<deferred_tools>") {
		t.Fatalf("el system debe llevar el indice de diferidas:\n%s", msgs[0].Content)
	}
	if !strings.Contains(msgs[0].Content, "- gitzip:") {
		t.Fatalf("el indice debe nombrar herramientas diferidas:\n%s", msgs[0].Content)
	}
}

// La activacion es aditiva: lo materializado en un turno sigue presente en
// la seleccion del siguiente (via la cache por modo).
func TestMaterializedToolsStayActiveNextTurn(t *testing.T) {
	m := newInputTestChat(t)
	first := m.selectToolsForPrompt("implementa algo", planstate.Build)
	for _, name := range first {
		if name == "gitzip" {
			t.Fatalf("gitzip no debe arrancar activo: %v", first)
		}
	}
	m.activeTools = m.rememberToolsForMode(planstate.Build, append(m.activeTools, "gitzip"))
	next := m.selectToolsForPrompt("sigue con lo mismo", planstate.Build)
	joined := "," + strings.Join(next, ",") + ","
	if !strings.Contains(joined, ",gitzip,") {
		t.Fatalf("lo materializado debe persistir al siguiente turno: %v", next)
	}
}
