package shell

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"

	portablesh "github.com/YahirHub/go-portable-shell"
	"github.com/lilith/li/internal/skills"
)

// SkillUse registra un comando de skill ejecutado durante una corrida de la
// herramienta shell, para reportar su procedencia en el resultado.
type SkillUse struct {
	Name  string `json:"name"`
	Skill string `json:"skill"`
}

// portableBuiltinNames son los builtins del intérprete portable (v0.2.1 de
// go-portable-shell). La librería los resuelve antes que cualquier handler,
// así que un comando de skill con uno de estos nombres jamás se ejecutaría:
// se registra como conflicto y no se indexa.
var portableBuiltinNames = []string{
	".", "[", "break", "cd", "command", "continue", "echo", "exec", "exit",
	"export", "false", "getopts", "hash", "local", "printf", "pwd", "read",
	"readonly", "return", "set", "shift", "source", "test", "times", "trap",
	"true", "type", "umask", "unset",
}

// ReservedSkillCommandNames devuelve los nombres que siempre ganan a un
// comando de skill (política de no sombreado), con la etiqueta del ganador.
func ReservedSkillCommandNames() map[string]string {
	out := make(map[string]string, len(portableBuiltinNames)+len(portableCommands)+1)
	for _, name := range portableBuiltinNames {
		out[name] = "portable shell builtin"
	}
	for _, name := range PortableCommandNames() {
		out[name] = "portable toolbox"
	}
	out["ripgrep"] = "portable toolbox"
	return out
}

// NewSkillRegistry construye el registro de comandos de skill con la
// política de no sombreado de Lilith: builtins y caja Go primero, ejecutable
// real en PATH después, y el comando de skill sólo si nadie más reclama el
// nombre. disabled marca las skills apagadas en /config (no aportan).
func NewSkillRegistry(list []skills.Skill, disabled func(skillName string) bool) *skills.Registry {
	return skills.BuildCommandRegistry(list, skills.CommandBuildOptions{
		Disabled: disabled,
		Reserved: ReservedSkillCommandNames(),
	})
}

// portableRuntime agrupa el estado compartido de una corrida portable: la
// caja deshabilitada por config, el registro de comandos de skill y la
// lista de usos a reportar. Lo comparten el handler principal, los hijos de
// xargs y los scripts .sh de skill anidados.
type portableRuntime struct {
	disabled map[string]bool
	registry *skills.Registry
	used     *[]SkillUse
	depth    int
	stdinFn  SkillStdinFunc
}

// SkillStdinFunc es el gancho con el que la capa de herramientas adjunta
// datos por la stdin de un comando de skill sin que la shell conozca su
// contenido: hoy lo usa el módulo de bóveda web para entregar la
// credencial de un dominio cuando un comando marcado `vault: true` se
// invoca como `<nombre> fill-login <dominio>`. Devuelve (payload, true)
// si la invocación es de ese tipo y hay datos que adjuntar; (nil, false)
// si la invocación no es asunto suyo; y error si tocaba adjuntar y algo
// falló (p. ej. bóveda bloqueada): la ejecución se aborta con ese mensaje
// y exit 127, sin lanzar el proceso. El payload nunca se anota en el
// resultado ni en logs.
type SkillStdinFunc func(ctx context.Context, cmd skills.Command, args []string) (payload []byte, handled bool, err error)

func (rt *portableRuntime) recordUse(name, skill string) {
	if rt == nil || rt.used == nil {
		return
	}
	for _, u := range *rt.used {
		if u.Name == name {
			return
		}
	}
	*rt.used = append(*rt.used, SkillUse{Name: name, Skill: skill})
}

func (rt *portableRuntime) handler(ctx context.Context, cmd portablesh.Command) (bool, error) {
	return portableCommandFallbackRT(ctx, cmd, rt)
}

