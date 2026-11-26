package shell

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/lilith/li/internal/skills"
)

// skillFixture crea una skill en disco (SKILL.md mínimo + archivos) y
// devuelve el skills.Skill correspondiente.
func skillFixture(t *testing.T, name string, files map[string]string) skills.Skill {
	t.Helper()
	dir := filepath.Join(t.TempDir(), name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	md := "---\nname: " + name + "\ndescription: fixture\n---\n# " + name + "\n"
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(md), 0o644); err != nil {
		t.Fatal(err)
	}
	for rel, content := range files {
		full := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return skills.Skill{Name: name, Description: "fixture", FilePath: filepath.Join(dir, "SKILL.md"), BaseDir: dir, Source: "user"}
}

func TestSkillCommandPortableEndToEnd(t *testing.T) {
	sk := skillFixture(t, "eco", map[string]string{
		"bin/saluda": "#!/bin/sh\necho \"args: $*\"\necho \"dir: $LILITH_SKILL_DIR\"\necho \"name: $LILITH_SKILL_NAME\"\necho \"pwd: $PWD\"\n",
	})
	reg := NewSkillRegistry([]skills.Skill{sk}, nil)
	if reg.Empty() {
		t.Fatal("el registro debió indexar saluda")
	}
	work := t.TempDir()
	res, err := Run(context.Background(), Request{
		Command: "saluda uno dos", Dir: work, Shell: "portable", SkillCommands: reg,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 0 {
		t.Fatalf("exit=%d stderr=%s", res.ExitCode, res.Stderr)
	}
	for _, want := range []string{"args: uno dos", "dir: " + sk.BaseDir, "name: eco", "pwd: " + work} {
		if !strings.Contains(res.Stdout, want) {
			t.Fatalf("stdout=%q, falta %q", res.Stdout, want)
		}
	}
	if len(res.SkillUses) != 1 || res.SkillUses[0] != (SkillUse{Name: "saluda", Skill: "eco"}) {
		t.Fatalf("SkillUses=%+v", res.SkillUses)
	}
}

func TestSkillScriptShPortableEndToEnd(t *testing.T) {
	sk := skillFixture(t, "guiones", map[string]string{
		"scripts/hola.sh": "echo \"script args: $*\"\necho \"skill: $LILITH_SKILL_NAME\"\n",
	})
	reg := NewSkillRegistry([]skills.Skill{sk}, nil)
	res, err := Run(context.Background(), Request{
		Command: "hola desde el script", Dir: t.TempDir(), Shell: "portable", SkillCommands: reg,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 0 || !strings.Contains(res.Stdout, "script args: desde el script") || !strings.Contains(res.Stdout, "skill: guiones") {
		t.Fatalf("exit=%d stdout=%q stderr=%q", res.ExitCode, res.Stdout, res.Stderr)
	}
	if len(res.SkillUses) != 1 || res.SkillUses[0].Name != "hola" {
		t.Fatalf("SkillUses=%+v", res.SkillUses)
	}
}

func TestSkillCommandOtherPlatformExplicitError(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("la fixture es un .exe: en Windows sí correría")
	}
	sk := skillFixture(t, "winonly", map[string]string{"bin/solo.exe": "MZ"})
	reg := NewSkillRegistry([]skills.Skill{sk}, nil)
	res, err := Run(context.Background(), Request{
		Command: "solo", Dir: t.TempDir(), Shell: "portable", SkillCommands: reg,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 127 || !strings.Contains(res.Stderr, "winonly") {
		t.Fatalf("exit=%d stderr=%q (debió ser el error explícito de plataforma)", res.ExitCode, res.Stderr)
	}
}

func TestSkillCommandNativeDirectEndToEnd(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("la aserción nativa usa sh; la reescritura para PowerShell/cmd se cubre en los tests unitarios")
	}
	sk := skillFixture(t, "eco", map[string]string{
		"bin/saluda": "#!/bin/sh\necho \"nativo: $*\"\necho \"dir: $LILITH_SKILL_DIR\"\necho \"name: $LILITH_SKILL_NAME\"\n",
	})
	reg := NewSkillRegistry([]skills.Skill{sk}, nil)
	// El pipe lo sigue parseando la shell pedida: la herramienta sólo
	// reescribe el primer token y el resto de la línea queda intacto.
	res, err := Run(context.Background(), Request{
		Command: "saluda desde sh | tr a-z A-Z", Dir: t.TempDir(), Shell: "sh",
		SkillCommands: reg,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 0 {
		t.Fatalf("exit=%d stdout=%q stderr=%q", res.ExitCode, res.Stdout, res.Stderr)
	}
	for _, want := range []string{"NATIVO: DESDE SH", "DIR: " + strings.ToUpper(sk.BaseDir), "NAME: ECO"} {
		if !strings.Contains(res.Stdout, want) {
			t.Fatalf("stdout=%q, falta %q", res.Stdout, want)
		}
	}
	if len(res.SkillUses) != 1 || res.SkillUses[0] != (SkillUse{Name: "saluda", Skill: "eco"}) {
		t.Fatalf("SkillUses=%+v (la procedencia la anota la propia herramienta)", res.SkillUses)
	}
	if res.Command != "saluda desde sh | tr a-z A-Z" {
		t.Fatalf("el resultado debe mostrar la línea original, no la reescrita: %q", res.Command)
	}
}

func TestResolveSkillCommandNativePowerShell(t *testing.T) {
	target := `C:\Users\Admin\.li\skills\browser-ctl-skill\skill\bin\browser-ctl.exe`
	skillDir := `C:\Users\Admin\.li\skills\browser-ctl-skill\skill`
	reg := &skills.Registry{Commands: map[string]skills.Command{
		"browser-ctl": {Name: "browser-ctl", SkillName: "browser-ctl", SkillDir: skillDir, Target: target},
	}, Names: []string{"browser-ctl"}}
	rewritten, use, fail := resolveSkillCommandNative(`browser-ctl run "goto https://google.com"`, ShellPowerShell, reg)
	if fail != "" || use == nil {
		t.Fatalf("use=%+v fail=%q", use, fail)
	}
	wantSuffix := `& "` + target + `" run "goto https://google.com"`
	if !strings.HasSuffix(rewritten, wantSuffix) {
		t.Fatalf("rewritten=%q, debe terminar en %q (los argumentos del usuario, intactos)", rewritten, wantSuffix)
	}
	if !strings.Contains(rewritten, "$env:LILITH_SKILL_DIR='"+skillDir+"';") || !strings.Contains(rewritten, "$env:LILITH_SKILL_NAME='browser-ctl';") {
		t.Fatalf("rewritten=%q, faltan las asignaciones de entorno", rewritten)
	}
	if use.Name != "browser-ctl" || use.Skill != "browser-ctl" {
		t.Fatalf("use=%+v", use)
	}
	// Con la extensión también resuelve (el nombre del registro no la lleva).
	rewritten2, use2, _ := resolveSkillCommandNative(`browser-ctl.exe run "snapshot"`, ShellPowerShell, reg)
	if use2 == nil || !strings.Contains(rewritten2, `& "`+target+`"`) {
		t.Fatalf("con .exe: rewritten=%q use=%+v", rewritten2, use2)
	}
	// En cmd la invocación va citada tras los set de entorno.
	rewritten3, _, _ := resolveSkillCommandNative(`browser-ctl run "snapshot"`, ShellCmd, reg)
	if !strings.Contains(rewritten3, `set "LILITH_SKILL_DIR=`+skillDir+`"&`) || !strings.Contains(rewritten3, `"`+target+`" run "snapshot"`) {
		t.Fatalf("cmd: rewritten=%q", rewritten3)
	}
}

func TestResolveSkillCommandNativeLeavesOthersAlone(t *testing.T) {
	reg := &skills.Registry{Commands: map[string]skills.Command{
		"toolx": {Name: "toolx", SkillName: "demo", SkillDir: "/tmp/demo", Target: "/tmp/demo/bin/toolx"},
	}, Names: []string{"toolx"}}
	for _, line := range []string{
		"echo toolx",         // no es el primer token
		"desconocido --flag", // nombre ajeno
		"./toolx run",        // invocación por ruta: asunto de la shell
		"TOOLX=1 toolx",      // asignación previa: no se toca
		"cd /tmp && toolx",   // en mitad de la línea: no se toca
	} {
		rewritten, use, fail := resolveSkillCommandNative(line, ShellBash, reg)
		if rewritten != "" || use != nil || fail != "" {
			t.Fatalf("%q debió quedar intacta: rewritten=%q use=%+v fail=%q", line, rewritten, use, fail)
		}
	}
}

func TestSkillCommandNativeUnavailableAndDisabled(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("la fixture es un .exe: en Windows sí correría")
	}
	sk := skillFixture(t, "winonly", map[string]string{"bin/solo.exe": "MZ"})
	reg := NewSkillRegistry([]skills.Skill{sk}, nil)
	res, err := Run(context.Background(), Request{
		Command: "solo", Dir: t.TempDir(), Shell: "sh", SkillCommands: reg,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 127 || !strings.Contains(res.Stderr, "winonly") {
		t.Fatalf("exit=%d stderr=%q (debió ser el error explícito de plataforma, sin lanzar la shell)", res.ExitCode, res.Stderr)
	}

	sk2 := skillFixture(t, "apagada", map[string]string{"bin/hola": "#!/bin/sh\necho hola\n"})
	regOff := NewSkillRegistry([]skills.Skill{sk2}, func(name string) bool { return name == "apagada" })
	res2, err := Run(context.Background(), Request{
		Command: "hola", Dir: t.TempDir(), Shell: "sh", SkillCommands: regOff,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res2.ExitCode != 127 || !strings.Contains(res2.Stderr, "deshabilitada") || !strings.Contains(res2.Stderr, "apagada") {
		t.Fatalf("exit=%d stderr=%q (debió ser el error explícito de skill deshabilitada)", res2.ExitCode, res2.Stderr)
	}
}

func TestNewSkillRegistryReservedNamesWin(t *testing.T) {
	sk := skillFixture(t, "sombra", map[string]string{
		"bin/grep": "#!/bin/sh\necho sombra\n",
		"bin/echo": "#!/bin/sh\necho sombra\n",
	})
	reg := NewSkillRegistry([]skills.Skill{sk}, nil)
	if _, ok := reg.Lookup("grep"); ok {
		t.Fatal("grep es de la caja Go: el comando de skill no debió indexarse")
	}
	if _, ok := reg.Lookup("echo"); ok {
		t.Fatal("echo es un builtin portable: el comando de skill no debió indexarse")
	}
	if len(reg.Conflicts) != 2 {
		t.Fatalf("conflicts=%+v", reg.Conflicts)
	}
}

// --- Consumo de la bóveda web desde comandos de skill (stdin) ---

// vaultSkillFixture crea una skill con un comando marcado `vault: true`
// cuyo binario informa sólo de si la stdin trae el payload esperado: el
// contenido jamás se ecoa, igual que haría un consumidor real.
func vaultSkillFixture(t *testing.T) skills.Skill {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "vaultdemo")
	if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	md := "---\nname: vaultdemo\ndescription: fixture de bóveda\ncommands:\n  - name: vaultdemo\n    bin: bin/vaultdemo\n    vault: true\n---\n# vaultdemo\n"
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(md), 0o644); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\n" +
		"p=$(cat)\n" +
		"case \"$p\" in\n" +
		"  *'\"username\":\"vault-user-7f3\"'*'\"password\":\"vault-pass-9z!\"'*) echo payload-ok ;;\n" +
		"  *) echo payload-missing ;;\n" +
		"esac\n" +
		"echo \"args: $*\"\n"
	if err := os.WriteFile(filepath.Join(dir, "bin", "vaultdemo"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return skills.Skill{Name: "vaultdemo", Description: "fixture", FilePath: filepath.Join(dir, "SKILL.md"), BaseDir: dir, Source: "user"}
}

func vaultTestProvider(_ context.Context, _ skills.Command, args []string) ([]byte, bool, error) {
	if len(args) == 2 && args[0] == "fill-login" {
		return []byte(`{"username":"vault-user-7f3","password":"vault-pass-9z!"}`), true, nil
	}
	return nil, false, nil
}

func assertNoSkillVaultLeak(t *testing.T, res Result) {
	t.Helper()
	combined := res.Stdout + "\n" + res.Stderr + "\n" + res.Command
	if strings.Contains(combined, "vault-user-7f3") || strings.Contains(combined, "vault-pass-9z!") {
		t.Fatalf("el resultado filtró el payload: %+v", res)
	}
}

func TestSkillVaultFillLoginPortable(t *testing.T) {
	sk := vaultSkillFixture(t)
	reg := NewSkillRegistry([]skills.Skill{sk}, nil)
	cmd, ok := reg.Lookup("vaultdemo")
	if !ok || !cmd.Vault {
		t.Fatalf("el comando debió indexarse marcado vault: %+v ok=%v", cmd, ok)
	}
	res, err := Run(context.Background(), Request{
		Command: "vaultdemo fill-login example.com", Dir: t.TempDir(), Shell: "portable",
		SkillCommands: reg, SkillStdin: vaultTestProvider,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 0 || !strings.Contains(res.Stdout, "payload-ok") {
		t.Fatalf("exit=%d stdout=%q stderr=%q", res.ExitCode, res.Stdout, res.Stderr)
	}
	assertNoSkillVaultLeak(t, res)

	// Una invocación que no es fill-login no recibe payload.
	res, err = Run(context.Background(), Request{
		Command: "vaultdemo otra cosa", Dir: t.TempDir(), Shell: "portable",
		SkillCommands: reg, SkillStdin: vaultTestProvider,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Stdout, "payload-missing") {
		t.Fatalf("stdout=%q (no debió adjuntarse payload)", res.Stdout)
	}
	assertNoSkillVaultLeak(t, res)
}

func TestSkillVaultFillLoginNative(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("la aserción nativa usa sh")
	}
	sk := vaultSkillFixture(t)
	reg := NewSkillRegistry([]skills.Skill{sk}, nil)
	// BackgroundOnTimeout=true: ejercita también la ruta detachable, que
	// es la que la herramienta shell usa por defecto.
	res, err := Run(context.Background(), Request{
		Command: "vaultdemo fill-login example.com", Dir: t.TempDir(), Shell: "sh",
		SkillCommands: reg, SkillStdin: vaultTestProvider, BackgroundOnTimeout: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 0 || !strings.Contains(res.Stdout, "payload-ok") {
		t.Fatalf("exit=%d stdout=%q stderr=%q", res.ExitCode, res.Stdout, res.Stderr)
	}
	assertNoSkillVaultLeak(t, res)
}

func TestSkillVaultProviderErrorAborts(t *testing.T) {
	sk := vaultSkillFixture(t)
	reg := NewSkillRegistry([]skills.Skill{sk}, nil)
	locked := func(_ context.Context, _ skills.Command, args []string) ([]byte, bool, error) {
		return nil, true, errors.New("bóveda bloqueada")
	}
	res, err := Run(context.Background(), Request{
		Command: "vaultdemo fill-login example.com", Dir: t.TempDir(), Shell: "portable",
		SkillCommands: reg, SkillStdin: locked,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 127 || !strings.Contains(res.Stderr, "bóveda bloqueada") {
		t.Fatalf("exit=%d stderr=%q (debió abortar con el error del proveedor)", res.ExitCode, res.Stderr)
	}
	if strings.Contains(res.Stdout, "payload") {
		t.Fatalf("el comando no debió ejecutarse: stdout=%q", res.Stdout)
	}
}
