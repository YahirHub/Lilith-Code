// Package webvault es el módulo experimental de bóveda web de Lilith:
// credenciales de sitios web guardadas en la MISMA bóveda cifrada que las
// credenciales SSH (internal/sshremote, AES-256-GCM + scrypt, una sola
// contraseña maestra), con relleno de logins en el navegador integrado y
// consumo desde skills, de forma que el modelo NUNCA ve el usuario ni la
// contraseña: no aparecen en argumentos de herramientas, resultados,
// snapshots ni logs.
//
// Reglas del módulo:
//   - La captura es bajo demanda y sólo ante el usuario: cuando una
//     operación necesita una credencial que no existe, el servicio pide los
//     datos con el prompt seguro local (el mismo puente que usa la
//     contraseña de un host SSH) y el dato entra directo a la bóveda. El
//     modelo sólo se entera de "guardado" o "cancelado".
//   - No existe ninguna vía para que el modelo cree, lea o modifique
//     credenciales pasando valores.
//   - El módulo se apaga con webVaultEnabled en settings.json (/config →
//     Seguridad). Apagado, los consumidores se comportan como si las
//     acciones de bóveda no existieran.
//
// Eliminar el módulo: revertir los commits de la serie webvault (bóveda
// web en sshremote, este paquete, acciones del navegador y consumo desde
// skills). Ningún otro paquete depende de éste salvo ese cableado.
package webvault

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/lilith/li/internal/config"
	"github.com/lilith/li/internal/interaction"
	"github.com/lilith/li/internal/sshremote"
)

// Entry es una credencial web de la bóveda (alias del tipo almacenado).
type Entry = sshremote.WebEntry

// SecretPrompt es la firma del prompt seguro local (puente de interacción).
type SecretPrompt = sshremote.SecretPrompt

var (
	// ErrLocked: la bóveda existe pero no está desbloqueada en memoria.
	ErrLocked = sshremote.ErrVaultLocked
	// ErrNotFound: no hay credencial guardada para el dominio.
	ErrNotFound = errors.New("sin credencial guardada para ese dominio")
)

// Enabled informa si el módulo está encendido en los settings.
func Enabled(s config.Settings) bool { return s.WebVaultEnabled }

// Service concentra la política de la bóveda web sobre el almacén cifrado
// compartido con SSH. Es barato de construir por llamada: el estado vive en
// la bóveda (singleton por ConfigDir vía sshremote.GetManager).
type Service struct {
	vault  *sshremote.CredentialVault
	prompt SecretPrompt
}

func New(vault *sshremote.CredentialVault, prompt SecretPrompt) *Service {
	return &Service{vault: vault, prompt: prompt}
}

// Sites devuelve SOLO los dominios con credencial guardada: ni el usuario
// ni la contraseña salen de la bóveda por esta vía. Si la bóveda aún no
// existe, la lista es vacía; si existe y está bloqueada, ErrLocked.
func (s *Service) Sites(ctx context.Context) ([]string, error) {
	if s == nil || s.vault == nil {
		return nil, errors.New("bóveda no disponible")
	}
	status, err := s.vault.Status()
	if err != nil {
		return nil, err
	}
	if !status.Exists {
		return []string{}, nil
	}
	if !status.Unlocked {
		return nil, ErrLocked
	}
	domains, _ := s.vault.ListWebDomains()
	if domains == nil {
		domains = []string{}
	}
	return domains, nil
}

// Lookup devuelve la credencial de un dominio SIN capturar: ErrLocked si la
// bóveda está bloqueada y ErrNotFound si no hay entrada. Es la única lectura
// y sólo la consumen el relleno y el payload de skills, dentro del proceso.
func (s *Service) Lookup(domain string) (Entry, error) {
	if s == nil || s.vault == nil {
		return Entry{}, errors.New("bóveda no disponible")
	}
	status, err := s.vault.Status()
	if err != nil {
		return Entry{}, err
	}
	if !status.Exists {
		return Entry{}, ErrNotFound
	}
	if !status.Unlocked {
		return Entry{}, ErrLocked
	}
	entry, found, _ := s.vault.FindWebEntry(domain)
	if !found {
		return Entry{}, ErrNotFound
	}
	return entry, nil
}

// EnsureEntry devuelve la credencial de un dominio y, si no existe, la
// captura en el momento con el prompt seguro al usuario (flujo espejo del
// SSH: el modelo pide, el usuario teclea, el modelo no ve nada). Si la
// bóveda aún no existe, primero se crea con el flujo estándar de
// contraseña maestra de la propia bóveda. Si existe pero está bloqueada,
// ErrLocked: desbloquear es un acto explícito del usuario.
func (s *Service) EnsureEntry(ctx context.Context, domain string) (Entry, error) {
	domain = sshremote.NormalizeWebDomain(domain)
	if domain == "" {
		return Entry{}, errors.New("dominio vacío")
	}
	if s == nil || s.vault == nil {
		return Entry{}, errors.New("bóveda no disponible")
	}
	status, err := s.vault.Status()
	if err != nil {
		return Entry{}, err
	}
	if !status.Exists {
		if err := s.vault.EnsureWritable(ctx); err != nil {
			return Entry{}, err
		}
	} else if !status.Unlocked {
		return Entry{}, ErrLocked
	}
	if entry, found, _ := s.vault.FindWebEntry(domain); found {
		return entry, nil
	}
	return s.Capture(ctx, domain)
}

// Capture pide usuario y contraseña AL USUARIO con el prompt seguro local
// y los guarda en la bóveda. Nunca acepta valores de un llamador que no sea
// ese prompt: es la única vía de escritura del módulo.
func (s *Service) Capture(ctx context.Context, domain string) (Entry, error) {
	domain = sshremote.NormalizeWebDomain(domain)
	if domain == "" {
		return Entry{}, errors.New("dominio vacío")
	}
	if s == nil || s.prompt == nil {
		return Entry{}, errors.New("entrada secreta local no disponible")
	}
	username, err := s.prompt(ctx, interaction.SecretGeneric,
		"Usuario para "+domain,
		"Escribe el usuario o correo con el que inicias sesión en "+domain+". Se guardará cifrado en la bóveda local de Lilith (la misma que la de SSH) y no se enviará al modelo ni quedará en el historial.",
		false, 1)
	if err != nil {
		return Entry{}, err
	}
	password, err := s.prompt(ctx, interaction.SecretBrowserPassword,
		"Contraseña para "+domain,
		"Escribe la contraseña de "+domain+". Se guardará cifrada en la bóveda local y se usará sólo para rellenar el formulario de inicio de sesión; el modelo nunca la verá.",
		false, 1)
	if err != nil {
		return Entry{}, err
	}
	entry := Entry{
		Domains:  []string{domain},
		Username: strings.TrimSpace(username),
		Password: password,
	}
	if err := s.vault.SetWebEntry(entry); err != nil {
		return Entry{}, err
	}
	return entry, nil
}

// Payload devuelve el JSON {"username","password"} que el resolvedor de
// comandos de skill adjunta por la stdin del proceso consumidor. Viaja
// sólo dentro del proceso y de esa tubería: nunca por argv, entorno,
// resultados de herramientas ni logs.
func (s *Service) Payload(ctx context.Context, domain string) ([]byte, error) {
	entry, err := s.EnsureEntry(ctx, domain)
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]string{
		"username": entry.Username,
		"password": entry.Password,
	})
}
