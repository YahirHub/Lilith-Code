package mcp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Este archivo implementa la configuración MCP propia de Lilith: la
// sección `mcp` de lilith.json / lilith.jsonc, guardada en la carpeta de
// configuración de Lilith (la misma de providers.json) y en el .li/ del
// proyecto. El ESQUEMA es similar al de OpenCode — mismas formas v1 y
// v2, mismos campos — pero el archivo es de Lilith: no se lee nada de
// las carpetas de OpenCode.
//
// Se aceptan las dos formas publicadas del esquema:
//   - v1: "mcp": { "<name>": { ...server... } }, con "enabled": false
//     para desactivar y "timeout" numérico en milisegundos.
//   - v2: "mcp": { "servers": { "<name>": {...} } }, con "disabled": true
//     y "timeout" como {startup, catalog, execution}.
//
// Servidores:
//   - local:  {type:"local", command:["npx","-y","..."], cwd, environment,
//     enabled/disabled, timeout}
//   - remote: {type:"remote", url, headers, oauth, enabled/disabled, timeout}
//
// Los valores pueden referenciar variables de entorno con la sintaxis
// {env:VAR} (también ${VAR}); ambas se expanden al cargar.

type lilithServer struct {
	Type        string            `json:"type"`
	Command     json.RawMessage   `json:"command"`
	Cwd         string            `json:"cwd"`
	Environment map[string]string `json:"environment"`
	Env         map[string]string `json:"env"`
	URL         string            `json:"url"`
	Headers     map[string]string `json:"headers"`
	Enabled     *bool             `json:"enabled"`
	Disabled    bool              `json:"disabled"`
	Timeout     json.RawMessage   `json:"timeout"`
	OAuth       json.RawMessage   `json:"oauth"`
}

// ParseLilithConfig extracts the `mcp` section of a lilith.json
// document and converts it to Lilith ServerConfigs. Documents without an
// `mcp` section yield an empty map (not an error), so the loader can
// probe files that only configure other Lilith options.
func ParseLilithConfig(data []byte) map[string]ServerConfig {
	out := map[string]ServerConfig{}
	var doc struct {
		MCP json.RawMessage `json:"mcp"`
	}
	if json.Unmarshal(StripJSONC(data), &doc) != nil || len(doc.MCP) == 0 {
		return out
	}
	servers := map[string]lilithServer{}
	var nested struct {
		Servers map[string]lilithServer `json:"servers"`
	}
	if json.Unmarshal(doc.MCP, &nested) == nil && nested.Servers != nil {
		servers = nested.Servers
	} else if json.Unmarshal(doc.MCP, &servers) != nil {
		return out
	}
	for name, srv := range servers {
		if cfg, ok := convertLilithServer(srv); ok {
			cfg.Name = name
			out[name] = cfg
		}
	}
	normalizeConfigs(out)
	return out
}

func convertLilithServer(srv lilithServer) (ServerConfig, bool) {
	cfg := ServerConfig{
		Headers: cloneStrings(srv.Headers),
	}
	env := srv.Environment
	if env == nil {
		env = srv.Env
	}
	cfg.Env = cloneStrings(env)
	for k, v := range cfg.Env {
		cfg.Env[k] = ExpandEnvRef(v)
	}
	for k, v := range cfg.Headers {
		cfg.Headers[k] = ExpandEnvRef(v)
	}
	switch strings.ToLower(strings.TrimSpace(srv.Type)) {
	case "local":
		var parts []string
		if len(srv.Command) > 0 {
			if json.Unmarshal(srv.Command, &parts) != nil {
				var single string
				if json.Unmarshal(srv.Command, &single) == nil && single != "" {
					parts = []string{single}
				}
			}
		}
		if len(parts) == 0 {
			return ServerConfig{}, false
		}
		cfg.Type = "stdio"
		cfg.Command = ExpandEnvRef(parts[0])
		for _, arg := range parts[1:] {
			cfg.Args = append(cfg.Args, ExpandEnvRef(arg))
		}
		cfg.Cwd = srv.Cwd
	case "remote":
		if strings.TrimSpace(srv.URL) == "" {
			return ServerConfig{}, false
		}
		cfg.Type = "http"
		cfg.URL = ExpandEnvRef(srv.URL)
	default:
		return ServerConfig{}, false
	}
	if srv.Disabled || (srv.Enabled != nil && !*srv.Enabled) {
		cfg.Disabled = true
	}
	cfg.TimeoutMs = lilithTimeoutMs(srv.Timeout)
	if len(srv.OAuth) > 0 && string(srv.OAuth) != "false" && string(srv.OAuth) != "null" {
		cfg.OAuth = true
		cfg.OAuthCfg = parseOAuthObject(srv.OAuth)
	}
	return cfg, true
}

func lilithTimeoutMs(raw json.RawMessage) int {
	if len(raw) == 0 {
		return 0
	}
	var number int
	if json.Unmarshal(raw, &number) == nil {
		return number
	}
	var object struct {
		Startup   int `json:"startup"`
		Catalog   int `json:"catalog"`
		Execution int `json:"execution"`
	}
	if json.Unmarshal(raw, &object) == nil {
		if object.Startup > 0 {
			return object.Startup
		}
		if object.Catalog > 0 {
			return object.Catalog
		}
		return object.Execution
	}
	return 0
}

