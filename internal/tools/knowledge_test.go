package tools

import (
	"context"
	"strings"
	"testing"

	"github.com/lilith/li/internal/knowledge"
)

func TestKnowledgeToolsAreAvailableAndBounded(t *testing.T) {
	env := Env{Knowledge: knowledge.NewBuiltin()}
	selected := SelectAvailable("¿Cómo encadeno comandos en PowerShell 5.1?", env)
	if !containsKnowledgeName(selected, "knowledge_search") || !containsKnowledgeName(selected, "knowledge_read") || !containsKnowledgeName(selected, "knowledge_topics") {
		t.Fatalf("knowledge tools should be part of the always-visible set: %v", selected)
	}
	out, err := Execute(context.Background(), "knowledge_search", map[string]any{"query": "PowerShell 5.1 &&", "limit": 2}, env)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "public/windows/powershell.md") {
		t.Fatalf("unexpected search: %s", out)
	}
}

func containsKnowledgeName(names []string, target string) bool {
	for _, name := range names {
		if name == target {
			return true
		}
	}
	return false
}
