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
