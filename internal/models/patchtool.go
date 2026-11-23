package models

import (
	"strconv"
	"strings"
)

// SupportsPatchTool reports whether the model may use the unified-diff
// `patch` tool. The decision stays name/family-based on purpose:
// models.dev does not encode a per-model patch capability, so the
// models.dev overlay (modelsdev.go) feeds context/output limits and
// vision only. This mirrors OpenCode's gate: the patch format is only
// offered to GPT-5-class and newer OpenAI models, which follow the format
// reliably; every other model uses `edit` instead.
func SupportsPatchTool(id string) bool {
	low := strings.ToLower(strings.TrimSpace(id))
	if i := strings.LastIndex(low, "/"); i >= 0 {
		low = low[i+1:]
	}
	if !strings.HasPrefix(low, "gpt-") || strings.Contains(low, "-oss") {
		return false
	}
	rest := strings.TrimPrefix(low, "gpt-")
	num := ""
	for _, r := range rest {
		if r >= '0' && r <= '9' {
			num += string(r)
			continue
		}
		break
	}
	if num == "" {
		return false
	}
	major, err := strconv.Atoi(num)
	return err == nil && major >= 5
}
