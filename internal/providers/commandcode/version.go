package commandcode

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	VersionEnv       = "LILITH_COMMANDCODE_VERSION"
	DefaultVersion   = "1.4.4"
	versionMetadata  = "https://registry.npmjs.org/command-code/latest"
	versionCacheLife = 6 * time.Hour
)

var versionCache struct {
	sync.Mutex
	value string
	at    time.Time
}

// ResolveVersion returns a current Command Code CLI compatibility version.
// The native endpoint validates x-command-code-version, so Lilith refreshes it
// periodically instead of baking in the stale version from third-party
// adapters. Network failure is harmless: the last/default known version is
// used and the request can still report an upgrade_required response.
func ResolveVersion(ctx context.Context, client *http.Client, force bool) string {
	if override := strings.TrimSpace(os.Getenv(VersionEnv)); override != "" {
		return override
	}
	versionCache.Lock()
	if !force && versionCache.value != "" && time.Since(versionCache.at) < versionCacheLife {
		value := versionCache.value
		versionCache.Unlock()
		return value
	}
	fallback := versionCache.value
	versionCache.Unlock()
	if fallback == "" {
		fallback = DefaultVersion
	}

	cacheFallback := func() string {
		versionCache.Lock()
		versionCache.value = fallback
		versionCache.at = time.Now()
		versionCache.Unlock()
		return fallback
	}
	if client == nil {
		return cacheFallback()
	}
	requestCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(requestCtx, http.MethodGet, versionMetadata, nil)
	if err != nil {
		return cacheFallback()
	}
	resp, err := client.Do(req)
	if err != nil {
		return cacheFallback()
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return cacheFallback()
	}
	var payload struct {
		Version string `json:"version"`
	}
	if json.NewDecoder(resp.Body).Decode(&payload) != nil || strings.TrimSpace(payload.Version) == "" {
		return cacheFallback()
	}
	value := strings.TrimSpace(payload.Version)
	versionCache.Lock()
	versionCache.value = value
	versionCache.at = time.Now()
	versionCache.Unlock()
	return value
}