// runSkillCommandPortable ejecuta un comando de skill dentro de la shell
// portable: el binario (o el script con su intérprete) corre como proceso
// hijo con los streams del comando, en el cwd de la sesión y con
// LILITH_SKILL_DIR/LILITH_SKILL_NAME en su entorno.
func runSkillCommandPortable(ctx context.Context, hc portableHandlerContext, scmd skills.Command, args []string, rt *portableRuntime) error {
	rt.recordUse(scmd.Name, scmd.SkillName)
	if rt != nil && rt.stdinFn != nil && scmd.Vault {
		payload, handled, perr := rt.stdinFn(ctx, scmd, args)
		if perr != nil {
			fmt.Fprintf(hc.Stderr, "%s: %v\n", scmd.Name, perr)
			return portablesh.ExitStatus(127)
		}
		if handled {
			hc.Stdin = bytes.NewReader(payload)
		}
	}
	env := skillEnv(hc.Env, scmd)
	dir := hc.Dir
	if scmd.CwdSkill {
		dir = scmd.SkillDir
	}
	switch {
	case len(scmd.Run) > 0:
		return execSkillArgv(ctx, hc, scmd.Name, scmd.Run, args, dir, env)
	case scmd.Via == "python":
		interp := firstLookPath("python3", "python")
		if interp == "" {
			fmt.Fprintf(hc.Stderr, "%s: skill command from %s needs Python and no python3/python was found in PATH\n", scmd.Name, scmd.SkillName)
			return portablesh.ExitStatus(127)
		}
		return execSkillArgv(ctx, hc, scmd.Name, []string{interp, scmd.Target}, args, dir, env)
	case scmd.Via == "powershell":
		if runtime.GOOS != "windows" {
			fmt.Fprintf(hc.Stderr, "%s: skill command from %s is a PowerShell script and only runs on Windows\n", scmd.Name, scmd.SkillName)
			return portablesh.ExitStatus(127)
		}
		return execSkillArgv(ctx, hc, scmd.Name, []string{"powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", scmd.Target}, args, dir, env)
	case scmd.Via == "sh":
		return runSkillScriptPortable(ctx, hc, scmd, args, dir, env, rt)
	default:
		return execSkillArgv(ctx, hc, scmd.Name, []string{scmd.Target}, args, dir, env)
	}
}

func execSkillArgv(ctx context.Context, hc portableHandlerContext, name string, prefix, args []string, dir string, env []string) error {
	argv := append(append([]string{}, prefix...), args...)
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.Env = env
	cmd.Stdin = hc.Stdin
	cmd.Stdout = hc.Stdout
	cmd.Stderr = hc.Stderr
	err := cmd.Run()
	if err == nil {
		return nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return portablesh.ExitStatus(exitErr.ExitCode())
	}
	if ctx.Err() != nil {
		return err
	}
	fmt.Fprintf(hc.Stderr, "%s: cannot execute %s: %v\n", name, argv[0], err)
	return portablesh.ExitStatus(127)
}

