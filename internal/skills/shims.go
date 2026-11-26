package skills

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// Los shims hacen que los comandos de skill existan por nombre también en
// las shelles nativas (PowerShell, cmd, bash del sistema): Lilith genera un
// directorio propio (~/.li/shims) y lo antepone al PATH sólo de los procesos
// shell que ella lanza — nunca toca el PATH del sistema.
//
// En Windows se generan dos archivos por comando: `<nombre>.cmd` (para cmd y
// PowerShell; es el mismo patrón que usa npm para sus binarios) y `<nombre>`
// (script sh para Git Bash y similares). En Unix basta el script sh. Cada
// shim es autónomo: conoce su destino, fija LILITH_SKILL_DIR/LILITH_SKILL_NAME
// y, si la variable LILITH_SHIM_MARKER apunta a un archivo, anota ahí su
// nombre y su skill para que Lilith pueda reportar la procedencia.
//
// Se prefieren shims de texto a un lanzador binario multicall porque no
// requieren compilar ni embeber binarios por plataforma dentro de Lilith y
// el usuario puede inspeccionarlos. La contrapartida conocida es el quoting
// de argumentos en .cmd (el mismo límite que tienen los shims de npm); la
// ruta exacta sigue siendo la shell portable, que resuelve en proceso.

const shimManifestName = ".lilith-shims.json"

// ShimMarkerEnv es la variable que, cuando apunta a un archivo, ordena a los
// shims anotar cada invocación (nombre<TAB>skill por línea).
const ShimMarkerEnv = "LILITH_SHIM_MARKER"

type shimManifest struct {
	Hash  string   `json:"hash"`
	Files []string `json:"files"`
}

// EnsureShims deja el directorio de shims exactamente como pide el registro:
// crea/actualiza los shims de los comandos indexados y borra los que Lilith
// generó antes y ya no aplican. Es idempotente y barato cuando nada cambió
// (compara una huella del registro con el manifiesto guardado).
func EnsureShims(dir string, reg *Registry) error {
	if strings.TrimSpace(dir) == "" {
		return nil
	}
	desired := desiredShims(reg, runtime.GOOS)
	hash := shimHash(desired)

	manifestPath := filepath.Join(dir, shimManifestName)
	var previous shimManifest
	if data, err := os.ReadFile(manifestPath); err == nil {
		_ = json.Unmarshal(data, &previous)
	}
	if previous.Hash == hash {
		missing := false
		for name := range desired {
			if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
				missing = true
				break
			}
		}
		if !missing {
			return nil
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	keep := map[string]bool{}
	for name := range desired {
		keep[name] = true
	}
	for _, old := range previous.Files {
		if !keep[old] {
			_ = os.Remove(filepath.Join(dir, old))
		}
	}
	files := make([]string, 0, len(desired))
	for name, content := range desired {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
			return err
		}
		files = append(files, name)
	}
	sort.Strings(files)
	data, err := json.Marshal(shimManifest{Hash: hash, Files: files})
	if err != nil {
		return err
	}
	return os.WriteFile(manifestPath, data, 0o644)
}

func desiredShims(reg *Registry, goos string) map[string]string {
	out := map[string]string{}
	if reg == nil {
		return out
	}
	for _, name := range reg.Names {
		cmd := reg.Commands[name]
		if goos == "windows" {
			out[name+".cmd"] = cmdShim(cmd)
			out[name] = shShim(cmd)
		} else {
			out[name] = shShim(cmd)
		}
	}
	return out
}

func shimHash(desired map[string]string) string {
	names := make([]string, 0, len(desired))
	for name := range desired {
		names = append(names, name)
	}
	sort.Strings(names)
	h := sha256.New()
	for _, name := range names {
		fmt.Fprintf(h, "%s\x00%s\x00", name, desired[name])
	}
	return hex.EncodeToString(h.Sum(nil))
}

// --- contenido de los shims ---

func markerLineSH(cmd Command) string {
	return fmt.Sprintf("if [ -n \"$LILITH_SHIM_MARKER\" ]; then printf '%%s\\t%%s\\n' '%s' '%s' >> \"$LILITH_SHIM_MARKER\" 2>/dev/null; fi\n",
		cmd.Name, cmd.SkillName)
}

func markerLineCMD(cmd Command) string {
	return fmt.Sprintf("if defined LILITH_SHIM_MARKER >>\"%%LILITH_SHIM_MARKER%%\" echo %s\t%s\n", cmd.Name, cmd.SkillName)
}

// shArgv construye el argv (sin los argumentos del usuario) que ejecuta el
// comando en un shim sh, o una línea de error explícito si falta el
// intérprete necesario en esta máquina.
func shArgv(cmd Command) (argv string, errMsg string) {
	switch {
	case len(cmd.Run) > 0:
		parts := make([]string, len(cmd.Run))
		for i, tok := range cmd.Run {
			parts[i] = shQuoteToken(tok)
		}
		return strings.Join(parts, " "), ""
	case cmd.Via == "python":
		interp := lookInterpreter("python3", "python")
		if interp == "" {
			return "", "lilith: el comando '" + cmd.Name + "' (skill " + cmd.SkillName + ") necesita Python y no hay python3/python en PATH"
		}
		return interp + " " + shQuote(cmd.Target), ""
	case cmd.Via == "sh":
		return "sh " + shQuote(cmd.Target), ""
	case cmd.Via == "powershell":
		return "powershell.exe -NoProfile -ExecutionPolicy Bypass -File " + shQuote(cmd.Target), ""
	default:
		return shQuote(cmd.Target), ""
	}
}

