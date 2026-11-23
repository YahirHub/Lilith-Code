package mcp

import (
	"os"
	"path/filepath"
	"testing"
)

const lilithDocExample = `{
  "$schema": "https://opencode.ai/config.json",
  "mcp": {
    "everything": {
      "type": "local",
      "command": ["npx", "-y", "@modelcontextprotocol/server-everything"],
      "cwd": ".",
      "environment": { "LOG_LEVEL": "info", "MCP_API_KEY": "{env:MCP_API_KEY}" },
      "enabled": true
    },
    "remote-docs": {
      "type": "remote",
      "url": "https://mcp.example.com/mcp",
      "headers": { "Authorization": "Bearer {env:DOCS_TOKEN}" },
      "timeout": 15000
    },
    "off": { "type": "local", "command": ["true"], "enabled": false }
  }
}`

func TestParseLilithConfigV1(t *testing.T) {
	t.Setenv("MCP_API_KEY", "secret-key")
	t.Setenv("DOCS_TOKEN", "tok")
	got := ParseLilithConfig([]byte(lilithDocExample))
	ev, ok := got["everything"]
	if !ok {
		t.Fatalf("missing everything server: %v", got)
	}
	if ev.Type != "stdio" || ev.Command != "npx" || len(ev.Args) != 2 || ev.Args[1] != "@modelcontextprotocol/server-everything" {
		t.Fatalf("bad local conversion: %+v", ev)
	}
	if ev.Env["MCP_API_KEY"] != "secret-key" || ev.Cwd != "." || ev.Disabled {
		t.Fatalf("bad env/cwd/disabled: %+v", ev)
	}
	rd := got["remote-docs"]
	if rd.Type != "http" || rd.URL != "https://mcp.example.com/mcp" || rd.TimeoutMs != 15000 {
		t.Fatalf("bad remote conversion: %+v", rd)
	}
	if rd.Headers["Authorization"] != "Bearer tok" {
		t.Fatalf("header env not expanded: %+v", rd.Headers)
	}
	if !got["off"].Disabled {
		t.Fatal("enabled:false must map to Disabled")
	}
}

func TestParseLilithConfigV2Servers(t *testing.T) {
	doc := `{
	  "$schema": "https://opencode.ai/config.json",
	  "mcp": { "servers": {
	    "my-server": { "type": "local", "command": ["npx", "-y", "example-mcp-server"], "disabled": true },
	    "timed": { "type": "remote", "url": "https://mcp.example.com/mcp", "timeout": {"startup": 5000, "execution": 60000}, "oauth": {"client_id": "x"} }
	  } }
	}`
	got := ParseLilithConfig([]byte(doc))
	if !got["my-server"].Disabled {
		t.Fatal("v2 disabled:true must map to Disabled")
	}
	if got["timed"].TimeoutMs != 5000 {
		t.Fatalf("v2 timeout object: got %d", got["timed"].TimeoutMs)
	}
	if !got["timed"].OAuth {
		t.Fatal("oauth object must map to OAuth=true")
	}
}

func TestParseLilithConfigJSONC(t *testing.T) {
	doc := "{\n  // comentario\n  \"mcp\": {\n    \"a\": { \"type\": \"remote\", \"url\": \"https://mcp.example.com/mcp\", },\n  },\n}"
	got := ParseLilithConfig([]byte(doc))
	if got["a"].URL != "https://mcp.example.com/mcp" {
		t.Fatalf("jsonc parse failed: %v", got)
	}
}

func TestLoadLilithConfigPaths(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, ".li")
	project := filepath.Join(root, "proj")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(project, ".li"), 0o755); err != nil {
		t.Fatal(err)
	}
	global := `{"mcp": {"s": {"type": "remote", "url": "https://global.example.com/mcp"}, "g": {"type": "remote", "url": "https://g.example.com/mcp"}}}`
	proj := `{"mcp": {"s": {"type": "remote", "url": "https://mcp.example.com/mcp"}}}`
	if err := os.WriteFile(filepath.Join(configDir, "lilith.json"), []byte(global), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, ".li", "lilith.json"), []byte(proj), 0o644); err != nil {
		t.Fatal(err)
	}
	// Un opencode.json en el proyecto NO se lee: la config es de Lilith.
	oc := `{"mcp": {"oc": {"type": "remote", "url": "https://oc.example.com/mcp"}}}`
	if err := os.WriteFile(filepath.Join(project, "opencode.json"), []byte(oc), 0o644); err != nil {
		t.Fatal(err)
	}
	got := LoadLilithConfig(configDir, project, false)
	if got["s"].URL != "https://global.example.com/mcp" {
		t.Fatalf("untrusted project config must be ignored, got %v", got)
	}
	if _, ok := got["oc"]; ok {
		t.Fatal("opencode.json must not be loaded")
	}
	got = LoadLilithConfig(configDir, project, true)
	if got["s"].URL != "https://mcp.example.com/mcp" {
		t.Fatalf("trusted project config not loaded or precedence wrong: %v", got)
	}
	if got["g"].URL != "https://g.example.com/mcp" {
		t.Fatalf("global-only server missing: %v", got)
	}
	if _, ok := got["oc"]; ok {
		t.Fatal("opencode.json must not be loaded")
	}
}
