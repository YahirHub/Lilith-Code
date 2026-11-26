package tools

// Acciones de bóveda web de la herramienta browser (módulo experimental
// webvault): vault_sites y vault_fill. Este archivo, las dos ramas del
// switch en browser.go y la redacción de salidas son todo el cableado del
// módulo en esta herramienta; el resto vive en internal/webvault.
//
// Garantía central: ningún valor de la bóveda (usuario o contraseña)
// aparece en argumentos, resultados o errores de estas acciones. El modelo
// pide un dominio; Lilith rellena el formulario dentro del proceso.

import (
	"context"
	"errors"
	"strings"

	libbrowser "github.com/lilith/li/internal/browser"
	"github.com/lilith/li/internal/config"
	"github.com/lilith/li/internal/sshremote"
	"github.com/lilith/li/internal/webvault"
)

// vaultModuleOn informa si el módulo experimental está encendido para
// este ConfigDir. Apagado, las acciones de bóveda se rechazan como no
// disponibles y las salidas del navegador no se tocan.
func vaultModuleOn(env Env) bool {
	if strings.TrimSpace(env.ConfigDir) == "" {
		return false
	}
	settings, _ := config.Load(env.ConfigDir)
	return webvault.Enabled(settings)
}

func webvaultService(env Env) *webvault.Service {
	manager := sshremote.GetManager(env.ConfigDir, env.RequestSecret, env.Confirm)
	return webvault.New(manager.Vault(), env.RequestSecret)
}

func errVaultModuleOff(action string) error {
	return errors.New("acción browser no disponible: " + action + " pertenece al módulo experimental de bóveda web, que está desactivado; el usuario puede activarlo en /config → Seguridad → Bóveda web")
}

func runBrowserVaultSites(ctx context.Context, env Env) (string, error) {
	sites, err := webvaultService(env).Sites(ctx)
	if err != nil {
		if errors.Is(err, webvault.ErrLocked) {
			return "", errors.New("bóveda bloqueada: el usuario debe desbloquearla antes de listar los sitios")
		}
		return "", err
	}
	return jsonOutput(map[string]any{"action": "vault_sites", "sites": sites, "count": len(sites)})
}

func runBrowserVaultFill(ctx context.Context, args map[string]any, env Env, manager *libbrowser.Manager) (string, error) {
	domain := sshremote.NormalizeWebDomain(str(args, "domain"))
	var session *libbrowser.Session
	if domain == "" {
		// Sin dominio explícito se usa el host de la pestaña activa.
		var err error
		session, err = manager.Session(str(args, "session_id"))
		if err != nil {
			return "", err
		}
		domain = browserActiveTabDomain(ctx, session)
		if domain == "" {
			return "", errors.New("vault_fill necesita domain (o una pestaña activa con URL)")
		}
	}
	// La credencial se resuelve (y se captura, si falta) con la bóveda
	// antes de rellenar: los errores de bóveda le llegan al modelo sin
	// ruido y la captura queda guardada aunque la sesión falle después.
	entry, err := webvaultService(env).EnsureEntry(ctx, domain)
	if err != nil {
		if errors.Is(err, webvault.ErrLocked) {
			return "", errors.New("bóveda bloqueada: el usuario debe desbloquearla (acción unlock_vault de ssh_remote) antes de rellenar un inicio de sesión")
		}
		return "", err
	}
	if session == nil {
		session, err = manager.Session(str(args, "session_id"))
		if err != nil {
			return "", err
		}
	}
	if err := webvault.FillLogin(ctx, session, entry); err != nil {
		return "", err
	}
	return jsonOutput(map[string]any{
		"ok": true, "action": "vault_fill", "domain": domain,
		"message": "credenciales aplicadas para " + domain,
	})
}

// browserActiveTabDomain deriva el dominio de la pestaña seleccionada;
// sólo se usa para el mensaje cuando el modelo no pasó domain (la entrada
// ya se resolvió por el domain pedido o, si vino vacío, por la captura).
func browserActiveTabDomain(ctx context.Context, session *libbrowser.Session) string {
	tabs, err := session.Tabs(ctx)
	if err != nil {
		return ""
	}
	for _, tab := range tabs {
		if tab.Selected {
			return sshremote.NormalizeWebDomain(tab.URL)
		}
	}
	return ""
}

// redactBrowserText tacha de una salida del navegador cualquier valor que
// la bóveda haya rellenado en este proceso (sólo con el módulo activo).
func redactBrowserText(env Env, s string) string {
	if s == "" || !vaultModuleOn(env) {
		return s
	}
	return webvault.RedactText(s)
}

// redactBrowserSnapshot aplica la misma redacción a los campos de texto
// de un snapshot. El script de snapshot ya nunca lee valores de campos;
// esto cubre el caso de que la propia página ecoe un valor rellenado.
func redactBrowserSnapshot(env Env, snap libbrowser.Snapshot) libbrowser.Snapshot {
	if !vaultModuleOn(env) {
		return snap
	}
	snap.Title = webvault.RedactText(snap.Title)
	snap.URL = webvault.RedactText(snap.URL)
	snap.Text = webvault.RedactText(snap.Text)
	redactElements := func(list []libbrowser.Element) {
		for i := range list {
			list[i].Name = webvault.RedactText(list[i].Name)
			list[i].Text = webvault.RedactText(list[i].Text)
			list[i].Placeholder = webvault.RedactText(list[i].Placeholder)
			list[i].Href = webvault.RedactText(list[i].Href)
		}
	}
	redactElements(snap.Elements)
	redactElements(snap.Added)
	redactElements(snap.Changed)
	return snap
}
