package skills

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// Limpieza de los shims heredados.
//
// Las primeras versiones del sistema de comandos de skill materializaban
// los comandos como archivos shim en <ConfigDir>/shims/ (con un manifiesto
// .lilith-shims.json) y los anteponían al PATH de las shelles nativas. Ese
// mecanismo se eliminó: ahora la herramienta shell resuelve el primer
// token ella misma y ejecuta el binario de la skill directamente, sin
// archivos generados ni PATH manipulado ("el cli debe gestionar las
// ejecuciones directas, así no dependemos de scripts de sistema").
//
// CleanupLegacyShims retira lo que aquella versión generó, guiándose por
// el manifiesto: borra cada archivo listado, el propio manifiesto y el
// directorio si queda vacío. Sin manifiesto no toca nada (el directorio
// podría ser del usuario). Es idempotente y best-effort: cualquier error
// se ignora porque la limpieza nunca debe romper una ejecución.
func CleanupLegacyShims(dir string) {
	if strings.TrimSpace(dir) == "" {
		return
	}
	manifestPath := filepath.Join(dir, shimManifestName)
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		return
	}
	var manifest shimManifest
	if json.Unmarshal(data, &manifest) == nil {
		for _, name := range manifest.Files {
			// El manifiesto original sólo guarda nombres planos; cualquier
			// otra cosa se ignora por paranoia (no seguir rutas ajenas).
			if name == "" || strings.ContainsAny(name, `/\`) {
				continue
			}
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
	_ = os.Remove(manifestPath)
	_ = os.Remove(dir) // sólo desaparece si quedó vacío
}

const shimManifestName = ".lilith-shims.json"

type shimManifest struct {
	Hash  string   `json:"hash"`
	Files []string `json:"files"`
}