var envRefPattern = regexp.MustCompile(`\{env:([A-Za-z_][A-Za-z0-9_]*)\}`)

// ExpandEnvRef expands {env:VAR} references (and shell style ${VAR})
// from the process environment. Unknown variables expand to the empty
// string.
func ExpandEnvRef(value string) string {
	value = envRefPattern.ReplaceAllStringFunc(value, func(match string) string {
		name := envRefPattern.FindStringSubmatch(match)[1]
		return os.Getenv(name)
	})
	return os.ExpandEnv(value)
}

// LoadLilithConfig carga la configuración MCP propia de Lilith: el
// lilith.json / lilith.jsonc de su carpeta de configuración (configDir,
// la misma donde vive providers.json) y, cuando el proyecto es de
// confianza, el .li/lilith.json / .li/lilith.jsonc del proyecto. Las
// definiciones del proyecto reemplazan a las globales con el mismo
// nombre.
func LoadLilithConfig(configDir, projectRoot string, includeProject bool) map[string]ServerConfig {
	out := map[string]ServerConfig{}
	if strings.TrimSpace(configDir) != "" {
		mergeConfigs(out, LoadLilithConfigFile(filepath.Join(configDir, "lilith.json")))
		mergeConfigs(out, LoadLilithConfigFile(filepath.Join(configDir, "lilith.jsonc")))
	}
	if includeProject && strings.TrimSpace(projectRoot) != "" {
		mergeConfigs(out, LoadLilithConfigFile(filepath.Join(projectRoot, ".li", "lilith.json")))
		mergeConfigs(out, LoadLilithConfigFile(filepath.Join(projectRoot, ".li", "lilith.jsonc")))
	}
	normalizeConfigs(out)
	return out
}

// LoadLilithConfigFile lee un lilith.json[.c]. Si el archivo falta o no
// tiene sección `mcp`, devuelve un mapa vacío.
func LoadLilithConfigFile(path string) map[string]ServerConfig {
	data, err := os.ReadFile(path)
	if err != nil {
		return map[string]ServerConfig{}
	}
	return ParseLilithConfig(data)
}

// StripJSONC removes // and /* */ comments and trailing commas so .jsonc
// files parse with the standard JSON decoder.
// String literals are preserved verbatim.
func StripJSONC(data []byte) []byte {
	var b strings.Builder
	b.Grow(len(data))
	inString := false
	escaped := false
	for i := 0; i < len(data); i++ {
		c := data[i]
		if inString {
			b.WriteByte(c)
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inString = false
			}
			continue
		}
		switch {
		case c == '"':
			inString = true
			b.WriteByte(c)
		case c == '/' && i+1 < len(data) && data[i+1] == '/':
			for i < len(data) && data[i] != '\n' {
				i++
			}
			if i < len(data) {
				b.WriteByte('\n')
			}
		case c == '/' && i+1 < len(data) && data[i+1] == '*':
			i += 2
			for i+1 < len(data) && !(data[i] == '*' && data[i+1] == '/') {
				i++
			}
			i++
		default:
			b.WriteByte(c)
		}
	}
	// Remove trailing commas before } or ].
	text := b.String()
	var out strings.Builder
	out.Grow(len(text))
	for i := 0; i < len(text); i++ {
		if text[i] == ',' {
			j := i + 1
			for j < len(text) && (text[j] == ' ' || text[j] == '\t' || text[j] == '\n' || text[j] == '\r') {
				j++
			}
			if j < len(text) && (text[j] == '}' || text[j] == ']') {
				continue
			}
		}
		out.WriteByte(text[i])
	}
	return []byte(out.String())
}

// parseOAuthObject extrae el objeto `oauth` de un servidor remoto.
// Acepta las claves camelCase del esquema (clientId, clientSecret,
// tokenUrl, accessToken) y las snake_case equivalentes; `oauth: true`
// no es un objeto y devuelve nil (solo marca el requisito).
func parseOAuthObject(raw json.RawMessage) *OAuthConfig {
	var obj map[string]any
	if json.Unmarshal(raw, &obj) != nil {
		return nil
	}
	get := func(keys ...string) string {
		for _, k := range keys {
			if v, ok := obj[k].(string); ok && strings.TrimSpace(v) != "" {
				return ExpandEnvRef(v)
			}
		}
		return ""
	}
	cfg := &OAuthConfig{
		ClientID:     get("clientId", "client_id"),
		ClientSecret: get("clientSecret", "client_secret"),
		Scope:        get("scope"),
		TokenURL:     get("tokenUrl", "token_url"),
		AccessToken:  get("accessToken", "access_token"),
	}
	if cfg.ClientID == "" && cfg.ClientSecret == "" && cfg.AccessToken == "" && cfg.TokenURL == "" && cfg.Scope == "" {
		return nil
	}
	return cfg
}
