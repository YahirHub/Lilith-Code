package models

import (
	"bytes"
	"compress/gzip"
	"context"
	_ "embed"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"time"
)

// Catálogo models.dev (https://models.dev/api.json): la misma fuente que
// usa OpenCode. Aporta límites de contexto/salida y la capacidad de visión
// de miles de modelos que la tabla estática de catalog.go no cubre.
//
// Orden de resolución de Lookup con el overlay activo:
//
//	1. models.dev exacto  2. tabla estática exacta
//	3. models.dev por contención  4. tabla estática por contención
//
// La política de patch NO sale de models.dev: su esquema no la codifica
// (no hay campo de herramientas por modelo), así que SupportsPatchTool
// sigue siendo por nombre/familia como hasta ahora.
//
// Fuentes del overlay, de más fresca a menos: la caché local
// (<dir>/models-dev-cache.json, TTL 24 h, refrescada en segundo plano),
// el snapshot embebido en el binario (generado desde api.json al compilar
// esta versión) y, si nada de eso cargó, solo la tabla estática. Sin red
// o sin coincidencia el comportamiento es exactamente el anterior.

//go:embed modelsdev_snapshot.json.gz
var modelsDevSnapshotGZ []byte

const modelsDevURL = "https://models.dev/api.json"
const modelsDevCacheTTL = 24 * time.Hour
const modelsDevCacheName = "models-dev-cache.json"

type modelsDevState struct {
	specs map[string]Spec
	keys  []string // ordenadas; la contención elige la clave más larga
}

var modelsDevOverlay atomic.Pointer[modelsDevState]

// Estructuras del api.json de models.dev (solo los campos que Lilith usa).
type mdProvider struct {
	Models map[string]mdModel `json:"models"`
}

type mdModel struct {
	Name  string `json:"name"`
	Limit struct {
		Context int `json:"context"`
		Output  int `json:"output"`
	} `json:"limit"`
	Modalities struct {
		Input []string `json:"input"`
	} `json:"modalities"`
}

// ParseModelsDev convierte el api.json de models.dev en especificaciones
// indexadas por la misma clave normalizada del catálogo estático. El
// mismo modelo aparece bajo varios proveedores con límites distintos
// (cada gateway impone los suyos): la colisión se resuelve de forma
// determinista — gana el MaxContext mayor y, a igualdad, el primero en
// orden alfabético de proveedor/modelo.
func ParseModelsDev(data []byte) (map[string]Spec, error) {
	var providers map[string]mdProvider
	if err := json.Unmarshal(data, &providers); err != nil {
		return nil, err
	}
	providerIDs := make([]string, 0, len(providers))
	for id := range providers {
		providerIDs = append(providerIDs, id)
	}
	sort.Strings(providerIDs)
	out := make(map[string]Spec, 4096)
	for _, pid := range providerIDs {
		modelIDs := make([]string, 0, len(providers[pid].Models))
		for mid := range providers[pid].Models {
			modelIDs = append(modelIDs, mid)
		}
		sort.Strings(modelIDs)
		for _, mid := range modelIDs {
			m := providers[pid].Models[mid]
			key := Normalize(mid)
			if key == "" {
				continue
			}
			vision := false
			for _, in := range m.Modalities.Input {
				if in == "image" {
					vision = true
					break
				}
			}
			name := strings.TrimSpace(m.Name)
			if name == "" {
				name = mid
			}
			spec := Spec{Key: key, Name: name, MaxContext: m.Limit.Context, MaxOutput: m.Limit.Output, Vision: vision}
			if prev, exists := out[key]; exists && spec.MaxContext <= prev.MaxContext {
				continue
			}
			out[key] = spec
		}
	}
	return out, nil
}

func setModelsDevOverlay(specs map[string]Spec) {
	keys := make([]string, 0, len(specs))
	for k := range specs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	modelsDevOverlay.Store(&modelsDevState{specs: specs, keys: keys})
}

func overlayExact(n string) (Spec, bool) {
	st := modelsDevOverlay.Load()
	if st == nil {
		return Spec{}, false
	}
	spec, ok := st.specs[n]
	return spec, ok
}

func overlayContains(n string) (Spec, bool) {
	st := modelsDevOverlay.Load()
	if st == nil {
		return Spec{}, false
	}
	best := Spec{}
	found := false
	for _, k := range st.keys {
		if !strings.Contains(n, k) {
			continue
		}
		if !found || len(k) > len(best.Key) {
			best, found = st.specs[k], true
		}
	}
	return best, found
}

// parseModelsDevSnapshot descomprime el snapshot embebido (el mapa ya
// parseado por ParseModelsDev, en JSON comprimido con gzip).
func parseModelsDevSnapshot() (map[string]Spec, error) {
	r, err := gzip.NewReader(bytes.NewReader(modelsDevSnapshotGZ))
	if err != nil {
		return nil, err
	}
	defer r.Close()
	raw, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	var specs map[string]Spec
	if err := json.Unmarshal(raw, &specs); err != nil {
		return nil, err
	}
	return specs, nil
}

// InitModelsDev activa el overlay de models.dev: carga el snapshot
// embebido, lo sustituye por la caché local si existe y es válida, y
// refresca en segundo plano cuando la caché falta o supera el TTL. Es
// seguro llamarla una vez al arrancar; los fallos se ignoran porque cada
// nivel degrada al siguiente (caché → snapshot → tabla estática).
func InitModelsDev(dir string) {
	if specs, err := parseModelsDevSnapshot(); err == nil && len(specs) > 0 {
		setModelsDevOverlay(specs)
	}
	if dir == "" {
		go refreshModelsDev("")
		return
	}
	cachePath := filepath.Join(dir, modelsDevCacheName)
	stale := true
	if info, err := os.Stat(cachePath); err == nil {
		if data, err := os.ReadFile(cachePath); err == nil {
			if specs, err := ParseModelsDev(data); err == nil && len(specs) > 0 {
				setModelsDevOverlay(specs)
				stale = time.Since(info.ModTime()) > modelsDevCacheTTL
			}
		}
	}
	if stale {
		go refreshModelsDev(cachePath)
	}
}

// refreshModelsDev descarga el api.json vigente y, si parsea, sustituye
// el overlay y actualiza la caché. Cualquier error deja el estado como
// estaba: la siguiente sesión lo reintenta.
func refreshModelsDev(cachePath string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, modelsDevURL, nil)
	if err != nil {
		return
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return
	}
	specs, err := ParseModelsDev(data)
	if err != nil || len(specs) == 0 {
		return
	}
	setModelsDevOverlay(specs)
	if cachePath != "" {
		_ = os.WriteFile(cachePath, data, 0o600)
	}
}