// runSkillScriptPortable ejecuta un script .sh de skill con un intérprete
// portable anidado que comparte el mismo runtime (el script puede usar la
// caja Go y otros comandos de skill). Los argumentos llegan como parámetros
// posicionales vía `set --`.
func runSkillScriptPortable(ctx context.Context, hc portableHandlerContext, scmd skills.Command, args []string, dir string, env []string, rt *portableRuntime) error {
	if rt != nil && rt.depth >= 4 {
		fmt.Fprintf(hc.Stderr, "%s: skill scripts nested too deeply (max 4)\n", scmd.Name)
		return portablesh.ExitStatus(126)
	}
	data, err := os.ReadFile(scmd.Target)
	if err != nil {
		fmt.Fprintf(hc.Stderr, "%s: cannot read skill script %s: %v\n", scmd.Name, scmd.Target, err)
		return portablesh.ExitStatus(127)
	}
	if len(data) > 4<<20 {
		fmt.Fprintf(hc.Stderr, "%s: skill script exceeds 4 MiB\n", scmd.Name)
		return portablesh.ExitStatus(126)
	}
	var script strings.Builder
	if len(args) > 0 {
		quoted := make([]string, len(args))
		for i, arg := range args {
			quoted[i] = xargsQuoteArg(arg)
		}
		script.WriteString("set -- " + strings.Join(quoted, " ") + "\n")
	}
	script.Write(data)
	child := &portableRuntime{disabled: rt.disabledMap(), registry: rt.registryOf(), used: rt.usedPtr(), depth: rt.depthOf() + 1, stdinFn: rt.stdinFnOf()}
	runner, err := portablesh.New(portablesh.Config{
		Name:    scmd.Name,
		Dir:     dir,
		Env:     env,
		Stdin:   hc.Stdin,
		Stdout:  hc.Stdout,
		Stderr:  hc.Stderr,
		Handler: child.handler,
	})
	if err != nil {
		fmt.Fprintf(hc.Stderr, "%s: %v\n", scmd.Name, err)
		return portablesh.ExitStatus(1)
	}
	runErr := runner.Run(ctx, script.String())
	if runErr == nil {
		return nil
	}
	if status, ok := portablesh.Status(runErr); ok {
		return portablesh.ExitStatus(status)
	}
	fmt.Fprintf(hc.Stderr, "%s: %v\n", scmd.Name, runErr)
	return portablesh.ExitStatus(1)
}

func (rt *portableRuntime) disabledMap() map[string]bool {
	if rt == nil {
		return nil
	}
	return rt.disabled
}

func (rt *portableRuntime) registryOf() *skills.Registry {
	if rt == nil {
		return nil
	}
	return rt.registry
}

func (rt *portableRuntime) usedPtr() *[]SkillUse {
	if rt == nil {
		return nil
	}
	return rt.used
}

func (rt *portableRuntime) depthOf() int {
	if rt == nil {
		return 0
	}
	return rt.depth
}

func (rt *portableRuntime) stdinFnOf() SkillStdinFunc {
	if rt == nil {
		return nil
	}
	return rt.stdinFn
}

// skillLineArgs tokeniza los argumentos que siguen al primer token de una
// línea de shell nativa (con la misma tokenización simple de
// splitFirstToken), para que el SkillStdinFunc decida si la invocación es
// suya (p. ej. `fill-login <dominio>` y nada más). Los operadores llegan
// como tokens propios y el proveedor rechaza cualquier patrón no exacto.
func skillLineArgs(command string) []string {
	_, rest, ok := splitFirstToken(command)
	if !ok {
		return nil
	}
	var args []string
	for len(args) < 16 {
		rest = strings.TrimLeft(rest, " \t")
		if rest == "" {
			break
		}
		tok, r, ok := splitFirstToken(rest)
		if !ok || tok == "" {
			break
		}
		args = append(args, tok)
		rest = r
	}
	return args
}

// skillEnv devuelve el entorno del comando con LILITH_SKILL_DIR y
// LILITH_SKILL_NAME fijados a la skill propietaria (reemplaza si ya venían).
func skillEnv(env []string, scmd skills.Command) []string {
	out := append([]string{}, env...)
	set := func(key, value string) {
		for i, kv := range out {
			if strings.HasPrefix(kv, key+"=") {
				out[i] = key + "=" + value
				return
			}
		}
		out = append(out, key+"="+value)
	}
	set("LILITH_SKILL_DIR", scmd.SkillDir)
	set("LILITH_SKILL_NAME", scmd.SkillName)
	return out
}

func firstLookPath(names ...string) string {
	for _, name := range names {
		if path, err := exec.LookPath(name); err == nil {
			return path
		}
	}
	return ""
}

// --- shelles nativas: resolución directa del primer token ---

