// Package repair fixes tool-call inputs against the tool's JSON Schema
// before strict validation, porting the semantics of OpenCode's
// packages/core/src/plugin/tool-input-repair.ts.
//
// Repairs apply only when the schema unambiguously supports them:
//
//   - stringified root or nested object: '{"limit":"20"}' -> {"limit":20}
//   - numeric/boolean strings: {"limit":"20","enabled":"false"} -> {20,false}
//   - optional null or empty-object placeholders are dropped
//   - stringified arrays, or a compatible scalar wrapped into an array
//   - positional tuples (prefixItems) repaired element by element
//   - typed dictionaries (additionalProperties schema) repaired per value
//   - undeclared keys dropped only when additionalProperties is false
//
// Anything ambiguous is returned untouched; strict validation afterwards
// remains the caller's job.
package repair

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"
)

const maxDepth = 6

// Input repairs a decoded tool input (usually map[string]any) against a JSON
// Schema given as raw JSON. It returns the repaired value and whether any
// repair changed something.
func Input(value any, schemaJSON []byte) (any, bool) {
	if len(schemaJSON) == 0 {
		return value, false
	}
	var root map[string]any
	if err := json.Unmarshal(schemaJSON, &root); err != nil {
		return value, false
	}
	out := repairValue(value, root, root, 0)
	return out, !deepEqual(value, out)
}

// InputMap is Input for the common object-input case.
func InputMap(value map[string]any, schemaJSON []byte) (map[string]any, bool) {
	out, changed := Input(value, schemaJSON)
	if m, ok := out.(map[string]any); ok {
		return m, changed
	}
	return value, false
}

func repairValue(value any, schema, root map[string]any, depth int) any {
	if depth > maxDepth || schema == nil {
		return value
	}
	if ref, ok := schema["$ref"].(string); ok && ref != "" {
		target := resolveRef(ref, root)
		if target == nil {
			return value
		}
		return repairValue(value, target, root, depth+1)
	}
	switch t := schema["type"].(type) {
	case []any:
		if value == nil && containsStr(t, "null") {
			return value
		}
		if containsStr(t, typeOf(value)) {
			return value
		}
		var nonNull []string
		for _, e := range t {
			if s, ok := e.(string); ok && s != "null" {
				nonNull = append(nonNull, s)
			}
		}
		if len(nonNull) == 1 {
			clone := cloneSchema(schema)
			clone["type"] = nonNull[0]
			return repairValue(value, clone, root, depth+1)
		}
		return value
	case string:
		switch t {
		case "number", "integer":
			s, ok := value.(string)
			if !ok || strings.TrimSpace(s) == "" {
				return value
			}
			f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
			if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
				return value
			}
			if t == "integer" && (f != math.Trunc(f) || math.Abs(f) > 9007199254740991) {
				return value
			}
			return f
		case "boolean":
			if s, ok := value.(string); ok {
				if s == "true" {
					return true
				}
				if s == "false" {
					return false
				}
			}
			return value
		case "object":
			return repairObject(value, schema, root, depth)
		case "array":
			return repairArray(value, schema, root, depth)
		}
		return value
	}
	// No concrete type: try anyOf/oneOf with exactly one plausible branch.
	branches := branchList(schema)
	if branches == nil || value == nil {
		return value
	}
	for _, b := range branches {
		if bt, ok := b["type"].(string); ok && bt == typeOf(value) {
			return value // a branch already accepts it as-is
		}
		if _, has := b["type"]; !has {
			return value
		}
	}
	var candidates []map[string]any
	for _, b := range branches {
		if bt, ok := b["type"].(string); ok && bt != "null" {
			candidates = append(candidates, b)
		}
	}
	if len(candidates) == 1 {
		return repairValue(value, candidates[0], root, depth+1)
	}
	return value
}

func repairObject(value any, schema, root map[string]any, depth int) any {
	parsed := value
	if s, ok := value.(string); ok {
		var decoded any
		if err := json.Unmarshal([]byte(s), &decoded); err == nil {
			parsed = decoded
		}
	}
	obj, ok := parsed.(map[string]any)
	if !ok {
		return value
	}
	props, _ := schema["properties"].(map[string]any)
	required := strSet(schema["required"])
	_, hasPattern := schema["patternProperties"]
	_, composed := hasComposition(schema)
	addProps := schema["additionalProperties"]

	out := make(map[string]any, len(obj))
	for key, cur := range obj {
		propRaw, declared := props[key]
		if !declared {
			if addProps == false && !hasPattern && !composed {
				continue // undeclared key, schema forbids it: drop
			}
			if ap, ok := addProps.(map[string]any); ok && !hasPattern {
				out[key] = repairValue(cur, ap, root, depth+1)
			} else {
				out[key] = cur
			}
			continue
		}
		prop, ok := propRaw.(map[string]any)
		if !ok {
			out[key] = cur
			continue
		}
		// Drop null / {} placeholders for optional plain-typed properties.
		if !required[key] && isPlain(prop) && !composed {
			if cur == nil {
				continue
			}
			if m, isMap := cur.(map[string]any); isMap && len(m) == 0 && prop["type"] != "object" {
				continue
			}
		}
		out[key] = repairValue(cur, prop, root, depth+1)
	}
	return out
}

