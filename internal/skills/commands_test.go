package skills

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeCommandSkill crea una skill fixture en disco: SKILL.md con el
// frontmatter dado (o uno mínimo) y los archivos indicados (ruta relativa →
// contenido). Devuelve la Skill lista para DiscoverCommands.
func writeCommandSkill(t *testing.T, name, frontmatter string, files map[string]string) Skill {
	t.Helper()
	dir := filepath.Join(t.TempDir(), name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if frontmatter == "" {
		frontmatter = "---\nname: " + name + "\ndescription: Skill de prueba " + name + "\n---\n# " + name + "\n"
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(frontmatter), 0o644); err != nil {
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
	return Skill{Name: name, Description: "Skill de prueba", FilePath: filepath.Join(dir, "SKILL.md"), BaseDir: dir, Source: "user"}
}

func TestDiscoverCommandsConventionBin(t *testing.T) {
	sk := writeCommandSkill(t, "demo", "", map[string]string{
		"bin/echoer":   "#!/bin/sh\necho hola\n",
		"bin/notas.md": "no es un comando",
		"bin/libx.so":  "tampoco",
	})
	cmds, missing := DiscoverCommands(sk, "linux", "arm64")
	if len(missing) != 0 {
		t.Fatalf("missing=%v", missing)
	}
	if len(cmds) != 1 || cmds[0].Name != "echoer" || cmds[0].Via != "" {
		t.Fatalf("cmds=%+v", cmds)
	}
	if cmds[0].Target != filepath.Join(sk.BaseDir, "bin", "echoer") || cmds[0].SkillName != "demo" {
		t.Fatalf("cmd=%+v", cmds[0])
	}
}

func TestDiscoverCommandsWindowsExeAndMissing(t *testing.T) {
	sk := writeCommandSkill(t, "win", "", map[string]string{
		"bin/toolx.exe": "MZ",
		"bin/tooly":     "binario unix",
	})
	cmds, missing := DiscoverCommands(sk, "windows", "amd64")
	if len(cmds) != 1 || cmds[0].Name != "toolx" {
		t.Fatalf("cmds=%+v", cmds)
	}
	if len(missing) != 1 || missing[0].Name != "tooly" {
		t.Fatalf("missing=%+v", missing)
	}
	// Y al revés: en Linux el .exe es el que falta.
	cmds, missing = DiscoverCommands(sk, "linux", "arm64")
	if len(cmds) != 1 || cmds[0].Name != "tooly" {
		t.Fatalf("cmds linux=%+v", cmds)
	}
	if len(missing) != 1 || missing[0].Name != "toolx" {
		t.Fatalf("missing linux=%+v", missing)
	}
}

func TestDiscoverCommandsPlatformVariantWins(t *testing.T) {
	sk := writeCommandSkill(t, "vari", "", map[string]string{
		"bin/toolx":                   "#!/bin/sh\necho generico\n",
		"bin/linux-arm64/toolx":       "#!/bin/sh\necho variante\n",
		"bin/windows-amd64/toolx.exe": "MZ",
	})
	cmds, _ := DiscoverCommands(sk, "linux", "arm64")
	if len(cmds) != 1 {
		t.Fatalf("cmds=%+v", cmds)
	}
	want := filepath.Join(sk.BaseDir, "bin", "linux-arm64", "toolx")
	if cmds[0].Target != want {
		t.Fatalf("target=%q want %q", cmds[0].Target, want)
	}
}

func TestDiscoverCommandsFrontmatter(t *testing.T) {
	fm := "---\nname: fm\ndescription: Con frontmatter\ncommands:\n" +
		"  - name: browser-ctl\n    bin: bin/browser-ctl.exe\n    description: \"Controla el navegador\"\n" +
		"  - name: ayudante\n    run: \"python3 scripts/ayudante.py --modo rapido\"\n" +
		"  - name: solomac\n    bin: bin/solomac\n    os: darwin\n---\n# fm\n"
	sk := writeCommandSkill(t, "fm", fm, map[string]string{
		"bin/browser-ctl.exe": "MZ",
		"bin/browser-ctl":     "#!/bin/sh\necho unix\n",
		"scripts/ayudante.py": "print('hola')\n",
	})
	cmds, missing := DiscoverCommands(sk, "linux", "arm64")
	byName := map[string]Command{}
	for _, c := range cmds {
		byName[c.Name] = c
	}
	ctl, ok := byName["browser-ctl"]
	if !ok {
		t.Fatalf("cmds=%+v", cmds)
	}
	// En linux/amd64 la declaración apunta al .exe… no: la declaración manda y
	// su bin es el .exe; pero el archivo existe y Via queda "" — el estándar
	// espera que el autor declare la variante correcta por plataforma. Aquí
	// verificamos que la declaración (y su descripción) se aplicó.
	if ctl.Description != "Controla el navegador" {
		t.Fatalf("description=%q", ctl.Description)
	}
	ay, ok := byName["ayudante"]
	if !ok || len(ay.Run) != 4 || ay.Run[0] != "python3" || ay.Run[1] != filepath.Join(sk.BaseDir, "scripts", "ayudante.py") {
		t.Fatalf("ayudante=%+v", ay)
	}
	foundMissing := false
	for _, m := range missing {
		if m.Name == "solomac" {
			foundMissing = true
		}
	}
	if !foundMissing {
		t.Fatalf("missing=%+v (solomac debió quedar fuera por os: darwin)", missing)
	}
}

func TestDiscoverCommandsScripts(t *testing.T) {
	sk := writeCommandSkill(t, "scr", "", map[string]string{
		"scripts/saluda.py":  "print('hola')\n",
		"scripts/saluda.sh":  "echo hola\n",
		"scripts/saluda.ps1": "Write-Host hola\n",
	})
	cmds, missing := DiscoverCommands(sk, "linux", "arm64")
	byVia := map[string]string{}
	for _, c := range cmds {
		byVia[c.Name] = c.Via
	}
	// saluda.py y saluda.sh comparten nombre: gana el primero en orden de
	// extensión procesada (.py); lo importante es que exista un comando.
	if _, ok := byVia["saluda"]; !ok {
		t.Fatalf("cmds=%+v", cmds)
	}
	foundPS := false
	for _, m := range missing {
		if strings.Contains(m.Detail, "PowerShell") {
			foundPS = true
		}
	}
	if !foundPS {
		t.Fatalf("missing=%+v (el .ps1 debió reportarse en linux)", missing)
	}
	cmdsWin, _ := DiscoverCommands(sk, "windows", "amd64")
	foundWin := false
	for _, c := range cmdsWin {
		if c.Via == "powershell" {
			foundWin = true
		}
	}
	if !foundWin {
		t.Fatalf("cmdsWin=%+v (el .ps1 debió indexarse en windows)", cmdsWin)
	}
}

func TestBuildRegistryConflictsAndDisabled(t *testing.T) {
	grepSkill := writeCommandSkill(t, "aaa", "", map[string]string{"bin/grep": "#!/bin/sh\n"})
	toolSkill := writeCommandSkill(t, "bbb", "", map[string]string{"bin/toolx": "#!/bin/sh\n"})
	toolSkill2 := writeCommandSkill(t, "ccc", "", map[string]string{"bin/toolx": "#!/bin/sh\n", "bin/libre": "#!/bin/sh\n"})
	offSkill := writeCommandSkill(t, "ddd", "", map[string]string{"bin/apagado": "#!/bin/sh\n"})

	reg := BuildCommandRegistry([]Skill{grepSkill, toolSkill, toolSkill2, offSkill}, CommandBuildOptions{
		GOOS: "linux", GOARCH: "arm64",
		Reserved: map[string]string{"grep": "portable toolbox"},
		LookPath: func(name string) (string, bool) {
			if name == "libre" {
				return "/usr/bin/libre", true
			}
			return "", false
		},
		Disabled: func(name string) bool { return name == "ddd" },
	})
	if _, ok := reg.Lookup("grep"); ok {
		t.Fatal("grep no debió indexarse: gana la caja Go")
	}
	if _, ok := reg.Lookup("libre"); ok {
		t.Fatal("libre no debió indexarse: gana el PATH real")
	}
	cmd, ok := reg.Lookup("toolx")
	if !ok || cmd.SkillName != "bbb" {
		t.Fatalf("toolx=%+v ok=%v (debió ganar la primera skill)", cmd, ok)
	}
	if _, ok := reg.Lookup("apagado"); ok {
		t.Fatal("una skill deshabilitada no aporta comandos")
	}
	if got := reg.DisabledBySkill["ddd"]; len(got) != 1 || got[0] != "apagado" {
		t.Fatalf("DisabledBySkill=%v", reg.DisabledBySkill)
	}
	winners := map[string]string{}
	for _, c := range reg.Conflicts {
		winners[c.Name+":"+c.SkillName] = c.Winner
	}
	if winners["grep:aaa"] != "portable toolbox" || winners["toolx:ccc"] != "skill bbb" || winners["libre:ccc"] != "PATH" {
		t.Fatalf("conflicts=%+v", reg.Conflicts)
	}
}

func TestRegistryUnavailableReasonForOtherPlatform(t *testing.T) {
	sk := writeCommandSkill(t, "winonly", "", map[string]string{"bin/solo.exe": "MZ"})
	reg := BuildCommandRegistry([]Skill{sk}, CommandBuildOptions{GOOS: "linux", GOARCH: "arm64"})
	if _, ok := reg.Lookup("solo"); ok {
		t.Fatal("solo no debió indexarse en linux")
	}
	if reason := reg.UnavailableReason("solo"); !strings.Contains(reason, "winonly") {
		t.Fatalf("reason=%q", reason)
	}
}

func TestParseCommandDecls(t *testing.T) {
	content := "---\nname: x\ndescription: d\ncommands:\n  - name: uno\n    bin: bin/uno\n    cwd: skill\n  - name: dos\n    run: 'python3 scripts/dos.py'\nallowed-tools: shell\n---\ncuerpo\n"
	decls := parseCommandDecls(content)
	if len(decls) != 2 {
		t.Fatalf("decls=%+v", decls)
	}
	if decls[0].Name != "uno" || decls[0].Bin != "bin/uno" || decls[0].Cwd != "skill" {
		t.Fatalf("decl0=%+v", decls[0])
	}
	if decls[1].Name != "dos" || decls[1].Run != "python3 scripts/dos.py" {
		t.Fatalf("decl1=%+v", decls[1])
	}
}

func TestEnsureShimsGeneratesAndCleans(t *testing.T) {
	sk := writeCommandSkill(t, "shimskill", "", map[string]string{"bin/saluda": "#!/bin/sh\necho hola\n"})
	reg := BuildCommandRegistry([]Skill{sk}, CommandBuildOptions{
		GOOS: "linux", GOARCH: "arm64",
		LookPath: func(string) (string, bool) { return "", false },
	})
	dir := filepath.Join(t.TempDir(), "shims")
	if err := EnsureShims(dir, reg); err != nil {
		t.Fatal(err)
	}
	shimPath := filepath.Join(dir, "saluda")
	data, err := os.ReadFile(shimPath)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if !strings.Contains(text, "LILITH_SKILL_DIR") || !strings.Contains(text, sk.BaseDir) || !strings.Contains(text, "exec") {
		t.Fatalf("shim inesperado:\n%s", text)
	}
	if info, _ := os.Stat(shimPath); info == nil || info.Mode().Perm()&0o111 == 0 {
		t.Fatal("el shim debe ser ejecutable")
	}
	// Segunda pasada sin cambios: no debe fallar ni alterar el manifiesto.
	if err := EnsureShims(dir, reg); err != nil {
		t.Fatal(err)
	}
	// Registro vacío: el shim anterior se retira.
	empty := BuildCommandRegistry(nil, CommandBuildOptions{GOOS: "linux", GOARCH: "arm64"})
	if err := EnsureShims(dir, empty); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(shimPath); !os.IsNotExist(err) {
		t.Fatal("el shim debió eliminarse al vaciarse el registro")
	}
}

func TestDesiredShimsWindowsIncludesCmd(t *testing.T) {
	reg := &Registry{Commands: map[string]Command{
		"toolx": {Name: "toolx", SkillName: "demo", SkillDir: `C:\Users\x\.li\skills\demo`, Target: `C:\Users\x\.li\skills\demo\bin\toolx.exe`},
	}, Names: []string{"toolx"}}
	desired := desiredShims(reg, "windows")
	cmdContent, ok := desired["toolx.cmd"]
	if !ok {
		t.Fatalf("desired=%v", keysOf(desired))
	}
	if !strings.Contains(cmdContent, "toolx.exe") || !strings.Contains(cmdContent, "%*") || !strings.Contains(cmdContent, "LILITH_SKILL_DIR") {
		t.Fatalf("cmd shim inesperado:\n%s", cmdContent)
	}
	if _, ok := desired["toolx"]; !ok {
		t.Fatal("en Windows también debe existir el shim sh para Git Bash")
	}
}

func keysOf(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