// La herramienta gestiona las ejecuciones directas de comandos de skill
// en TODAS las shelles, sin scripts de sistema: nada de shims generados
// ni de PATH manipulado. En la shell portable la resolución es en proceso
// (portableCommandFallbackRT). En las shelles nativas, Run reescribe el
// primer token de la línea cuando es un comando de skill registrado,
// sustituyéndolo por el argv absoluto y citado del binario (o del
// intérprete con el script), con LILITH_SKILL_DIR/LILITH_SKILL_NAME
// fijados para ese comando. El resto de la línea —argumentos con sus
// comillas, pipes, redirecciones, encadenados— lo sigue parseando la
// shell pedida, intacto, así que la semántica no cambia. La procedencia
// no necesita ningún marcador: la propia herramienta sabe qué reescribió
// y lo anota en Result.SkillUses.
//
// Límites deliberados: sólo se reescribe el PRIMER token de la línea y
// sólo si es el nombre desnudo (o citado) del comando; una invocación en
// mitad de la línea o por ruta explícita sigue siendo asunto de la
// shell. Y `cwd: skill` del frontmatter sólo se honra al pie de la
// letra en la shell portable: en una nativa el comando corre en el cwd
// de la sesión.

// splitFirstToken separa el primer token de una línea de comando (con su
// posible citado) del resto, que se devuelve sin tocar —incluido el
// separador que seguía al token— para poder reensamblar la línea.
func splitFirstToken(command string) (token, rest string, ok bool) {
	s := strings.TrimLeft(command, " \t")
	if s == "" {
		return "", "", false
	}
	if s[0] == '"' || s[0] == '\'' {
		end := strings.IndexByte(s[1:], s[0])
		if end < 0 {
			return "", "", false
		}
		return s[1 : 1+end], s[1+end+1:], true
	}
	if idx := strings.IndexAny(s, " \t;|&"); idx >= 0 {
		return s[:idx], s[idx:], true
	}
	return s, "", true
}

// resolveSkillCommandNative resuelve el primer token de una línea para
// una shell nativa. Devuelve:
//   - rewritten y use: la línea reescrita y el uso a anotar.
//   - failMsg: el token es un comando de skill conocido pero no
//     ejecutable aquí (otra plataforma, skill deshabilitada, falta el
//     intérprete): Run devuelve ese error explícito con exit 127 en vez
//     de lanzar la shell.
//   - todo vacío: el token no es un comando de skill; la línea sigue tal
//     cual hacia la shell, que aplicará su PATH como siempre.
func resolveSkillCommandNative(command, shellKind string, reg *skills.Registry) (rewritten string, use *SkillUse, failMsg string) {
	if reg == nil {
		return "", nil, ""
	}
	token, rest, ok := splitFirstToken(command)
	if !ok || token == "" || strings.ContainsAny(token, `/\=`) {
		return "", nil, ""
	}
	// Los nombres del registro nunca contienen puntos (validCommandName),
	// así que recortar un ".exe" final es seguro: el modelo puede
	// escribir el nombre del binario con su extensión, como hace la
	// shell portable.
	name := strings.TrimSuffix(strings.ToLower(token), ".exe")
	scmd, found := reg.Lookup(name)
	if !found {
		if reason := reg.UnavailableReason(name); reason != "" {
			return "", nil, fmt.Sprintf("%s: %s", token, reason)
		}
		if skill, disabled := reg.DisabledCommandSkill(name); disabled {
			return "", nil, fmt.Sprintf("%s: comando de la skill %s, deshabilitada en /config (actívala para poder usarlo)", token, skill)
		}
		return "", nil, ""
	}
	argv, errMsg := nativeSkillArgv(scmd, shellKind)
	if errMsg != "" {
		return "", nil, errMsg
	}
	return quoteNativeInvocation(argv, scmd, shellKind) + rest, &SkillUse{Name: scmd.Name, Skill: scmd.SkillName}, ""
}

