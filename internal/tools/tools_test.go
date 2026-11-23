package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSelectReturnsFullSetAlways(t *testing.T) {
	got := Select("hola")
	joined := strings.Join(got, ",")
	for _, want := range []string{"shell", "read", "edit", "write", "glob", "grep", "webfetch", "websearch", "todowrite", "skill", "subagent"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("full set missing %s: %v", want, got)
		}
	}
	if len(got) != len(Names()) {
		t.Fatalf("Select must return the complete registered set: %d vs %d", len(got), len(Names()))
	}
}

func TestCatalogHasNoLegacyGenericTools(t *testing.T) {
	joined := "," + strings.Join(Names(), ",") + ","
	for _, gone := range []string{"str_replace", "read_files", "create_file", "write_file", "append_file", "apply_diff", "list_directory", "run_terminal_command", "code_search", "read_url", "web_search", "todo_write", "plan_question", "list_skills", "skill_read", "skill_search", "skill_files", "tool_search", "Agent"} {
		if strings.Contains(joined, ","+gone+",") {
			t.Fatalf("legacy tool %s must not be registered: %v", gone, Names())
		}
	}
}

func TestPublicToolCatalogIsTheOpenCodeSetPlusLilithTools(t *testing.T) {
	joined := "," + strings.Join(Names(), ",") + ","
	for _, want := range []string{"shell", "read", "edit", "write", "patch", "glob", "grep", "webfetch", "websearch", "question", "todowrite", "skill", "subagent", "ssh_remote", "gitzip", "browser", "extract_image_text", "memory_read", "knowledge_search"} {
		if !strings.Contains(joined, ","+want+",") {
			t.Fatalf("%s should be public: %v", want, Names())
		}
	}
}

func TestWriteReadAndReplace(t *testing.T) {
	root := t.TempDir()
	env := Env{Root: root}
	ctx := context.Background()

	if _, err := Execute(ctx, "write", map[string]any{
		"path": "web/index.html", "content": "<h1>gatitos</h1>",
	}, env); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(root, "web", "index.html"))
	if err != nil || string(data) != "<h1>gatitos</h1>" {
		t.Fatalf("archivo no escrito: %v %q", err, data)
	}

	out, err := Execute(ctx, "read", map[string]any{"path": "web/index.html"}, env)
	if err != nil || !strings.Contains(out, "gatitos") {
		t.Fatalf("lectura fallida: %v %q", err, out)
	}

	if _, err := Execute(ctx, "edit", map[string]any{
		"path": "web/index.html", "oldString": "gatitos", "newString": "michis",
	}, env); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(filepath.Join(root, "web", "index.html"))
	if string(data) != "<h1>michis</h1>" {
		t.Fatalf("reemplazo fallido: %q", data)
	}
}

func TestPlaceholderPathsNeverCreateFiles(t *testing.T) {
	root := t.TempDir()
	env := Env{Root: root}
	for _, path := range []string{"null", "./null", `.\null`, "NULL", "undefined", "nil", "<nil>", "(null)"} {
		_, err := Execute(context.Background(), "write", map[string]any{
			"path": path, "content": "must not be written",
		}, env)
		if err == nil || !strings.Contains(strings.ToLower(err.Error()), "placeholder path") {
			t.Fatalf("path %q should be rejected explicitly, err=%v", path, err)
		}
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("placeholder calls created project files: %v", entries)
	}
}

