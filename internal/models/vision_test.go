package models

import "testing"

func TestSupportsVision(t *testing.T) {
	vision := []string{
		"claude-sonnet-4-6", "anthropic/claude-opus-4-8", "gemini-2.5-pro",
		"gpt-5.5", "gpt-4o-mini", "grok-4.5", "qwen3-vl-235b", "mimo-v2-omni",
		"some-provider/llava-1.6",
	}
	for _, id := range vision {
		if !SupportsVision(id) {
			t.Errorf("SupportsVision(%q) = false, want true", id)
		}
	}
	textOnly := []string{
		"deepseek-v4-pro", "kimi-k2", "glm-5.2", "unknown-model-xyz", "",
	}
	for _, id := range textOnly {
		if SupportsVision(id) {
			t.Errorf("SupportsVision(%q) = true, want false", id)
		}
	}
}

func TestSupportsVisionManualOverride(t *testing.T) {
	// The user's case: a GGUF served by llama.cpp with an mmproj, under a
	// path-like id no catalog knows. Without the flag it must stay false;
	// with "vision": true in providers.json it must turn true.
	const gguf = "/models/Qwen3.8-27B-Uncensored-IQ4_XS.gguf"
	if SupportsVision(gguf) {
		t.Fatalf("precondition: SupportsVision(%q) = true without override, want false", gguf)
	}
	SetVisionOverrides(map[string]bool{gguf: true})
	defer SetVisionOverrides(nil)
	if !SupportsVision(gguf) {
		t.Errorf("SupportsVision(%q) = false with manual override, want true", gguf)
	}
	// A false entry must not disable catalog-detected vision.
	SetVisionOverrides(map[string]bool{"claude-sonnet-4-6": false})
	if !SupportsVision("claude-sonnet-4-6") {
		t.Error("SupportsVision(claude-sonnet-4-6) = false, want true: vision:false must not override the catalog")
	}
	if SupportsVision(gguf) {
		t.Errorf("SupportsVision(%q) = true after overrides were replaced, want false", gguf)
	}
}
