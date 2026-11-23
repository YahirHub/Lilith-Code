package models

import "testing"

func TestSupportsPatchTool(t *testing.T) {
	for _, id := range []string{"gpt-5", "gpt-5.5", "openai/gpt-5-codex", "gpt-6"} {
		if !SupportsPatchTool(id) {
			t.Errorf("%s should support patch", id)
		}
	}
	for _, id := range []string{"gpt-4o", "gpt-4.1", "gpt-5-oss", "claude-sonnet-4-5", "deepseek-v4-pro", ""} {
		if SupportsPatchTool(id) {
			t.Errorf("%s should NOT support patch", id)
		}
	}
}
