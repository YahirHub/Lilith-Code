package partialjson

import (
	"reflect"
	"testing"
)

func TestParseStrict(t *testing.T) {
	v, err := Parse(`{"a":1,"b":[true,null]}`, AllowAll)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"a": 1.0, "b": []any{true, nil}}
	if !reflect.DeepEqual(v, want) {
		t.Fatalf("got %#v want %#v", v, want)
	}
}

func TestParseRepairsControlChars(t *testing.T) {
	// Literal newline inside a string (gateway-decoded escape defect).
	v, err := Parse("{\"a\":\"line1\nline2\"}", AllowAll)
	if err != nil {
		t.Fatal(err)
	}
	if got := v.(map[string]any)["a"]; got != "line1\nline2" {
		t.Fatalf("got %q", got)
	}
}

func TestParseRepairsInvalidEscape(t *testing.T) {
	v, err := Parse(`{"a":"C:\path"}`, AllowAll)
	if err != nil {
		t.Fatal(err)
	}
	if got := v.(map[string]any)["a"]; got != `C:\path` {
		t.Fatalf("got %q", got)
	}
}

func TestParsePartialObject(t *testing.T) {
	v, err := Parse(`{"path":"/tmp/x","old":"abc`, AllowAll)
	if err != nil {
		t.Fatal(err)
	}
	m := v.(map[string]any)
	if m["path"] != "/tmp/x" || m["old"] != "abc" {
		t.Fatalf("got %#v", m)
	}
}

func TestParsePartialArrayAndNumber(t *testing.T) {
	v, err := Parse(`[1, 2, 3.`, AllowAll)
	if err != nil {
		t.Fatal(err)
	}
	if got := v.([]any); len(got) != 3 || got[2] != 3.0 {
		t.Fatalf("got %#v", got)
	}
}

func TestParsePartialLiteral(t *testing.T) {
	v, err := Parse(`{"ok":tr`, AllowAll)
	if err != nil {
		t.Fatal(err)
	}
	if v.(map[string]any)["ok"] != true {
		t.Fatalf("got %#v", v)
	}
}

func TestParsePartialRejectedWithoutAllow(t *testing.T) {
	if _, err := Parse(`{"a":"abc`, 0); err == nil {
		t.Fatal("expected error for unterminated string with Allow=0")
	}
}

func TestParseTruncatedUnicodeEscape(t *testing.T) {
	v, err := Parse(`{"a":"caf\u00`, AllowAll)
	if err != nil {
		t.Fatal(err)
	}
	if got := v.(map[string]any)["a"]; got != "caf" {
		t.Fatalf("got %q", got)
	}
}

func TestRepairKeepsValidUnicodeEscape(t *testing.T) {
	in := `{"a":"caf\u00e9"}`
	if got := Repair(in); got != in {
		t.Fatalf("Repair changed valid input: %q", got)
	}
}
