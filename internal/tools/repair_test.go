package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	litodo "github.com/lilith/li/internal/todo"
)

// The exact failure from the field: the model emitted edit arguments with an
// empty path and Lilith died with a bare "empty path". After repair, an
// empty required field must become a corrective error that names the field
// and the expected call shape.
func TestRepairEmptyPathYieldsCorrectiveError(t *testing.T) {
	root := t.TempDir()
	_, err := Execute(context.Background(), "edit", map[string]any{
		"path": "", "oldString": "a", "newString": "b",
	}, Env{Root: root})
	if err == nil {
		t.Fatal("empty path must fail")
	}
	msg := err.Error()
	for _, want := range []string{"edit", "\"path\"", "missing or empty required parameter", "Call edit again", "oldString", "newString"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("corrective error missing %q:\n%s", want, msg)
		}
	}
	if strings.Contains(msg, "empty path") && !strings.Contains(msg, "required parameter") {
		t.Fatalf("bare engine failure leaked through: %s", msg)
	}
}

func TestRepairAliasNamesExecuteEdit(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, "a.txt")
	if err := os.WriteFile(p, []byte("hello world\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// path under `filepath`, old/new under their short aliases.
	out, err := Execute(context.Background(), "edit", map[string]any{
		"filepath": "a.txt", "old": "world", "new": "there",
	}, Env{Root: root})
	if err != nil {
		t.Fatalf("aliased edit should execute after repair: %v", err)
	}
	if !strings.Contains(out, "1 replacement") {
		t.Fatalf("unexpected: %q", out)
	}
	got, _ := os.ReadFile(p)
	if string(got) != "hello there\n" {
		t.Fatalf("got %q", got)
	}
}

func TestRepairCoercesStringNumbers(t *testing.T) {
	root := t.TempDir()
	out, err := Execute(context.Background(), "shell", map[string]any{
		"command": "echo repaired", "timeout": "5000",
	}, Env{Root: root})
	if err != nil {
		t.Fatalf("string timeout should be coerced: %v", err)
	}
	if !strings.Contains(out, "repaired") {
		t.Fatalf("unexpected shell output: %q", out)
	}
}

func TestRepairDecodesJSONStringArrays(t *testing.T) {
	manager := litodo.NewManager(nil)
	out, err := Execute(context.Background(), "todowrite", map[string]any{
		"todos": `[{"content":"Plan the work","status":"in_progress"}]`,
	}, Env{Todos: manager})
	if err != nil {
		t.Fatalf("JSON-string todos should decode and execute: %v", err)
	}
	if !strings.Contains(out, "Plan the work") {
		t.Fatalf("unexpected: %q", out)
	}
}

func TestRepairMissingContentNamesField(t *testing.T) {
	root := t.TempDir()
	_, err := Execute(context.Background(), "write", map[string]any{
		"path": "x.txt",
	}, Env{Root: root})
	if err == nil || !strings.Contains(err.Error(), "\"content\"") || !strings.Contains(err.Error(), "Call write again") {
		t.Fatalf("expected corrective error naming content, got %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(root, "x.txt")); !os.IsNotExist(statErr) {
		t.Fatalf("nothing should have been written: %v", statErr)
	}
}
