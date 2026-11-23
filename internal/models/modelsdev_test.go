package models

import "testing"

const modelsDevFixture = `{
	"openai": {
		"models": {
			"gpt-5": {"name": "GPT-5", "limit": {"context": 400000, "output": 128000}, "modalities": {"input": ["text", "image"], "output": ["text"]}},
			"shared-model": {"name": "Shared (OpenAI)", "limit": {"context": 1000, "output": 10}, "modalities": {"input": ["text"], "output": ["text"]}}
		}
	},
	"anthropic": {
		"models": {
			"shared-model": {"name": "Shared (Anthropic)", "limit": {"context": 2000, "output": 20}, "modalities": {"input": ["text", "image"], "output": ["text"]}}
		}
	}
}`

func TestParseModelsDevCollisionAndVision(t *testing.T) {
	specs, err := ParseModelsDev([]byte(modelsDevFixture))
	if err != nil {
		t.Fatal(err)
	}
	gpt5, ok := specs["gpt-5"]
	if !ok || gpt5.MaxContext != 400000 || gpt5.MaxOutput != 128000 || !gpt5.Vision {
		t.Fatalf("gpt-5 inesperado: %+v (ok=%v)", gpt5, ok)
	}
	shared, ok := specs["shared-model"]
	if !ok {
		t.Fatal("falta shared-model")
	}
	// Gana el MaxContext mayor (anthropic, 2000) con su Vision.
	if shared.MaxContext != 2000 || !shared.Vision || shared.Name != "Shared (Anthropic)" {
		t.Fatalf("colisión mal resuelta: %+v", shared)
	}
}

func withOverlay(t *testing.T, specs map[string]Spec) {
	t.Helper()
	prev := modelsDevOverlay.Swap(nil)
	t.Cleanup(func() { modelsDevOverlay.Store(prev) })
	if specs != nil {
		setModelsDevOverlay(specs)
	}
}

func TestLookupPrefersModelsDevOverlay(t *testing.T) {
	withOverlay(t, map[string]Spec{
		"gpt-5":          {Key: "gpt-5", Name: "GPT-5 MD", MaxContext: 999_000, MaxOutput: 111, Vision: true},
		"solo-en-md-xyz": {Key: "solo-en-md-xyz", Name: "Solo MD", MaxContext: 42_000},
	})
	// Exacto del overlay gana a la tabla estática.
	spec, ok := Lookup("openai/gpt-5")
	if !ok || spec.MaxContext != 999_000 || spec.Name != "GPT-5 MD" {
		t.Fatalf("overlay exacto no aplicado: %+v ok=%v", spec, ok)
	}
	// Contención del overlay para modelos que la tabla no conoce.
	spec, ok = Lookup("gateway/solo-en-md-xyz-20260101")
	if !ok || spec.MaxContext != 42_000 {
		t.Fatalf("overlay por contención no aplicado: %+v ok=%v", spec, ok)
	}
	if !SupportsVision("gpt-5") {
		t.Fatal("SupportsVision debe ver el flag del overlay")
	}
	if got := MaxContext("solo-en-md-xyz"); got != 42_000 {
		t.Fatalf("MaxContext=%d, want 42000", got)
	}
}

func TestLookupWithoutOverlayKeepsStaticBehavior(t *testing.T) {
	withOverlay(t, nil)
	spec, ok := Lookup("gpt-5")
	if !ok {
		t.Fatal("gpt-5 debe existir en la tabla estática")
	}
	if spec.MaxContext <= 0 {
		t.Fatalf("spec estática sin contexto: %+v", spec)
	}
}

func TestEmbeddedSnapshotParses(t *testing.T) {
	specs, err := parseModelsDevSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	if len(specs) < 1000 {
		t.Fatalf("snapshot sospechosamente pequeño: %d specs", len(specs))
	}
	gpt5, ok := specs["gpt-5"]
	if !ok || gpt5.MaxContext != 400000 || !gpt5.Vision {
		t.Fatalf("gpt-5 del snapshot inesperado: %+v ok=%v", gpt5, ok)
	}
}
