package models

import (
	"strings"
	"sync"
)

// visionOverrides holds manual per-model vision flags from the user's
// provider config (providers.Model.Vision, populated by
// providers.syncVisionOverrides whenever providers.json is loaded or saved).
// It exists for models no catalog can know, such as a local GGUF served by
// llama.cpp with an mmproj: the user declares "vision": true on the model
// entry and SupportsVision honors it. Only true entries are stored: a false
// or absent flag never disables catalog-detected vision.
var visionOverrides struct {
	sync.RWMutex
	byKey map[string]bool
}

// SetVisionOverrides replaces the manual vision overrides. Keys are model
// ids in any form; they are stored normalized, like SupportsVision lookups.
// Entries with a false value are ignored (see visionOverrides).
func SetVisionOverrides(overrides map[string]bool) {
	m := make(map[string]bool, len(overrides))
	for id, v := range overrides {
		if !v {
			continue
		}
		if key := Normalize(id); key != "" {
			m[key] = true
		}
	}
	visionOverrides.Lock()
	visionOverrides.byKey = m
	visionOverrides.Unlock()
}

func visionOverridden(id string) bool {
	key := Normalize(id)
	if key == "" {
		return false
	}
	visionOverrides.RLock()
	defer visionOverrides.RUnlock()
	return visionOverrides.byKey[key]
}

// SupportsVision reports whether a model accepts image input. It follows the
// models.dev convention used by OpenCode: a model is vision-capable when its
// catalog entry declares image among its input modalities.
//
// The static catalog marks Vision explicitly only on some entries, so this
// combines, in order:
//  0. a manual override from the provider config ("vision": true on the
//     model entry in providers.json; see SetVisionOverrides);
//  1. the Vision flag of the matched catalog spec;
//  2. well-known vision families (Claude, Gemini, GPT-4o/GPT-5 chat models,
//     Grok vision generations) whose whole line accepts images;
//  3. name heuristics used by providers themselves ("-vl", "vision", "omni").
//
// Unknown models return false: claiming vision a model does not have makes
// providers reject the whole request, while a false negative only degrades
// images to the OCR/reference path, which stays available.
func SupportsVision(id string) bool {
	if visionOverridden(id) {
		return true
	}
	if spec, ok := Lookup(id); ok && spec.Vision {
		return true
	}
	key := Normalize(id)
	if key == "" {
		return false
	}
	for _, prefix := range []string{
		"claude-", "gemini-", "gpt-4o", "gpt-5", "grok-4", "llava",
	} {
		if strings.HasPrefix(key, prefix) {
			return true
		}
	}
	for _, marker := range []string{"-vl", "vision", "-omni", "omni-", "qvq", "internvl"} {
		if strings.Contains(key, marker) {
			return true
		}
	}
	return false
}
