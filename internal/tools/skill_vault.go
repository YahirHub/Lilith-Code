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
	"fmt"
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
		// Es una invocación de consumo de bóveda: a partir de aquí todo
		// fallo es explícito y el comando no se ejecuta sin payload.
		if !webvault.Enabled(settings) {
			return nil, true, errors.New("el comando " + cmd.Name + " consume la bóveda web, pero el módulo experimental está desactivado (el usuario puede activarlo en /config → Seguridad → Bóveda web)")
		}
		if len(args) != 2 {
			return nil, true, fmt.Errorf("uso: %s fill-login <dominio>", cmd.Name)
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
