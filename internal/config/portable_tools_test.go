package config

import (
	"reflect"
	"testing"
)

func TestPortableToolPreferencesDefaultEnabledAndNormalizeDisabledNames(t *testing.T) {
	t.Parallel()
	settings := Defaults()
	if !IsPortableToolEnabled(settings, "jq") {
		t.Fatal("portable tools must be enabled unless explicitly disabled")
	}
	SetPortableToolEnabled(&settings, " JQ ", false)
	if IsPortableToolEnabled(settings, "jq") {
		t.Fatal("jq must be disabled after SetPortableToolEnabled(false)")
	}
	if !reflect.DeepEqual(settings.DisabledPortableTools, []string{"jq"}) {
		t.Fatalf("disabled portable tools = %v, want [jq]", settings.DisabledPortableTools)
	}
	SetPortableToolEnabled(&settings, "jq", true)
	if !IsPortableToolEnabled(settings, "jq") {
		t.Fatal("jq must be enabled again after SetPortableToolEnabled(true)")
	}
	if len(settings.DisabledPortableTools) != 0 {
		t.Fatalf("disabled portable tools must be empty, got %v", settings.DisabledPortableTools)
	}
}

func TestPortableToolPreferencesPersistThroughSettingsFile(t *testing.T) {
	dir := t.TempDir()
	settings := Defaults()
	SetPortableToolEnabled(&settings, "curl", false)
	SetPortableToolEnabled(&settings, "sed", false)
	if err := Save(dir, settings); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if IsPortableToolEnabled(loaded, "curl") || IsPortableToolEnabled(loaded, "sed") {
		t.Fatal("disabled portable tools were not persisted")
	}
	if !IsPortableToolEnabled(loaded, "awk") {
		t.Fatal("awk must stay enabled")
	}
	if !reflect.DeepEqual(loaded.DisabledPortableTools, []string{"curl", "sed"}) {
		t.Fatalf("persisted disabled portable tools = %v", loaded.DisabledPortableTools)
	}
}
