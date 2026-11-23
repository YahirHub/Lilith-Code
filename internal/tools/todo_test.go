package tools

import (
	"context"
	"strings"
	"testing"

	litodo "github.com/lilith/li/internal/todo"
)

func TestTodowriteIsAlwaysAvailable(t *testing.T) {
	got := Select("corrige el bug del selector y ejecuta las pruebas")
	joined := strings.Join(got, ",")
	if !strings.Contains(joined, "todowrite") {
		t.Fatalf("todowrite should be present in the full set: %v", got)
	}
}

func TestTodowriteAtomicUpdates(t *testing.T) {
	manager := litodo.NewManager(nil)
	env := Env{Todos: manager}
	ctx := context.Background()
	out, err := Execute(ctx, "todowrite", map[string]any{
		"todos": []any{
			map[string]any{"content": "Inspect implementation", "status": "in_progress"},
			map[string]any{"content": "Run tests", "status": "pending"},
		},
	}, env)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Todo plan revision 1") {
		t.Fatalf("out=%q", out)
	}

	out, err = Execute(ctx, "todowrite", map[string]any{
		"todos": []any{
			map[string]any{"content": "Inspect implementation", "status": "completed"},
			map[string]any{"content": "Run tests", "status": "in_progress"},
		},
	}, env)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Inspect implementation") || !strings.Contains(out, "completed") || !strings.Contains(out, "Run tests") || !strings.Contains(out, "in_progress") {
		t.Fatalf("unexpected authoritative update: %q", out)
	}
}

func TestTodowriteRejectsMissingManager(t *testing.T) {
	_, err := Execute(context.Background(), "todowrite", map[string]any{"todos": []any{}}, Env{})
	if err == nil || !strings.Contains(err.Error(), "unavailable") {
		t.Fatalf("err=%v", err)
	}
}
