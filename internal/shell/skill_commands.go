package shell

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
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
}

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
	child := &portableRuntime{disabled: rt.disabledMap(), registry: rt.registryOf(), used: rt.usedPtr(), depth: rt.depthOf() + 1}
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

// --- shims en shelles nativas: entorno y marcador de procedencia ---

// shimEnvForRun prepara el entorno de una shell nativa: antepone el
// directorio de shims al PATH y, si markerPath no es vacío, lo publica en
// LILITH_SHIM_MARKER para que cada shim anote su invocación.
func shimEnvForRun(env []string, shimsDir, markerPath string) []string {
	out := append([]string{}, env...)
	pathIdx := -1
	for i, kv := range out {
		if key, _, ok := strings.Cut(kv, "="); ok && strings.EqualFold(key, "PATH") {
			pathIdx = i
			break
		}
	}
	if pathIdx >= 0 {
		key, value, _ := strings.Cut(out[pathIdx], "=")
		if value != "" {
			out[pathIdx] = key + "=" + shimsDir + string(filepath.ListSeparator) + value
		} else {
			out[pathIdx] = key + "=" + shimsDir
		}
	} else {
		out = append(out, "PATH="+shimsDir)
	}
	if markerPath != "" {
		replaced := false
		for i, kv := range out {
			if strings.HasPrefix(kv, skills.ShimMarkerEnv+"=") {
				out[i] = skills.ShimMarkerEnv + "=" + markerPath
				replaced = true
				break
			}
		}
		if !replaced {
			out = append(out, skills.ShimMarkerEnv+"="+markerPath)
		}
	}
	return out
}

// readSkillMarker lee el archivo de marcador que escriben los shims y
// devuelve los usos deduplicados en orden de primera aparición.
func readSkillMarker(path string) []SkillUse {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var out []SkillUse
	seen := map[string]bool{}
	for _, line := range strings.Split(string(data), "\n") {
		name, skill, ok := strings.Cut(strings.TrimRight(line, "\r"), "\t")
		if !ok || name == "" || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, SkillUse{Name: name, Skill: skill})
	}
	return out
}