// nativeSkillArgv construye el argv (sin los argumentos del usuario) con
// el que una shell nativa ejecutaría el comando, o un mensaje de error
// explícito si falta el intérprete necesario en esta máquina.
func nativeSkillArgv(scmd skills.Command, shellKind string) ([]string, string) {
	switch {
	case len(scmd.Run) > 0:
		return scmd.Run, ""
	case scmd.Via == "python":
		order := []string{"python3", "python"}
		if runtime.GOOS == "windows" {
			order = []string{"python", "python3"}
		}
		interp := firstLookPath(order...)
		if interp == "" {
			return nil, fmt.Sprintf("lilith: el comando '%s' (skill %s) necesita Python y no hay python3/python en PATH", scmd.Name, scmd.SkillName)
		}
		return []string{interp, scmd.Target}, ""
	case scmd.Via == "sh":
		if shellKind == ShellBash || shellKind == ShellSh {
			return []string{"sh", scmd.Target}, ""
		}
		if bash := firstLookPath("bash"); bash != "" {
			return []string{bash, scmd.Target}, ""
		}
		return nil, fmt.Sprintf("lilith: el comando '%s' (skill %s) es un script .sh y necesita bash en esta shell (o usa shell=portable)", scmd.Name, scmd.SkillName)
	case scmd.Via == "powershell":
		if runtime.GOOS != "windows" {
			return nil, fmt.Sprintf("lilith: el comando '%s' (skill %s) es un script de PowerShell y sólo corre en Windows", scmd.Name, scmd.SkillName)
		}
		return []string{"powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", scmd.Target}, ""
	default:
		return []string{scmd.Target}, ""
	}
}

// quoteNativeInvocation renderiza el argv de un comando de skill como el
// inicio de una línea de la shell indicada, fijando antes
// LILITH_SKILL_DIR y LILITH_SKILL_NAME para ese comando: en POSIX como
// prefijo de entorno de la propia invocación; en PowerShell y cmd como
// asignaciones previas de la misma línea (la shell es un proceso de un
// solo uso por comando, así que el ámbito efectivo es esta ejecución).
func quoteNativeInvocation(argv []string, scmd skills.Command, shellKind string) string {
	quoted := make([]string, len(argv))
	switch shellKind {
	case ShellPowerShell:
		for i, tok := range argv {
			quoted[i] = psQuote(tok)
		}
		return "$env:LILITH_SKILL_DIR=" + psQuoteSingle(scmd.SkillDir) +
			"; $env:LILITH_SKILL_NAME=" + psQuoteSingle(scmd.SkillName) +
			"; & " + strings.Join(quoted, " ")
	case ShellCmd:
		for i, tok := range argv {
			quoted[i] = cmdQuoteTok(tok)
		}
		return `set "LILITH_SKILL_DIR=` + scmd.SkillDir + `"& set "LILITH_SKILL_NAME=` + scmd.SkillName + `"& ` + strings.Join(quoted, " ")
	default: // bash, sh y cualquier otra POSIX
		for i, tok := range argv {
			quoted[i] = posixQuote(tok)
		}
		return "LILITH_SKILL_DIR=" + posixQuote(scmd.SkillDir) +
			" LILITH_SKILL_NAME=" + posixQuote(scmd.SkillName) +
			" " + strings.Join(quoted, " ")
	}
}

// psQuote cita un token para PowerShell entre comillas dobles (escapa el
// backtick, la comilla y el $, que dentro de "..." son especiales).
func psQuote(s string) string {
	r := strings.NewReplacer("`", "``", `"`, "`\"", "$", "`$")
	return `"` + r.Replace(s) + `"`
}

// psQuoteSingle cita un valor para PowerShell entre comillas simples
// (literales; la comilla simple interna se duplica).
func psQuoteSingle(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

// cmdQuoteTok cita un token para cmd.exe entre comillas dobles. cmd no
// tiene escape para comillas internas; las rutas que genera Lilith no
// las contienen.
func cmdQuoteTok(s string) string {
	return `"` + s + `"`
}

// posixQuote cita un token para sh/bash entre comillas simples.
func posixQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
