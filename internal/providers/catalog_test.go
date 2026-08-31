package providers

import "testing"

func TestEnrichAppliesCatalogContext(t *testing.T) {
	out := Enrich([]Model{{ID: "opencode/deepseek-v4_pro"}, {ID: "raro-1", MaxContextTokens: 5000}})
	if out[0].MaxContextTokens != 1_000_000 {
		t.Fatalf("contexto heredado = %d", out[0].MaxContextTokens)
	}
	if out[0].Name == "" {
		t.Fatal("se esperaba un nombre legible del catálogo")
	}
	if out[1].MaxContextTokens != 5000 {
		t.Fatal("no debe sobrescribir un contexto explícito")
	}
}

func TestResolveKeyInput(t *testing.T) {
	if ResolveKeyInput("  none ") != "" || ResolveKeyInput("") != "" {
		t.Fatal("none/vacío deben resolver a credencial vacía")
	}
	if ResolveKeyInput("sk-abc") != "sk-abc" {
		t.Fatal("la clave literal debe conservarse")
	}
	t.Setenv("LI_TEST_KEY", "valor")
	if ResolveKeyInput("env:LI_TEST_KEY") != "valor" {
		t.Fatal("env: debe leer la variable")
	}
}

func TestProviderContextWindowFallsBackToCatalog(t *testing.T) {
	p := &Provider{Models: []Model{{ID: "gpt-5.4"}}}
	if got := p.ContextWindow("gpt-5.4"); got != 400_000 {
		t.Fatalf("ventana = %d", got)
	}
}

func TestEnrichAppliesMiMoCommandCodeOutputLimit(t *testing.T) {
	out := Enrich([]Model{{ID: "xiaomi/mimo-v2.5-pro", MaxContextTokens: 1_000_000}})
	if len(out) != 1 {
		t.Fatalf("modelos = %d", len(out))
	}
	if out[0].MaxContextTokens != 1_000_000 {
		t.Fatalf("contexto MiMo = %d", out[0].MaxContextTokens)
	}
	if out[0].MaxOutputTokens != 131_072 {
		t.Fatalf("salida MiMo = %d, se esperaba 131072", out[0].MaxOutputTokens)
	}
}

func TestBundledCommandCodeCatalogUsesNativeTransport(t *testing.T) {
	var found *Provider
	for _, provider := range BundledProviders() {
		if provider.ID == "commandcode" {
			copy := provider
			found = &copy
			break
		}
	}
	if found == nil {
		t.Fatal("Command Code no está en BundledProviders")
	}
	if found.Transport != TransportCommandCode || found.Catalog != CatalogCommandCode || found.Auth != AuthAPIKey {
		t.Fatalf("config Command Code = %#v", *found)
	}
	if len(found.Models) != 50 {
		t.Fatalf("modelos Command Code = %d", len(found.Models))
	}
	if got := found.ContextWindow("xai/grok-4.5"); got != 2_000_000 {
		t.Fatalf("contexto grok-4.5 = %d", got)
	}
}
