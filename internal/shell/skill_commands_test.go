package shell

import (
	"context"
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

func TestSkillCommandNativeShimEndToEnd(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("la aserción de shims nativos usa sh; en Windows lo cubre el shim .cmd")
	}
	sk := skillFixture(t, "eco", map[string]string{
		"bin/saluda": "#!/bin/sh\necho \"nativo: $*\"\n",
	})
	reg := NewSkillRegistry([]skills.Skill{sk}, nil)
	res, err := Run(context.Background(), Request{
		Command: "saluda desde sh", Dir: t.TempDir(), Shell: "sh",
		SkillCommands: reg, ShimsDir: filepath.Join(t.TempDir(), "shims"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 0 || !strings.Contains(res.Stdout, "nativo: desde sh") {
		t.Fatalf("exit=%d stdout=%q stderr=%q", res.ExitCode, res.Stdout, res.Stderr)
	}
	if len(res.SkillUses) != 1 || res.SkillUses[0] != (SkillUse{Name: "saluda", Skill: "eco"}) {
		t.Fatalf("SkillUses=%+v (la procedencia debió llegar por el marcador)", res.SkillUses)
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
