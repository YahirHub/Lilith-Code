package tools

// Proveedor de payloads de la bóveda web para comandos de skill
// (módulo experimental webvault): cuando un comando marcado
// `vault: true` en el frontmatter de su skill se invoca como
// `<comando> fill-login <dominio>`, la herramienta shell llama a esta
// función y adjunta el JSON devuelto por la stdin del proceso. El
// payload no pasa por argv, ni por el entorno, ni por el resultado de
// la herramienta, ni por ningún log.

import (
	"context"
	"errors"
	"strings"

	"github.com/lilith/li/internal/config"
	"github.com/lilith/li/internal/shell"
	"github.com/lilith/li/internal/skills"
	"github.com/lilith/li/internal/webvault"
)

func skillVaultStdin(env Env, settings config.Settings) shell.SkillStdinFunc {
	return func(ctx context.Context, cmd skills.Command, args []string) ([]byte, bool, error) {
		if len(args) == 0 || args[0] != "fill-login" {
			return nil, false, nil
		}
		// Solo es consumo de bóveda el patrón exacto
		// `fill-login <dominio>` con un argumento con forma de dominio.
		// Cualquier otra forma —un flag como --help/-h/--version, sin
		// argumento, o con argumentos de más— NO es asunto de la bóveda:
		// el comando corre normal, sin payload y sin prompt, y su propio
		// manejo de uso/ayuda responde. (Antes, `fill-login --help`
		// trataba "--help" como dominio y disparaba el prompt de
		// captura, saliendo con 127 si el usuario lo cancelaba.)
		if len(args) != 2 || !looksLikeDomain(args[1]) {
			return nil, false, nil
		}
		// Es una invocación de consumo de bóveda: a partir de aquí todo
		// fallo es explícito y el comando no se ejecuta sin payload.
		if !webvault.Enabled(settings) {
			return nil, true, errors.New("el comando " + cmd.Name + " consume la bóveda web, pero el módulo experimental está desactivado (el usuario puede activarlo en /config → Seguridad → Bóveda web)")
		}
		if strings.TrimSpace(env.ConfigDir) == "" || env.RequestSecret == nil {
			return nil, true, errors.New("bóveda web no disponible en esta sesión")
		}
		payload, err := webvaultService(env).Payload(ctx, args[1])
		if err != nil {
			if errors.Is(err, webvault.ErrLocked) {
				return nil, true, errors.New("bóveda bloqueada: el usuario debe desbloquearla (acción unlock_vault de ssh_remote) antes de usar fill-login")
			}
			return nil, true, err
		}
		return payload, true, nil
	}
}

// looksLikeDomain distingue un dominio de un flag u otra cosa: no vacío,
// sin guion inicial (los flags empiezan por '-') y con punto (o el
// literal localhost). Es deliberadamente simple: su único trabajo es no
// confundir `--help` con un dominio y disparar el prompt de la bóveda.
func looksLikeDomain(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" || strings.HasPrefix(s, "-") {
		return false
	}
	if s == "localhost" {
		return true
	}
	return strings.Contains(s, ".")
}
