package commandcode

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolveCredentialPriorityAndAuthShapes(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".commandcode"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".commandcode", "auth.json"), []byte(`{"commandcode":{"type":"oauth","access":"oauth-file"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := resolveFromHome(home); got != "oauth-file" {
		t.Fatalf("auth oauth = %q", got)
	}
	if err := os.WriteFile(filepath.Join(home, ".commandcode", "auth.json"), []byte(`{"commandcode":"direct-file"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := resolveFromHome(home); got != "direct-file" {
		t.Fatalf("auth string = %q", got)
	}
	if err := os.WriteFile(filepath.Join(home, ".commandcode", "auth.json"), []byte(`{"apiKey":"api-file"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := resolveFromHome(home); got != "api-file" {
		t.Fatalf("auth apiKey = %q", got)
	}

	t.Setenv(EnvKey, "from-env")
	if got := ResolveCredential("from-lilith"); got != "from-lilith" {
		t.Fatalf("credencial guardada no ganó prioridad: %q", got)
	}
	if got := ResolveCredential(""); got != "from-env" {
		t.Fatalf("env = %q", got)
	}
}
