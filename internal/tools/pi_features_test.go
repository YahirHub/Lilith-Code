package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadOffsetLimit(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(p, []byte("l1\nl2\nl3\nl4\nl5\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	env := Env{Root: dir}
	d, _ := Get("read")
	out, err := d.Run(context.Background(), map[string]any{
		"path":   "a.txt",
		"offset": 2.0,
		"limit":  2.0,
	}, env)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "2: l2") || !strings.Contains(out, "3: l3") {
		t.Fatalf("expected l2/l3 window, got:\n%s", out)
	}
	if !strings.Contains(out, "use offset=4 to continue") {
		t.Fatalf("expected next-offset hint, got:\n%s", out)
	}
}

func TestEditFuzzyQuoteMatch(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "b.txt")
	// The file has a smart quote; the model will hand us an ASCII quote.
	if err := os.WriteFile(p, []byte("alpha \u201Chello\u201D beta\ngamma\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	env := Env{Root: dir}
	if _, err := Execute(context.Background(), "edit", map[string]any{
		"path": "b.txt", "oldString": `alpha "hello" beta`, "newString": "alpha WORLD beta",
	}, env); err != nil {
		t.Fatalf("fuzzy edit failed: %v", err)
	}
	if _, err := Execute(context.Background(), "edit", map[string]any{
		"path": "b.txt", "oldString": "gamma", "newString": "GAMMA",
	}, env); err != nil {
		t.Fatalf("second edit failed: %v", err)
	}
	got, _ := os.ReadFile(p)
	want := "alpha WORLD beta\nGAMMA\n"
	if string(got) != want {
		t.Fatalf("want %q, got %q", want, string(got))
	}
}

func TestEditRejectsEmptyOldString(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "c.txt")
	os.WriteFile(p, []byte("x\n"), 0o644)
	env := Env{Root: dir}
	// The screenshot failure mode: an empty required field must produce a
	// corrective error naming the field, never a bare "empty path"-style
	// engine failure.
	_, err := Execute(context.Background(), "edit", map[string]any{"path": "c.txt", "oldString": "", "newString": "y"}, env)
	if err == nil || !strings.Contains(err.Error(), "missing or empty required parameter") || !strings.Contains(err.Error(), "oldString") {
		t.Fatalf("expected corrective empty-oldString error, got %v", err)
	}
}

func TestEditPreservesBOMCRLF(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "windows.txt")
	before := "\uFEFFalpha\r\nbeta\r\n"
	if err := os.WriteFile(p, []byte(before), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := Execute(context.Background(), "edit", map[string]any{
		"path": "windows.txt", "oldString": "alpha\nbeta", "newString": "ALPHA\nBETA",
	}, Env{Root: dir})
	if err != nil {
		t.Fatalf("edit failed: %v", err)
	}
	if !strings.Contains(out, "1 replacement") {
		t.Fatalf("unexpected result: %q", out)
	}
	got, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	want := "\uFEFFALPHA\r\nBETA\r\n"
	if string(got) != want {
		t.Fatalf("BOM/CRLF not preserved: want %q got %q", want, string(got))
	}
}

func TestEditDoesNotNFKCFuzzyMatch(t *testing.T) {
	// Behavior from the modelkit port: edit uses OpenCode's edit semantics.
	// Its normalization tiers cover typographic quotes/dashes/spaces and
	// trailing whitespace, but NOT NFKC expansion, because NFKC changes text
	// length and offsets and can match a different region than the model
	// intended. Fullwidth text must be matched literally.
	dir := t.TempDir()
	p := filepath.Join(dir, "unicode.txt")
	if err := os.WriteFile(p, []byte("ＡＢＣ\u00A0value\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := Execute(context.Background(), "edit", map[string]any{
		"path":      "unicode.txt",
		"oldString": "ABC value",
		"newString": "normalized",
	}, Env{Root: dir})
	if err == nil {
		t.Fatal("expected not-found error: NFKC fuzzy matching is not applied")
	}
	got, _ := os.ReadFile(p)
	if string(got) != "ＡＢＣ\u00A0value\n" {
		t.Fatalf("file must be untouched on a miss, got %q", got)
	}
	// The NBSP -> space tier still applies when the letters themselves match.
	if _, err := Execute(context.Background(), "edit", map[string]any{
		"path":      "unicode.txt",
		"oldString": "ＡＢＣ value",
		"newString": "normalized",
	}, Env{Root: dir}); err != nil {
		t.Fatalf("typographic/space-normalized match failed: %v", err)
	}
	got, _ = os.ReadFile(p)
	if string(got) != "normalized\n" {
		t.Fatalf("unexpected result: %q", got)
	}
}

func TestEditMismatchReportsCurrentHashAndNearbyLines(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "report.md")
	content := "# Report\n\n## Current section\nactual body\n\n## End\n"
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := Execute(context.Background(), "edit", map[string]any{
		"path":      "report.md",
		"oldString": "## Current section\nstale body",
		"newString": "## Current section\nnew body",
	}, Env{Root: dir})
	if err == nil {
		t.Fatal("expected stale-target error")
	}
	message := err.Error()
	for _, want := range []string{"target text was not found", "current_sha256:", "nearby_current_text:", "3 | ## Current section", "retry_hint: read path="} {
		if !strings.Contains(message, want) {
			t.Fatalf("missing %q in diagnostic:\n%s", want, message)
		}
	}
	got, readErr := os.ReadFile(p)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if string(got) != content {
		t.Fatalf("mismatch must not modify file: %q", got)
	}
}

