package tools

import (
	"testing"

	"github.com/lilith/li/internal/websearch"
)

func TestWebsearchHiddenUntilValidatedProviderExists(t *testing.T) {
	dir := t.TempDir()
	env := Env{Root: dir, ConfigDir: dir}
	active := SelectAvailable("busca en la web la versión actual", env)
	if containsName(active, "websearch") {
		t.Fatalf("websearch leaked without configuration: %v", active)
	}

	if err := websearch.SaveAPIKey(dir, websearch.Tavily, "test-secret"); err != nil {
		t.Fatal(err)
	}
	if err := websearch.RecordTest(dir, websearch.Tavily, true, "ok"); err != nil {
		t.Fatal(err)
	}
	active = SelectAvailable("busca en la web la versión actual", env)
	if !containsName(active, "websearch") {
		t.Fatalf("validated provider should expose websearch: %v", active)
	}
}

func containsName(names []string, target string) bool {
	for _, name := range names {
		if name == target {
			return true
		}
	}
	return false
}
