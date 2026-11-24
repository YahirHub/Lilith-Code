package mcp

import (
	"context"
	"testing"
)

type fakeClient struct {
	tool  string
	input map[string]any
}

func (f *fakeClient) Initialize(context.Context) error          { return nil }
func (f *fakeClient) ListTools(context.Context) ([]Tool, error) { return nil, nil }
func (f *fakeClient) Call(_ context.Context, tool string, input map[string]any) (string, error) {
	f.tool = tool
	f.input = input
	return "ok", nil
}
func (f *fakeClient) Close() error { return nil }

func TestCallServerToolResolvesPluginReference(t *testing.T) {
	client := &fakeClient{}
	r := NewRuntime()
	r.clients["plugin_quality-tools_db-main"] = client
	r.tools["mcp__plugin_quality-tools_db-main__record"] = Tool{
		Server: "plugin_quality-tools_db-main",
		Name:   "record",
	}
	got, err := r.CallServerTool(context.Background(), "plugin:quality-tools:db-main", "record", map[string]any{"path": "README.md"})
	if err != nil {
		t.Fatal(err)
	}
	if got != "ok" || client.tool != "record" || client.input["path"] != "README.md" {
		t.Fatalf("got=%q tool=%q input=%#v", got, client.tool, client.input)
	}
}

func TestSchemasForNamesOnlyActivated(t *testing.T) {
	r := NewRuntime()
	r.tools["mcp__srv__a"] = Tool{Server: "srv", Name: "a", FullName: "mcp__srv__a", Description: "A"}
	r.tools["mcp__srv__b"] = Tool{Server: "srv", Name: "b", FullName: "mcp__srv__b", Description: "B", ReadOnly: true}
	if got := r.SchemasForNames(nil, false); len(got) != 0 {
		t.Fatalf("sin activaciones debe ser vacio: %v", got)
	}
	got := r.SchemasForNames([]string{"mcp__srv__a"}, false)
	if len(got) != 1 {
		t.Fatalf("una activada: %v", got)
	}
	fn, _ := got[0].(map[string]any)["function"].(map[string]any)
	if fn["name"] != "mcp__srv__a" {
		t.Fatalf("esquema equivocado: %v", got[0])
	}
	got = r.SchemasForNames([]string{"mcp__srv__a", "mcp__srv__b"}, true)
	if len(got) != 1 {
		t.Fatalf("readOnlyOnly debe dejar solo b: %v", got)
	}
	fn, _ = got[0].(map[string]any)["function"].(map[string]any)
	if fn["name"] != "mcp__srv__b" {
		t.Fatalf("readOnlyOnly esquema equivocado: %v", got[0])
	}
}
