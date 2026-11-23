package repair

import (
	"reflect"
	"testing"
)

const schema = `{
  "type": "object",
  "properties": {
    "limit": {"type": "integer"},
    "enabled": {"type": "boolean"},
    "name": {"type": "string"},
    "tags": {"type": "array", "items": {"type": "string"}},
    "counts": {"type": "object", "additionalProperties": {"type": "integer"}},
    "items": {"type": "array", "items": {"type": "object", "properties": {"count": {"type": "integer"}}, "required": ["count"]}},
    "pair": {"type": "array", "prefixItems": [{"type": "integer"}, {"type": "boolean"}]}
  },
  "required": ["name"],
  "additionalProperties": false
}`

func TestNumericAndBooleanStrings(t *testing.T) {
	in := map[string]any{"name": "x", "limit": "20", "enabled": "false"}
	out, changed := InputMap(in, []byte(schema))
	if !changed {
		t.Fatal("expected changed")
	}
	if out["limit"] != 20.0 || out["enabled"] != false {
		t.Fatalf("got %#v", out)
	}
}

func TestStringifiedRootObject(t *testing.T) {
	out, changed := Input(`{"name":"x","limit":"3"}`, []byte(schema))
	if !changed {
		t.Fatal("expected changed")
	}
	m := out.(map[string]any)
	if m["limit"] != 3.0 {
		t.Fatalf("got %#v", m)
	}
}

func TestScalarWrappedIntoArray(t *testing.T) {
	in := map[string]any{"name": "x", "tags": "solo"}
	out, _ := InputMap(in, []byte(schema))
	if !reflect.DeepEqual(out["tags"], []any{"solo"}) {
		t.Fatalf("got %#v", out["tags"])
	}
}

func TestStringifiedArray(t *testing.T) {
	in := map[string]any{"name": "x", "tags": `["a","b"]`}
	out, _ := InputMap(in, []byte(schema))
	if !reflect.DeepEqual(out["tags"], []any{"a", "b"}) {
		t.Fatalf("got %#v", out["tags"])
	}
}

func TestNestedAndDictAndTuple(t *testing.T) {
	in := map[string]any{
		"name":   "x",
		"counts": map[string]any{"first": "2"},
		"items":  []any{map[string]any{"count": "5"}},
		"pair":   []any{"2", "false"},
	}
	out, _ := InputMap(in, []byte(schema))
	if out["counts"].(map[string]any)["first"] != 2.0 {
		t.Fatalf("counts: %#v", out["counts"])
	}
	if out["items"].([]any)[0].(map[string]any)["count"] != 5.0 {
		t.Fatalf("items: %#v", out["items"])
	}
	if !reflect.DeepEqual(out["pair"], []any{2.0, false}) {
		t.Fatalf("pair: %#v", out["pair"])
	}
}

func TestPlaceholderDroppedAndUnknownKeyDropped(t *testing.T) {
	in := map[string]any{"name": "x", "limit": nil, "bogus": 1.0}
	out, _ := InputMap(in, []byte(schema))
	if _, has := out["limit"]; has {
		t.Fatalf("limit placeholder should be dropped: %#v", out)
	}
	if _, has := out["bogus"]; has {
		t.Fatalf("bogus should be dropped: %#v", out)
	}
}

func TestUnrepairableLeftAlone(t *testing.T) {
	in := map[string]any{"name": "x", "limit": "abc"}
	out, changed := InputMap(in, []byte(schema))
	if changed || out["limit"] != "abc" {
		t.Fatalf("got %#v changed=%v", out, changed)
	}
}