func shShim(cmd Command) string {
	var b strings.Builder
	b.WriteString("#!/bin/sh\n")
	fmt.Fprintf(&b, "# Generado por Lilith: comando '%s' de la skill %s. No editar.\n", cmd.Name, cmd.SkillName)
	b.WriteString(markerLineSH(cmd))
	fmt.Fprintf(&b, "export LILITH_SKILL_DIR=%s LILITH_SKILL_NAME=%s\n", shQuote(cmd.SkillDir), shQuote(cmd.SkillName))
	if cmd.CwdSkill {
		fmt.Fprintf(&b, "cd %s || exit 127\n", shQuote(cmd.SkillDir))
	}
	argv, errMsg := shArgv(cmd)
	if errMsg != "" {
		fmt.Fprintf(&b, "echo %s >&2\nexit 127\n", shQuote(errMsg))
		return b.String()
	}
	fmt.Fprintf(&b, "exec %s \"$@\"\n", argv)
	return b.String()
}

// cmdArgv es el equivalente para shims .cmd (Windows).
func cmdArgv(cmd Command) (argv string, errMsg string) {
	switch {
	case len(cmd.Run) > 0:
		parts := make([]string, len(cmd.Run))
		for i, tok := range cmd.Run {
			parts[i] = cmdQuoteToken(tok)
		}
		return strings.Join(parts, " "), ""
	case cmd.Via == "python":
		interp := lookInterpreter("python", "python3")
		if interp == "" {
			return "", "lilith: el comando '" + cmd.Name + "' (skill " + cmd.SkillName + ") necesita Python y no hay python/python3 en PATH"
		}
		return interp + " " + cmdQuote(cmd.Target), ""
	case cmd.Via == "sh":
		if lookInterpreter("bash") == "" {
			return "", "lilith: el comando '" + cmd.Name + "' (skill " + cmd.SkillName + ") es un script .sh y necesita bash (o usa shell=portable)"
		}
		return "bash " + cmdQuote(cmd.Target), ""
	case cmd.Via == "powershell":
		return "powershell.exe -NoProfile -ExecutionPolicy Bypass -File " + cmdQuote(cmd.Target), ""
	default:
		return cmdQuote(cmd.Target), ""
	}
}

func cmdShim(cmd Command) string {
	var b strings.Builder
	b.WriteString("@echo off\r\n")
	fmt.Fprintf(&b, "rem Generado por Lilith: comando '%s' de la skill %s. No editar.\r\n", cmd.Name, cmd.SkillName)
	b.WriteString(strings.ReplaceAll(markerLineCMD(cmd), "\n", "\r\n"))
	fmt.Fprintf(&b, "set \"LILITH_SKILL_DIR=%s\"\r\n", cmd.SkillDir)
	fmt.Fprintf(&b, "set \"LILITH_SKILL_NAME=%s\"\r\n", cmd.SkillName)
	if cmd.CwdSkill {
		fmt.Fprintf(&b, "cd /d \"%s\"\r\n", cmd.SkillDir)
	}
	argv, errMsg := cmdArgv(cmd)
	if errMsg != "" {
		fmt.Fprintf(&b, "echo %s 1>&2\r\nexit /b 127\r\n", errMsg)
		return b.String()
	}
	fmt.Fprintf(&b, "%s %%*\r\nexit /b %%ERRORLEVEL%%\r\n", argv)
	return b.String()
}

func lookInterpreter(names ...string) string {
	for _, name := range names {
		if _, err := exec.LookPath(name); err == nil {
			return name
		}
	}
	return ""
}

// shQuote cita una ruta para sh entre comillas simples.
func shQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'"
}

// shQuoteToken cita un token de argv `run:`: los nombres desnudos seguros
// (intérpretes como python3) quedan sin citar; el resto va entre comillas.
func shQuoteToken(tok string) string {
	if tok != "" && !strings.ContainsAny(tok, " \t'\"\\$`!&|;<>(){}[]*?~#") && !strings.Contains(tok, "/") {
		return tok
	}
	if !strings.ContainsAny(tok, " \t'\"$`!") {
		return tok // rutas con / pero sin caracteres peligrosos
	}
	return shQuote(tok)
}

// cmdQuote cita una ruta para .cmd entre comillas dobles.
func cmdQuote(s string) string {
	return "\"" + strings.ReplaceAll(s, "\"", "") + "\""
}

func cmdQuoteToken(tok string) string {
	if tok != "" && !strings.ContainsAny(tok, " \t\"&|<>^%") {
		return tok
	}
	return cmdQuote(tok)
}
