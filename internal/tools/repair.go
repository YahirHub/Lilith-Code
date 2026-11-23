package tools

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	mkrepair "github.com/ThowiLabs/modelkit/repair"
)

// Tool-input repair, applied to EVERY built-in tool call in Execute before
// hooks, validation and execution (the OpenCode modelkit/repair stage).
//
// Two layers, neither of which is part of any tool's canonical schema:
//  1. Parameter-name mapping: models trained on other agents emit the same
//     argument under a different name (file/filepath/filename for path,
//     old/old_str for oldString, ...). When the canonical name is absent and
//     exactly one known alias is present, the value moves to the canonical
//     name. Aliases only apply when the canonical name is a real property of
//     that tool's schema and the alias is not.
//  2. modelkit/repair against the tool's JSON schema: JSON-encoded strings
//     decoded into objects/arrays, string scalars coerced to the declared
//     number/boolean types, float integrals narrowed to integers.
//
// After repair, a still-missing or empty required parameter produces a
// corrective error (CorrectiveArgError) that tells the model exactly what to
// fix, instead of a bare engine failure like "empty path".

var paramAliases = map[string][]string{
	"path":       {"file", "filepath", "file_path", "filename", "fileName", "filePath"},
	"oldString":  {"old", "old_str", "old_string", "oldText", "old_text", "search", "find"},
	"newString":  {"new", "new_str", "new_string", "newText", "new_text", "replace", "replacement"},
	"content":    {"contents", "text", "data", "body"},
	"command":    {"cmd", "script"},
	"pattern":    {"query", "regex"},
	"url":        {"uri", "href", "link"},
	"patchText":  {"patch", "diff", "patch_text"},
	"session_id": {"task_id", "taskId", "sessionId"},
	"timeout":    {"timeout_seconds", "timeoutSeconds", "timeout_ms"},
	"workdir":    {"cwd", "working_dir", "directory"},
	"todos":      {"tasks"},
	"name":       {"skill", "id", "skill_name"},
	"questions":  {"question"},
}

// paramsMap returns a tool's JSON schema as a map. Most definitions use a
// map literal; a few use ordered structs (so `path` serializes before a
// large `content` body) and are converted through a JSON round-trip.
func paramsMap(def Definition) map[string]any {
	if m, ok := def.Parameters.(map[string]any); ok {
		return m
	}
	data, err := json.Marshal(def.Parameters)
	if err != nil {
		return nil
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		return nil
	}
	return m
}

// RepairToolArgs normalizes args for the named tool definition.
func RepairToolArgs(def Definition, args map[string]any) map[string]any {
	params := paramsMap(def)
	props, _ := params["properties"].(map[string]any)
	if len(props) == 0 {
		return args
	}
	out := make(map[string]any, len(args))
	for k, v := range args {
		out[k] = v
	}
	// 1) alias mapping
	for canonical, aliases := range paramAliases {
		if _, isProp := props[canonical]; !isProp {
			continue
		}
		if _, present := out[canonical]; present {
			continue
		}
		for _, alias := range aliases {
			if _, aliasIsProp := props[alias]; aliasIsProp {
				continue
			}
			if v, ok := out[alias]; ok {
				out[canonical] = v
				delete(out, alias)
				break
			}
		}
	}
	// 2) JSON-string decoding for object/array properties
	for name, rawProp := range props {
		prop, _ := rawProp.(map[string]any)
		typ, _ := prop["type"].(string)
		if typ != "object" && typ != "array" {
			continue
		}
		s, ok := out[name].(string)
		if !ok {
			continue
		}
		s = strings.TrimSpace(s)
		if (typ == "array" && strings.HasPrefix(s, "[")) || (typ == "object" && strings.HasPrefix(s, "{")) {
			var decoded any
			if err := json.Unmarshal([]byte(s), &decoded); err == nil {
				out[name] = decoded
			}
		}
	}
	// 3) schema-driven coercion via modelkit/repair
	schemaJSON, err := json.Marshal(params)
	if err != nil {
		return out
	}
	repaired, _ := mkrepair.InputMap(out, schemaJSON)
	return repaired
}

// MissingRequired lists the schema-required parameters that are absent, nil
// or empty strings after repair.
func MissingRequired(def Definition, args map[string]any) []string {
	params := paramsMap(def)
	var required []string
	switch r := params["required"].(type) {
	case []string:
		required = r
	case []any:
		for _, v := range r {
			if s, ok := v.(string); ok {
				required = append(required, s)
			}
		}
	}
	var missing []string
	for _, name := range required {
		v, ok := args[name]
		if !ok || v == nil {
			missing = append(missing, name)
			continue
		}
		if s, ok := v.(string); ok && strings.TrimSpace(s) == "" {
			missing = append(missing, name)
		}
	}
	sort.Strings(missing)
	return missing
}

// CorrectiveArgError builds the actionable error returned to the model when
// required parameters are still missing after repair: it names the tool, the
// missing fields with their types/descriptions, and the full required shape,
// so the model can fix the call in one retry instead of guessing.
func CorrectiveArgError(def Definition, missing []string) error {
	params := paramsMap(def)
	props, _ := params["properties"].(map[string]any)
	describe := func(name string) string {
		prop, _ := props[name].(map[string]any)
		typ, _ := prop["type"].(string)
		if typ == "" {
			typ = "value"
		}
		desc, _ := prop["description"].(string)
		if len(desc) > 90 {
			desc = strings.TrimSpace(desc[:90]) + "…"
		}
		if desc != "" {
			return fmt.Sprintf("%q (%s — %s)", name, typ, desc)
		}
		return fmt.Sprintf("%q (%s)", name, typ)
	}
	missingDescs := make([]string, 0, len(missing))
	for _, name := range missing {
		missingDescs = append(missingDescs, describe(name))
	}
	var allRequired []string
	switch r := params["required"].(type) {
	case []string:
		allRequired = r
	case []any:
		for _, v := range r {
			if s, ok := v.(string); ok {
				allRequired = append(allRequired, s)
			}
		}
	}
	requiredDescs := make([]string, 0, len(allRequired))
	for _, name := range allRequired {
		requiredDescs = append(requiredDescs, describe(name))
	}
	return fmt.Errorf("invalid arguments for tool %q: missing or empty required parameter(s): %s. Nothing was executed. Call %s again with all required parameters: %s",
		def.Name, strings.Join(missingDescs, ", "), def.Name, strings.Join(requiredDescs, ", "))
}
