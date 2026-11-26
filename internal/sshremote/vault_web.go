package sshremote

import (
	"errors"
	"sort"
	"strings"
)

// Sección web de la bóveda (módulo experimental webvault): las credenciales
// de sitios web viven en el MISMO payload cifrado que las credenciales SSH,
// bajo la misma contraseña maestra y el mismo desbloqueo. Esta capa es
// deliberadamente tonta: opera sólo sobre el payload ya desbloqueado en
// memoria y NUNCA pide la contraseña maestra por su cuenta. La política de
// cuándo desbloquear, cuándo capturar y qué puede ver el modelo vive en
// internal/webvault; aquí sólo hay almacenamiento y coincidencia por dominio.

var ErrVaultLocked = errors.New("bóveda bloqueada")

// WebEntry es una credencial web guardada: los dominios a los que aplica,
// el usuario/correo y la contraseña. UserSelector/PassSelector son
// selectores CSS opcionales para sitios donde la heurística de formulario
// no basta; Note es una nota del usuario (nunca se devuelve al modelo).
type WebEntry struct {
	Domains      []string `json:"domains"`
	Username     string   `json:"username"`
	Password     string   `json:"password"`
	UserSelector string   `json:"user_selector,omitempty"`
	PassSelector string   `json:"pass_selector,omitempty"`
	Note         string   `json:"note,omitempty"`
	UpdatedAt    string   `json:"updated_at"`
}

// NormalizeWebDomain reduce una URL o un host a su forma canónica de
// coincidencia: minúsculas, sin esquema, sin puerto, sin ruta y sin punto
// final. No recorta subdominios: la regla de sufijo de FindWebEntry es la
// que permite que una entrada de example.com aplique en accounts.example.com.
func NormalizeWebDomain(raw string) string {
	d := strings.ToLower(strings.TrimSpace(raw))
	if i := strings.Index(d, "://"); i >= 0 {
		d = d[i+3:]
	}
	if i := strings.IndexAny(d, "/?#"); i >= 0 {
		d = d[:i]
	}
	if i := strings.LastIndex(d, ":"); i >= 0 && !strings.Contains(d[i:], "]") {
		d = d[:i]
	}
	return strings.TrimSuffix(d, ".")
}

// webDomainMatches informa si una entrada para `entryDomain` aplica a
// `host`: coincidencia exacta o subdominio del dominio guardado.
func webDomainMatches(entryDomain, host string) bool {
	return host == entryDomain || strings.HasSuffix(host, "."+entryDomain)
}

// ListWebDomains devuelve los dominios principales (la clave normalizada de
// cada entrada) ordenados. unlocked=false si la bóveda no está desbloqueada
// en memoria: listar también es leer el payload cifrado.
func (v *CredentialVault) ListWebDomains() (domains []string, unlocked bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.payload == nil || len(v.key) != keyLength {
		return nil, false
	}
	domains = make([]string, 0, len(v.payload.Web))
	for key := range v.payload.Web {
		domains = append(domains, key)
	}
	sort.Strings(domains)
	return domains, true
}

// FindWebEntry busca la credencial que aplica a un dominio o URL. Devuelve
// (entrada, encontrada, desbloqueada). La búsqueda es determinista: se
// recorren las claves ordenadas y gana la primera coincidencia (exacta o
// por subdominio contra cualquiera de los dominios declarados).
func (v *CredentialVault) FindWebEntry(rawDomain string) (WebEntry, bool, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.payload == nil || len(v.key) != keyLength {
		return WebEntry{}, false, false
	}
	host := NormalizeWebDomain(rawDomain)
	if host == "" {
		return WebEntry{}, false, true
	}
	keys := make([]string, 0, len(v.payload.Web))
	for key := range v.payload.Web {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		entry := v.payload.Web[key]
		for _, d := range entry.Domains {
			if webDomainMatches(NormalizeWebDomain(d), host) {
				return entry, true, true
			}
		}
	}
	return WebEntry{}, false, true
}

// SetWebEntry guarda (crea o reemplaza) una credencial web. La clave es el
// primer dominio normalizado. Exige la bóveda desbloqueada en memoria y NO
// dispara ningún prompt: desbloquear es responsabilidad del llamador. La
// única vía de captura es el prompt seguro al usuario (ver webvault).
func (v *CredentialVault) SetWebEntry(entry WebEntry) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.payload == nil || len(v.key) != keyLength {
		return ErrVaultLocked
	}
	if len(entry.Domains) == 0 {
		return errors.New("la credencial web no declara dominios")
	}
	key := NormalizeWebDomain(entry.Domains[0])
	if key == "" {
		return errors.New("dominio web inválido")
	}
	domains := make([]string, 0, len(entry.Domains))
	for _, d := range entry.Domains {
		if nd := NormalizeWebDomain(d); nd != "" {
			domains = append(domains, nd)
		}
	}
	entry.Domains = domains
	entry.UpdatedAt = nowISO()
	if v.payload.Web == nil {
		v.payload.Web = map[string]WebEntry{}
	}
	v.payload.Web[key] = entry
	v.payload.UpdatedAt = nowISO()
	return v.writeUnlocked()
}
