package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// extractConfirmCode pulls the confirm-XXXX code out of a STASHED result.
func extractConfirmCode(t *testing.T, result string) string {
	t.Helper()
	i := strings.Index(result, "confirm-")
	if i < 0 {
		t.Fatalf("result has no confirm code: %q", result)
	}
	code := result[i:]
	if len(code) > len("confirm-")+confirmCodeLength {
		code = code[:len("confirm-")+confirmCodeLength]
	}
	return code
}

func TestInterceptLegacyWriteStashesAndConfirmCreates(t *testing.T) {
	resetPendingWritesForTest()
	root := t.TempDir()
	content := []byte("<html><body>hola</body></html>\n")

	result, err := InterceptLegacyWrite(root, "write", "game-recommendations.html", content)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(result, "STASHED:") {
		t.Fatalf("complete legacy write to a missing target must be stashed: %q", result)
	}
	code := extractConfirmCode(t, result)

	// Nothing is written before confirmation.
	if _, err := os.Stat(filepath.Join(root, "game-recommendations.html")); !os.IsNotExist(err) {
		t.Fatalf("file must not exist before confirm_write: %v", err)
	}

	out, err := ConfirmPendingWrite(context.Background(), root, code)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out, "CONFIRMED "+code) {
		t.Fatalf("confirm must report CONFIRMED with the code: %q", out)
	}
	data, err := os.ReadFile(filepath.Join(root, "game-recommendations.html"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != string(content) {
		t.Fatalf("confirmed file must hold the exact stashed content: %q vs %q", data, content)
	}
}

func TestConfirmWriteCodeIsSingleUse(t *testing.T) {
	resetPendingWritesForTest()
	root := t.TempDir()

	result, err := InterceptLegacyWrite(root, "write", "once.txt", []byte("first"))
	if err != nil {
		t.Fatal(err)
	}
	code := extractConfirmCode(t, result)

	if _, err := ConfirmPendingWrite(context.Background(), root, code); err != nil {
		t.Fatal(err)
	}
	out, err := ConfirmPendingWrite(context.Background(), root, code)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out, "CONFIRM_NOT_FOUND:") {
		t.Fatalf("a consumed code must not confirm twice: %q", out)
	}
	data, err := os.ReadFile(filepath.Join(root, "once.txt"))
	if err != nil || string(data) != "first" {
		t.Fatalf("file must keep the first confirmed content: %v %q", err, data)
	}
}

func TestConfirmWriteUnknownAndEmptyCodes(t *testing.T) {
	resetPendingWritesForTest()
	root := t.TempDir()

	out, err := ConfirmPendingWrite(context.Background(), root, "confirm-zzzzzz")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out, "CONFIRM_NOT_FOUND:") {
		t.Fatalf("unknown code must be an explicit CONFIRM_NOT_FOUND: %q", out)
	}
	out, err = ConfirmPendingWrite(context.Background(), root, "  ")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out, "CONFIRM_INVALID:") {
		t.Fatalf("empty code must be an explicit CONFIRM_INVALID: %q", out)
	}
}

func TestConfirmWriteDoesNotClobberFileCreatedMeanwhile(t *testing.T) {
	resetPendingWritesForTest()
	root := t.TempDir()

	result, err := InterceptLegacyWrite(root, "write", "race.txt", []byte("stashed"))
	if err != nil {
		t.Fatal(err)
	}
	code := extractConfirmCode(t, result)

	// Someone else creates the target after the stash.
	if err := os.WriteFile(filepath.Join(root, "race.txt"), []byte("meanwhile"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := ConfirmPendingWrite(context.Background(), root, code)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out, "CONFIRM_TARGET_EXISTS:") {
		t.Fatalf("create confirm must refuse a target that appeared meanwhile: %q", out)
	}
	data, err := os.ReadFile(filepath.Join(root, "race.txt"))
	if err != nil || string(data) != "meanwhile" {
		t.Fatalf("the meanwhile file must be untouched: %v %q", err, data)
	}
}

func TestInterceptLegacyWriteStashReplaceExisting(t *testing.T) {
	resetPendingWritesForTest()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "page.html"), []byte("old version"), 0o644); err != nil {
		t.Fatal(err)
	}

	result, err := InterceptLegacyWrite(root, "write", "page.html", []byte("new version"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(result, "STASHED:") || !strings.Contains(result, "NOT modified") {
		t.Fatalf("legacy write over an existing target must stash a replacement: %q", result)
	}
	code := extractConfirmCode(t, result)

	// The existing file is untouched until the code is confirmed.
	data, err := os.ReadFile(filepath.Join(root, "page.html"))
	if err != nil || string(data) != "old version" {
		t.Fatalf("existing file changed before confirmation: %v %q", err, data)
	}

	out, err := ConfirmPendingWrite(context.Background(), root, code)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out, "CONFIRMED "+code) || !strings.Contains(out, "replaced page.html") {
		t.Fatalf("confirm must report the replacement: %q", out)
	}
	data, err = os.ReadFile(filepath.Join(root, "page.html"))
	if err != nil || string(data) != "new version" {
		t.Fatalf("confirmed replacement must hold the stashed content: %v %q", err, data)
	}
}