func TestPreflightCreateFileDetectsExistingWithoutWriting(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "existing.txt")
	if err := os.WriteFile(path, []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	result, exists, err := PreflightCreateFile(root, "existing.txt")
	if err != nil {
		t.Fatal(err)
	}
	if !exists || !strings.HasPrefix(result, "FILE_EXISTS:") {
		t.Fatalf("existing target should be detected: exists=%v result=%q", exists, result)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "original" {
		t.Fatalf("preflight must not modify the target: %q", got)
	}

	result, exists, err = PreflightCreateFile(root, "missing.txt")
	if err != nil || exists || result != "" {
		t.Fatalf("missing target should pass preflight: exists=%v result=%q err=%v", exists, result, err)
	}
}

func TestEditReplaceAllNoOpSucceedsWithoutRewrite(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "a.txt")
	before := []byte("alpha\nbeta\n")
	if err := os.WriteFile(path, before, 0o644); err != nil {
		t.Fatal(err)
	}
	env := Env{Root: root}
	out, err := Execute(context.Background(), "edit", map[string]any{
		"path": "a.txt", "oldString": "alpha", "newString": "alpha", "replaceAll": true,
	}, env)
	if err != nil {
		t.Fatalf("un reemplazo idempotente debe ser éxito: %v", err)
	}
	if !strings.Contains(out, "no changes needed") {
		t.Fatalf("salida inesperada: %q", out)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(before) {
		t.Fatalf("el archivo no debía cambiar: %q", got)
	}
}

func TestEditValidatesCurrentFileWithoutPriorRead(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "a.txt")
	if err := os.WriteFile(path, []byte("alpha\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := Execute(context.Background(), "edit", map[string]any{
		"path":      "a.txt",
		"oldString": "alpha",
		"newString": "ALPHA",
	}, Env{Root: root})
	if err != nil {
		t.Fatalf("edit should validate current disk content itself: %v", err)
	}
	got, _ := os.ReadFile(path)
	if string(got) != "ALPHA\n" {
		t.Fatalf("unexpected content: %q", got)
	}
}

func TestPatchValidatesCurrentFileWithoutPriorRead(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "a.txt")
	if err := os.WriteFile(path, []byte("alpha\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := Execute(context.Background(), "patch", map[string]any{
		"path":      "a.txt",
		"patchText": "@@ -1,1 +1,1 @@\n-alpha\n+ALPHA",
	}, Env{Root: root, ModelID: "gpt-5"})
	if err != nil {
		t.Fatalf("patch should validate current disk content itself: %v", err)
	}
	got, _ := os.ReadFile(path)
	if string(got) != "ALPHA\n" {
		t.Fatalf("unexpected content: %q", got)
	}
}

// Path escape used to be rejected, but skills stored under ~/.li/skills need
// to read their own assets/scripts via absolute paths. The tool surface now
// trusts the caller (skills are user-authored) so we no longer enforce a
// project-boundary check here.

func TestGlobDoubleStar(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "a", "b"), 0o755)
	os.WriteFile(filepath.Join(root, "a", "b", "x.go"), []byte("package a"), 0o644)
	os.WriteFile(filepath.Join(root, "a", "y.txt"), []byte("t"), 0o644)
	out, err := Execute(context.Background(), "glob", map[string]any{"pattern": "**/*.go"}, Env{Root: root})
	if err != nil || !strings.Contains(out, "a/b/x.go") || strings.Contains(out, "y.txt") {
		t.Fatalf("glob incorrecto: %v %q", err, out)
	}
}

func TestPromptInfoOnlyIncludesActiveTools(t *testing.T) {
	lines, guidelines := PromptInfo([]string{"edit"})
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "edit: Replace an exact text block") {
		t.Fatalf("missing active tool snippet: %q", joined)
	}
	if strings.Contains(joined, "shell") {
		t.Fatalf("inactive tool leaked into prompt metadata: %q", joined)
	}
	if len(guidelines) == 0 {
		t.Fatal("expected edit prompt guidelines")
	}
}

func TestMemoryWriteRejectsPlaceholderPath(t *testing.T) {
	root := t.TempDir()
	_, err := Execute(context.Background(), "memory_write", map[string]any{
		"path": "null", "content": "must not be written",
	}, Env{MemoryDir: root})
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "placeholder path") {
		t.Fatalf("memory placeholder path should be rejected, err=%v", err)
	}
	entries, readErr := os.ReadDir(root)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if len(entries) != 0 {
		t.Fatalf("memory placeholder created files: %v", entries)
	}
}