func TestEditAcceptsClaudeStyleFieldAliasesViaRepair(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "claude.go")
	before := "channel := params.Channels\n"
	if err := os.WriteFile(path, []byte(before), 0o644); err != nil {
		t.Fatal(err)
	}

	out, err := Execute(context.Background(), "edit", map[string]any{
		"path":       "claude.go",
		"old_string": "params.Channels",
		"new_string": "params.Channel",
	}, Env{Root: dir})
	if err != nil {
		t.Fatalf("Claude-style aliases should be repaired: %v", err)
	}
	if !strings.Contains(out, "1 replacement") {
		t.Fatalf("unexpected result: %q", out)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "channel := params.Channel\n" {
		t.Fatalf("unexpected edited content: %q", got)
	}
}

func TestEditRequiresExplicitReplacement(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "safe.txt")
	before := []byte("keep me\n")
	if err := os.WriteFile(path, before, 0o644); err != nil {
		t.Fatal(err)
	}

	_, err := Execute(context.Background(), "edit", map[string]any{
		"path":      "safe.txt",
		"oldString": "keep me",
	}, Env{Root: dir})
	if err == nil || !strings.Contains(err.Error(), "newString") {
		t.Fatalf("missing replacement must be rejected with a corrective error, got %v", err)
	}
	got, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if string(got) != string(before) {
		t.Fatalf("missing replacement must not delete content: %q", got)
	}
}

func TestEditSchemaRequiresCanonicalFields(t *testing.T) {
	def, ok := Get("edit")
	if !ok {
		t.Fatal("edit definition missing")
	}
	data, err := json.Marshal(def.Parameters)
	if err != nil {
		t.Fatal(err)
	}
	schema := string(data)
	for _, want := range []string{`"oldString"`, `"newString"`, `"replaceAll"`, `"path"`} {
		if !strings.Contains(schema, want) {
			t.Fatalf("edit schema missing %s: %s", want, schema)
		}
	}
}

func TestEditMissingTargetGetsCorrectiveError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "diagnostic.txt")
	if err := os.WriteFile(path, []byte("alpha\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := Execute(context.Background(), "edit", map[string]any{
		"path":      "diagnostic.txt",
		"newString": "ALPHA",
	}, Env{Root: dir})
	if err == nil {
		t.Fatal("missing target should fail")
	}
	message := err.Error()
	for _, want := range []string{"missing or empty required parameter", "oldString", "Call edit again"} {
		if !strings.Contains(message, want) {
			t.Fatalf("missing diagnostic %q in %q", want, message)
		}
	}
}