func TestInterceptLegacyWriteWithoutContentKeepsRedirects(t *testing.T) {
	resetPendingWritesForTest()
	root := t.TempDir()

	result, err := InterceptLegacyWrite(root, "write", "missing.txt", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(result, "USE_CREATE_FILE:") {
		t.Fatalf("content-less legacy write to a missing target keeps the USE_CREATE_FILE redirect: %q", result)
	}

	if err := os.WriteFile(filepath.Join(root, "present.txt"), []byte("here"), 0o644); err != nil {
		t.Fatal(err)
	}
	result, err = InterceptLegacyWrite(root, "write", "present.txt", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(result, "FILE_EXISTS:") {
		t.Fatalf("content-less legacy write to an existing target keeps the FILE_EXISTS redirect: %q", result)
	}
}

func TestConfirmWriteExpiredCode(t *testing.T) {
	resetPendingWritesForTest()
	root := t.TempDir()

	entry, err := StashPendingWrite(root, "old.txt", []byte("stale"), false)
	if err != nil {
		t.Fatal(err)
	}
	pendingWrites.Lock()
	pendingWrites.byCode[entry.Code].CreatedAt = time.Now().Add(-pendingWriteTTL - time.Minute)
	pendingWrites.Unlock()

	out, err := ConfirmPendingWrite(context.Background(), root, entry.Code)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out, "CONFIRM_EXPIRED:") {
		t.Fatalf("expired code must be an explicit CONFIRM_EXPIRED: %q", out)
	}
	if _, err := os.Stat(filepath.Join(root, "old.txt")); !os.IsNotExist(err) {
		t.Fatalf("expired stash must never write: %v", err)
	}
}

func TestConfirmWriteToolRegisteredAndExecutes(t *testing.T) {
	resetPendingWritesForTest()
	if _, ok := Get("confirm_write"); !ok {
		t.Fatal("confirm_write must be a registered tool")
	}
	root := t.TempDir()
	env := Env{Root: root}

	result, err := InterceptLegacyWrite(root, "write", "via-tool.txt", []byte("through the registry"))
	if err != nil {
		t.Fatal(err)
	}
	code := extractConfirmCode(t, result)

	out, err := Execute(context.Background(), "confirm_write", map[string]any{"code": code}, env)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out, "CONFIRMED "+code) {
		t.Fatalf("registry execution must confirm the stash: %q", out)
	}
	data, err := os.ReadFile(filepath.Join(root, "via-tool.txt"))
	if err != nil || string(data) != "through the registry" {
		t.Fatalf("file written through the tool mismatch: %v %q", err, data)
	}

	// The bare suffix (without the confirm- prefix) is also accepted.
	result, err = InterceptLegacyWrite(root, "write", "suffix.txt", []byte("suffix only"))
	if err != nil {
		t.Fatal(err)
	}
	suffix := strings.TrimPrefix(extractConfirmCode(t, result), "confirm-")
	out, err = Execute(context.Background(), "confirm_write", map[string]any{"code": suffix}, env)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out, "CONFIRMED confirm-"+suffix) {
		t.Fatalf("bare suffix code must confirm too: %q", out)
	}
}
