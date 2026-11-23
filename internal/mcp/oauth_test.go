package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// fakeMCPServer es un servidor MCP Streamable HTTP mínimo que exige un
// Authorization exacto y responde initialize / tools/list.
func fakeMCPServer(t *testing.T, wantAuth string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != wantAuth {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		if len(req.ID) == 0 || string(req.ID) == "null" {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		result := map[string]any{}
		if req.Method == "tools/list" {
			result = map[string]any{"tools": []any{map[string]any{
				"name": "echo", "description": "eco", "inputSchema": map[string]any{"type": "object"},
			}}}
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":%s}`, req.ID, mustJSON(result))
	}))
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func TestParseLilithOAuthObject(t *testing.T) {
	t.Setenv("LILITH_TEST_MCP_SECRET", "s3cr3t")
	doc := []byte(`{"mcp": {"srv": {"type": "remote", "url": "https://example.com/mcp",
		"oauth": {"clientId": "cid", "clientSecret": "{env:LILITH_TEST_MCP_SECRET}", "scope": "mcp:tools"}}}}`)
	got := ParseLilithConfig(doc)
	cfg, ok := got["srv"]
	if !ok || !cfg.OAuth || cfg.OAuthCfg == nil {
		t.Fatalf("oauth no parseado: %+v", cfg)
	}
	if cfg.OAuthCfg.ClientID != "cid" || cfg.OAuthCfg.ClientSecret != "s3cr3t" || cfg.OAuthCfg.Scope != "mcp:tools" {
		t.Fatalf("OAuthCfg inesperado: %+v", cfg.OAuthCfg)
	}
}

func TestOAuthStaticAccessTokenConnects(t *testing.T) {
	srv := fakeMCPServer(t, "Bearer tok-123")
	defer srv.Close()
	rt := NewRuntime()
	errs := rt.Connect(context.Background(), map[string]ServerConfig{
		"s": {Name: "s", Type: "http", URL: srv.URL, OAuth: true, OAuthCfg: &OAuthConfig{AccessToken: "tok-123"}},
	})
	if len(errs) > 0 {
		t.Fatalf("Connect: %v", errs)
	}
	if tools := rt.Tools(); len(tools) != 1 || tools[0].Name != "echo" {
		t.Fatalf("tools=%+v", tools)
	}
}

func TestOAuthStaticHeaderWins(t *testing.T) {
	srv := fakeMCPServer(t, "Bearer header-tok")
	defer srv.Close()
	rt := NewRuntime()
	errs := rt.Connect(context.Background(), map[string]ServerConfig{
		"s": {Name: "s", Type: "http", URL: srv.URL, OAuth: true,
			Headers: map[string]string{"Authorization": "Bearer header-tok"}},
	})
	if len(errs) > 0 {
		t.Fatalf("Connect con header estático debe pasar: %v", errs)
	}
}

func TestOAuthAuthorizationCodeOnlyFailsExplicitly(t *testing.T) {
	rt := NewRuntime()
	errs := rt.Connect(context.Background(), map[string]ServerConfig{
		"s": {Name: "s", Type: "http", URL: "http://127.0.0.1:1/mcp", OAuth: true},
	})
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "authorization_code") {
		t.Fatalf("error explícito esperado, got %v", errs)
	}
}

// tokenEndpointServer monta el servidor de autorización (well-known +
// /token) y el MCP protegido en el mismo httptest.Server.
func tokenEndpointServer(t *testing.T, tokenHits *atomic.Int64) *httptest.Server {
	t.Helper()
	var srv *httptest.Server
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/oauth-authorization-server", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"token_endpoint": %q}`, srv.URL+"/token")
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		tokenHits.Add(1)
		user, pass, ok := r.BasicAuth()
		if !ok || user != "cid" || pass != "csecret" {
			http.Error(w, "bad client", http.StatusUnauthorized)
			return
		}
		if err := r.ParseForm(); err != nil || r.Form.Get("grant_type") != "client_credentials" {
			http.Error(w, "bad grant", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"access_token":"cc-token","expires_in":3600,"token_type":"Bearer"}`)
	})
	mux.Handle("/mcp", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer cc-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		if len(req.ID) == 0 || string(req.ID) == "null" {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		result := map[string]any{}
		if req.Method == "tools/list" {
			result = map[string]any{"tools": []any{map[string]any{
				"name": "echo", "description": "eco", "inputSchema": map[string]any{"type": "object"},
			}}}
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":%s}`, req.ID, mustJSON(result))
	}))
	srv = httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestOAuthClientCredentialsDiscoveryAndCache(t *testing.T) {
	var hits atomic.Int64
	srv := tokenEndpointServer(t, &hits)
	rt := NewRuntime()
	errs := rt.Connect(context.Background(), map[string]ServerConfig{
		"s": {Name: "s", Type: "http", URL: srv.URL + "/mcp", OAuth: true,
			OAuthCfg: &OAuthConfig{ClientID: "cid", ClientSecret: "csecret"}},
	})
	if len(errs) > 0 {
		t.Fatalf("Connect client_credentials: %v", errs)
	}
	if tools := rt.Tools(); len(tools) != 1 {
		t.Fatalf("tools=%+v", tools)
	}
	// El token se pide una vez y se cachea para initialize+notify+list.
	if got := hits.Load(); got != 1 {
		t.Fatalf("token endpoint golpeado %d veces, want 1", got)
	}
}

func TestOAuthClientCredentialsExplicitTokenURL(t *testing.T) {
	var hits atomic.Int64
	srv := tokenEndpointServer(t, &hits)
	rt := NewRuntime()
	errs := rt.Connect(context.Background(), map[string]ServerConfig{
		"s": {Name: "s", Type: "http", URL: srv.URL + "/mcp", OAuth: true,
			OAuthCfg: &OAuthConfig{ClientID: "cid", ClientSecret: "csecret", TokenURL: srv.URL + "/token"}},
	})
	if len(errs) > 0 {
		t.Fatalf("Connect con tokenUrl explícito: %v", errs)
	}
}

func TestOAuthClientCredentialsBadSecretFailsAtConnect(t *testing.T) {
	var hits atomic.Int64
	srv := tokenEndpointServer(t, &hits)
	rt := NewRuntime()
	errs := rt.Connect(context.Background(), map[string]ServerConfig{
		"s": {Name: "s", Type: "http", URL: srv.URL + "/mcp", OAuth: true,
			OAuthCfg: &OAuthConfig{ClientID: "cid", ClientSecret: "mal"}},
	})
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "client_credentials") {
		t.Fatalf("el error debe surgir al conectar: %v", errs)
	}
}
