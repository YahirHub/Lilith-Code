package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPatchBasic(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "greet.txt")
	orig := "hello\nworld\nfoo\n"
	if err := os.WriteFile(path, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}
	def, ok := Get("patch")
	if !ok {
		t.Fatal("patch not registered")
	}
	patchText := "--- a/greet.txt\n+++ b/greet.txt\n@@ -1,3 +1,3 @@\n hello\n-world\n+earth\n foo\n"
	env := Env{Root: dir, ModelID: "gpt-5"}
	out, err := def.Run(context.Background(), map[string]any{"patchText": patchText}, env)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if !strings.Contains(out, "1 hunk") {
		t.Errorf("unexpected message: %s", out)
	}
	got, _ := os.ReadFile(path)
	want := "hello\nearth\nfoo\n"
	if string(got) != want {
		t.Errorf("got %q want %q", got, want)
	}
}

func TestPatchContextMismatch(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.txt")
	os.WriteFile(path, []byte("a\nb\nc\n"), 0o644)
	def, _ := Get("patch")
	patchText := "--- a/a.txt\n+++ b/a.txt\n@@ -1,3 +1,3 @@\n a\n-XX\n+d\n c\n"
	env := Env{Root: dir, ModelID: "gpt-5"}
	if _, err := def.Run(context.Background(), map[string]any{"patchText": patchText}, env); err == nil {
		t.Fatal("expected mismatch error")
	}
}

func TestReadRejectsImageWithoutVision(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "logo.png")
	os.WriteFile(path, []byte("\x89PNG\r\n\x1a\nblob"), 0o644)
	def, _ := Get("read")
	env := Env{Root: dir}
	out, err := def.Run(context.Background(), map[string]any{"path": "logo.png"}, env)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "[image png") || !strings.Contains(out, "no vision access") {
		t.Errorf("expected image/no-vision note, got %s", out)
	}
}

func TestReadDirectoryLimit(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"a.txt", "b.txt", "c.txt"} {
		os.WriteFile(filepath.Join(dir, n), []byte("x"), 0o644)
	}
	def, _ := Get("read")
	env := Env{Root: dir}
	out, err := def.Run(context.Background(), map[string]any{"path": ".", "limit": 2}, env)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "truncated at 2 entries of 3") {
		t.Errorf("expected truncation note, got %s", out)
	}
}

func TestPatchPreservesBOMAndCRLF(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "windows.txt")
	if err := os.WriteFile(path, []byte("\uFEFFalpha\r\nbeta\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := Execute(context.Background(), "patch", map[string]any{
		"patchText": "--- a/windows.txt\n+++ b/windows.txt\n@@ -1,2 +1,2 @@\n alpha\n-beta\n+BETA",
	}, Env{Root: dir, ModelID: "gpt-5"})
	if err != nil {
		t.Fatalf("patch failed on CRLF file: %v", err)
	}
	got, _ := os.ReadFile(path)
	want := "\uFEFFalpha\r\nBETA\r\n"
	if string(got) != want {
		t.Fatalf("BOM/CRLF not preserved: want %q got %q", want, got)
	}
}
