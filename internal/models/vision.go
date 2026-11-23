package models

import "strings"

// SupportsVision reports whether a model accepts image input. It follows the
// models.dev convention used by OpenCode: a model is vision-capable when its
// catalog entry declares image among its input modalities.
//
// The static catalog marks Vision explicitly only on some entries, so this
// combines, in order:
//  1. the Vision flag of the matched catalog spec;
//  2. well-known vision families (Claude, Gemini, GPT-4o/GPT-5 chat models,
//     Grok vision generations) whose whole line accepts images;
//  3. name heuristics used by providers themselves ("-vl", "vision", "omni").
//
// Unknown models return false: claiming vision a model does not have makes
// providers reject the whole request, while a false negative only degrades
// images to the OCR/reference path, which stays available.
func SupportsVision(id string) bool {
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
