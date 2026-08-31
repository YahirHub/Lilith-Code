package logx

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRecordErrorStoresOnlyJSONStructure(t *testing.T) {
	dir := t.TempDir()
	secretContent := "<html>super-private-body</html>"
	path, err := RecordError(dir, ErrorReport{
		Component: "provider.commandcode",
		Operation: "stream",
		Err:       errors.New(`HTTP 400: {"error":{"message":"private api body"}}`),
		Metadata: map[string]any{
			"provider_id": "commandcode",
			"model":       "xiaomi/mimo-v2.5-pro",
		},
		RawJSON: map[string][]byte{
			"arguments": []byte(`{"path":"C:/Users/Admin/Desktop/asd/index.html","content":"` + secretContent + `"}`),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(path) != filepath.Join(dir, ErrorsDirName) {
		t.Fatalf("path = %q", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, forbidden := range []string{"private api body", secretContent, "C:/Users/Admin/Desktop/asd/index.html"} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("diagnostic leaked %q:\n%s", forbidden, text)
		}
	}
	if !strings.Contains(text, `"path"`) || !strings.Contains(text, `"content"`) || !strings.Contains(text, `contenido JSON omitido`) {
		t.Fatalf("missing structural data:\n%s", text)
	}
	var report persistedErrorReport
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	if !report.JSON["arguments"].Valid {
		t.Fatalf("inspection = %#v", report.JSON["arguments"])
	}
}

func TestInspectJSONReportsIncompleteObjectWithoutValues(t *testing.T) {
	raw := []byte(`{"path":"C:/secret/file.txt","content":"private body`)
	got := InspectJSON(raw)
	if got.Valid || got.Partial == nil {
		t.Fatalf("inspection = %#v", got)
	}
	joined := strings.Join(got.Partial.Keys, ",")
	if !strings.Contains(joined, "path") || !strings.Contains(joined, "content") {
		t.Fatalf("keys = %#v", got.Partial.Keys)
	}
	if !got.Partial.InString || got.Partial.OpenObjects != 1 {
		t.Fatalf("partial = %#v", got.Partial)
	}
	encoded, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "secret") || strings.Contains(string(encoded), "private body") {
		t.Fatalf("partial inspection leaked values: %s", encoded)
	}
}

func TestReportedErrorMarkerSurvivesWrapping(t *testing.T) {
	base := errors.New("boom")
	marked := MarkReported(base)
	if !IsReported(marked) {
		t.Fatal("marked error not detected")
	}
	wrapped := errors.New(marked.Error())
	if IsReported(wrapped) {
		t.Fatal("string copy should not inherit marker")
	}
}
