package providers

import (
	"os"
	"path/filepath"
	"testing"

	modelcat "github.com/lilith/li/internal/models"
)

// TestLoadPublishesVisionFlag covers the manual per-model vision switch:
// a model entry with "vision": true in providers.json must make
// models.SupportsVision true for its id even when no catalog knows it
// (a GGUF served by llama.cpp with an mmproj), and a config without the
// flag must leave it false.
func TestLoadPublishesVisionFlag(t *testing.T) {
	defer modelcat.SetVisionOverrides(nil)
	const modelID = "/models/Qwen3.8-27B-Uncensored-IQ4_XS.gguf"

	write := func(t *testing.T, model string) string {
		t.Helper()
		dir := t.TempDir()
		data := `{"version":1,"activeProviderId":"llama-cpp-modal","activeModelId":"` + modelID +
			`","providers":[{"id":"llama-cpp-modal","name":"llama.cpp-modal","baseUrl":"http://127.0.0.1:8080/v1","auth":"none","models":[` + model + `]}]}`
		if err := os.WriteFile(filepath.Join(dir, FileName), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		return dir
	}

	dir := write(t, `{"id":"`+modelID+`","maxContextTokens":128000,"vision":true}`)
	if _, err := Load(dir); err != nil {
		t.Fatal(err)
	}
	if !modelcat.SupportsVision(modelID) {
		t.Errorf("SupportsVision(%q) = false after Load with vision:true, want true", modelID)
	}

	dir = write(t, `{"id":"`+modelID+`","maxContextTokens":128000}`)
	if _, err := Load(dir); err != nil {
		t.Fatal(err)
	}
	if modelcat.SupportsVision(modelID) {
		t.Errorf("SupportsVision(%q) = true after Load without the flag, want false", modelID)
	}
}
