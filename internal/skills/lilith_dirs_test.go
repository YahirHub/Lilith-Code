package skills

import (
	"os"
	"path/filepath"
	"testing"
)

func writeSkill(t *testing.T, dir, name, desc string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	content := "---\nname: " + name + "\ndescription: " + desc + "\n---\n\n# " + name + "\n"
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Las skills se descubren solo en las ubicaciones propias de Lilith
// (.li del proyecto y la carpeta de configuración de li). Las rutas de
// OpenCode (.opencode/ del proyecto, ~/.config/opencode) NO se escanean:
// la config de Lilith vive en la carpeta de li.
func TestDefaultLoadOptionsUsesOnlyLilithSkillDirs(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	configDir := filepath.Join(home, ".li")
	project := filepath.Join(home, "proj")
	writeSkill(t, filepath.Join(project, ".opencode", "skills", "oc-proj"), "oc-proj", "skill en ruta de OpenCode")
	writeSkill(t, filepath.Join(project, ".opencode", "skill", "oc-singular"), "oc-singular", "skill en ruta de OpenCode")
	writeSkill(t, filepath.Join(home, ".config", "opencode", "skills", "oc-global"), "oc-global", "skill global de OpenCode")
	writeSkill(t, filepath.Join(project, ".li", "skills", "li-proj"), "li-proj", "skill de proyecto de Lilith")
	writeSkill(t, filepath.Join(configDir, "skills", "li-user"), "li-user", "skill de usuario de Lilith")

	found := map[string]bool{}
	for _, sk := range Load(DefaultLoadOptions(configDir, project)) {
		found[sk.Name] = true
	}
	if found["oc-proj"] || found["oc-singular"] || found["oc-global"] {
		t.Error("las rutas de OpenCode no deben descubrirse")
	}
	if !found["li-proj"] {
		t.Error(".li/skills del proyecto no descubierta")
	}
	if !found["li-user"] {
		t.Error("skills de la carpeta de configuración de li no descubiertas")
	}
}