func repairArray(value any, schema, root map[string]any, depth int) any {
	parsed := value
	if s, ok := value.(string); ok {
		var decoded any
		if err := json.Unmarshal([]byte(s), &decoded); err == nil {
			parsed = decoded
		}
	}
	// Tuple schemas: prefixItems, or items as an array (draft-07 style).
	var tuple []any
	if pi, ok := schema["prefixItems"].([]any); ok {
		tuple = pi
	} else if ia, ok := schema["items"].([]any); ok {
		tuple = ia
	}
	if arr, ok := parsed.([]any); ok {
		out := make([]any, len(arr))
		for i, item := range arr {
			var member map[string]any
			if tuple != nil {
				if i < len(tuple) {
					member, _ = tuple[i].(map[string]any)
				} else if ai, ok := schema["additionalItems"].(map[string]any); ok {
					member = ai
				} else if _, isPrefix := schema["prefixItems"]; !isPrefix {
					member, _ = schema["items"].(map[string]any)
				}
			} else {
				member, _ = schema["items"].(map[string]any)
			}
			if member != nil {
				out[i] = repairValue(item, member, root, depth+1)
			} else {
				out[i] = item
			}
		}
		return out
	}
	if tuple != nil {
		return value
	}
	items, ok := schema["items"].(map[string]any)
	if !ok {
		return value
	}
	repaired := repairValue(parsed, items, root, depth+1)
	if compatibleWith(repaired, items) {
		return []any{repaired}
	}
	return value
}

func compatibleWith(v any, schema map[string]any) bool {
	t, _ := schema["type"].(string)
	switch t {
	case "object":
		_, ok := v.(map[string]any)
		return ok
	case "array":
		_, ok := v.([]any)
		return ok
	case "integer":
		f, ok := v.(float64)
		return ok && f == math.Trunc(f) && math.Abs(f) <= 9007199254740991
	case "number":
		_, ok := v.(float64)
		return ok
	case "string":
		_, ok := v.(string)
		return ok
	case "boolean":
		_, ok := v.(bool)
		return ok
	}
	return false
}

func resolveRef(ref string, root map[string]any) map[string]any {
	var defs any
	var name string
	switch {
	case strings.HasPrefix(ref, "#/$defs/"):
		defs = root["$defs"]
		name = ref[len("#/$defs/"):]
	case strings.HasPrefix(ref, "#/definitions/"):
		defs = root["definitions"]
		name = ref[len("#/definitions/"):]
	default:
		return nil
	}
	name = strings.ReplaceAll(strings.ReplaceAll(name, "~1", "/"), "~0", "~")
	m, ok := defs.(map[string]any)
	if !ok {
		return nil
	}
	target, _ := m[name].(map[string]any)
	return target
}

func branchList(schema map[string]any) []map[string]any {
	for _, key := range []string{"anyOf", "oneOf"} {
		if raw, ok := schema[key].([]any); ok {
			out := make([]map[string]any, 0, len(raw))
			for _, e := range raw {
				if m, ok := e.(map[string]any); ok {
					out = append(out, m)
				}
			}
			return out
		}
	}
	return nil
}

func hasComposition(schema map[string]any) (string, bool) {
	for _, key := range []string{"allOf", "anyOf", "oneOf"} {
		if _, ok := schema[key]; ok {
			return key, true
		}
	}
	return "", false
}

// isPlain reports whether a property schema is a bare single-type schema
// with no composition/enum/const/ref/nullable keywords.
func isPlain(prop map[string]any) bool {
	t, ok := prop["type"].(string)
	if !ok || t == "null" {
		return false
	}
	for _, kw := range []string{"anyOf", "oneOf", "allOf", "enum", "const", "$ref", "nullable"} {
		if _, has := prop[kw]; has {
			return false
		}
	}
	return true
}

func typeOf(v any) string {
	switch v.(type) {
	case map[string]any:
		return "object"
	case []any:
		return "array"
	case string:
		return "string"
	case bool:
		return "boolean"
	case float64, float32, int, int64, json.Number:
		return "number"
	case nil:
		return "null"
	}
	return ""
}

func containsStr(list []any, want string) bool {
	for _, e := range list {
		if s, ok := e.(string); ok && s == want {
			return true
		}
	}
	return false
}

func strSet(raw any) map[string]bool {
	out := map[string]bool{}
	if arr, ok := raw.([]any); ok {
		for _, e := range arr {
			if s, ok := e.(string); ok {
				out[s] = true
			}
		}
	}
	return out
}

func cloneSchema(schema map[string]any) map[string]any {
	out := make(map[string]any, len(schema))
	for k, v := range schema {
		out[k] = v
	}
	return out
}

func deepEqual(a, b any) bool {
	ab, err1 := json.Marshal(a)
	bb, err2 := json.Marshal(b)
	return err1 == nil && err2 == nil && string(ab) == string(bb)
}
