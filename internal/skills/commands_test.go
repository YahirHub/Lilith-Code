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

func TestCleanupLegacyShims(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "shims")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"browser-ctl.cmd", "browser-ctl", "no-tocar.txt"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	manifest := `{"hash":"abc","files":["browser-ctl.cmd","browser-ctl"]}`
	if err := os.WriteFile(filepath.Join(dir, ".lilith-shims.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	CleanupLegacyShims(dir)
	for _, name := range []string{"browser-ctl.cmd", "browser-ctl", ".lilith-shims.json"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatalf("%s debió eliminarse", name)
		}
	}
	// Lo que no estaba en el manifiesto se respeta, y el directorio queda.
	if _, err := os.Stat(filepath.Join(dir, "no-tocar.txt")); err != nil {
		t.Fatalf("no-tocar.txt debió sobrevivir: %v", err)
	}
	// Sin manifiesto no se toca nada (directorio posiblemente del usuario).
	dir2 := filepath.Join(t.TempDir(), "shims")
	if err := os.MkdirAll(dir2, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir2, "ajeno"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	CleanupLegacyShims(dir2)
	if _, err := os.Stat(filepath.Join(dir2, "ajeno")); err != nil {
		t.Fatalf("sin manifiesto no debió tocarse nada: %v", err)
	}
	// Con sólo archivos del manifiesto, el directorio también desaparece.
	dir3 := filepath.Join(t.TempDir(), "shims")
	if err := os.MkdirAll(dir3, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir3, "viejo"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir3, ".lilith-shims.json"), []byte(`{"hash":"h","files":["viejo"]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	CleanupLegacyShims(dir3)
	if _, err := os.Stat(dir3); !os.IsNotExist(err) {
		t.Fatal("el directorio vacío debió eliminarse")
	}
}

// writeNestedSkill crea el layout de repositorio del usuario:
// <raíz>/<carpeta>/skill/SKILL.md con archivos extra repartidos entre la
// carpeta skill/ y la raíz (p. ej. bin/ en la raíz). Devuelve la Skill con
// BaseDir apuntando a la carpeta skill/.
func writeNestedSkill(t *testing.T, folder, name string, inSkill, inRoot map[string]string) Skill {
	t.Helper()
	root := filepath.Join(t.TempDir(), folder)
	skillDir := filepath.Join(root, "skill")
	write := func(base string, files map[string]string) {
		for rel, content := range files {
			full := filepath.Join(base, rel)
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(full, []byte(content), 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	write(skillDir, inSkill)
	write(root, inRoot)
	md := "---\nname: " + name + "\ndescription: Skill anidada " + name + "\n---\n# " + name + "\n"
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(md), 0o644); err != nil {
		t.Fatal(err)
	}
	return Skill{Name: name, Description: "Skill anidada", FilePath: filepath.Join(skillDir, "SKILL.md"), BaseDir: skillDir, Source: "user"}
}

func TestDiscoverCommandsBinInParentOfSkillDir(t *testing.T) {
	// El caso real del usuario: SKILL.md y scripts/ dentro de skill/,
	// el compilado en el bin/ de la carpeta padre. En Windows manda el
	// .exe aunque también exista el binario sin extensión.
	sk := writeNestedSkill(t, "browser-ctl-skill", "browser-ctl",
		map[string]string{"scripts/browserctl.ps1": "param()"},
		map[string]string{"bin/browser-ctl": "binario unix", "bin/browser-ctl.exe": "MZ"},
	)
	reg := BuildCommandRegistry([]Skill{sk}, CommandBuildOptions{
		GOOS: "windows", GOARCH: "amd64",
		LookPath: func(string) (string, bool) { return "", false },
	})
	cmd, ok := reg.Lookup("browser-ctl")
	if !ok {
		t.Fatalf("browser-ctl debió indexarse desde el bin/ padre; nombres=%v missing=%v", reg.Names, reg.Missing)
	}
	wantTarget := filepath.Join(filepath.Dir(sk.BaseDir), "bin", "browser-ctl.exe")
	if cmd.Target != wantTarget {
		t.Fatalf("target=%q, esperado %q (el .exe)", cmd.Target, wantTarget)
	}
	if cmd.SkillDir != filepath.Dir(sk.BaseDir) {
		t.Fatalf("skillDir=%q, esperado la carpeta padre %q", cmd.SkillDir, filepath.Dir(sk.BaseDir))
	}
	// El script de scripts/ se sigue indexando desde la base del SKILL.md.
	if _, ok := reg.Lookup("browserctl"); !ok {
		t.Fatalf("browserctl (scripts/) debió indexarse; nombres=%v", reg.Names)
	}
}

func TestDiscoverCommandsBaseBinWinsOverParent(t *testing.T) {
	sk := writeNestedSkill(t, "doble", "doble",
		map[string]string{"bin/toolx.exe": "de la base"},
		map[string]string{"bin/toolx.exe": "del padre"},
	)
	reg := BuildCommandRegistry([]Skill{sk}, CommandBuildOptions{
		GOOS: "windows", GOARCH: "amd64",
		LookPath: func(string) (string, bool) { return "", false },
	})
	cmd, ok := reg.Lookup("toolx")
	if !ok {
		t.Fatalf("toolx debió indexarse; nombres=%v", reg.Names)
	}
	if cmd.Target != filepath.Join(sk.BaseDir, "bin", "toolx.exe") {
		t.Fatalf("a igual nombre manda la carpeta del SKILL.md; target=%q", cmd.Target)
	}
}

// TestDiscoverCommandsVaultMark verifica la marca `vault: true` del
// frontmatter: llega al comando tanto si la declaración trae bin propio
// como si sólo anota el descubierto por convención, y no aparece sin ella.
func TestDiscoverCommandsVaultMark(t *testing.T) {
	fm := "---\nname: vm\ndescription: Con bóveda\ncommands:\n" +
		"  - name: conbin\n    bin: bin/conbin\n    vault: true\n" +
		"  - name: solonombre\n    description: \"Anotado\"\n    vault: true\n" +
		"  - name: sinmarca\n    bin: bin/sinmarca\n---\n# vm\n"
	sk := writeCommandSkill(t, "vm", fm, map[string]string{
		"bin/conbin":     "#!/bin/sh\necho conbin\n",
		"bin/solonombre": "#!/bin/sh\necho solo\n",
		"bin/sinmarca":   "#!/bin/sh\necho sin\n",
	})
	cmds, _ := DiscoverCommands(sk, "linux", "arm64")
	byName := map[string]Command{}
	for _, c := range cmds {
		byName[c.Name] = c
	}
	if c, ok := byName["conbin"]; !ok || !c.Vault {
		t.Fatalf("conbin=%+v ok=%v (debió quedar marcado vault)", c, ok)
	}
	if c, ok := byName["solonombre"]; !ok || !c.Vault {
		t.Fatalf("solonombre=%+v ok=%v (la anotación debió marcar vault)", c, ok)
	}
	if c, ok := byName["sinmarca"]; !ok || c.Vault {
		t.Fatalf("sinmarca=%+v ok=%v (no debió quedar marcado)", c, ok)
	}
}
