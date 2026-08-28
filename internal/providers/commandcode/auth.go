package commandcode

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// ResolveCredential follows the same credential discovery used by the
// Command Code/OpenCode provider: an explicit Lilith credential wins, then
// COMMANDCODE_API_KEY, then Command Code/Pi auth files.
func ResolveCredential(stored string) string {
	if key := strings.TrimSpace(stored); key != "" {
		return key
	}
	if key := strings.TrimSpace(os.Getenv(EnvKey)); key != "" {
		return key
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return ""
	}
	return resolveFromHome(home)
}

func resolveFromHome(home string) string {
	paths := []string{
		filepath.Join(home, ".commandcode", "auth.json"),
		filepath.Join(home, ".pi", "agent", "auth.json"),
	}
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var raw struct {
			APIKey      string          `json:"apiKey"`
			CommandCode json.RawMessage `json:"commandcode"`
		}
		if json.Unmarshal(data, &raw) != nil {
			continue
		}
		if key := strings.TrimSpace(raw.APIKey); key != "" {
			return key
		}
		if len(raw.CommandCode) == 0 {
			continue
		}
		var direct string
		if json.Unmarshal(raw.CommandCode, &direct) == nil {
			if key := strings.TrimSpace(direct); key != "" {
				return key
			}
		}
		var oauth struct {
			Type   string `json:"type"`
			Access string `json:"access"`
		}
		if json.Unmarshal(raw.CommandCode, &oauth) == nil && strings.EqualFold(strings.TrimSpace(oauth.Type), "oauth") {
			if key := strings.TrimSpace(oauth.Access); key != "" {
				return key
			}
		}
	}
	return ""
}
