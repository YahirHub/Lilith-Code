package tools

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lilith/li/internal/logx"
)

func TestRecordToolDiagnosticOmitsArgumentValues(t *testing.T) {
	dir := t.TempDir()
	args := map[string]any{
		"path":    "C:/Users/Admin/Desktop/asd/index.html",
		"content": "private generated page",
	}
	recordToolDiagnostic("write_file", args, Env{ConfigDir: dir}, "", errors.New("empty path"))
	entries, err := os.ReadDir(filepath.Join(dir, logx.ErrorsDirName))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("logs = %d, want 1", len(entries))
	}
	data, err := os.ReadFile(filepath.Join(dir, logx.ErrorsDirName, entries[0].Name()))
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, forbidden := range []string{"C:/Users/Admin/Desktop/asd/index.html", "private generated page"} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("diagnostic leaked argument value %q:\n%s", forbidden, text)
		}
	}
	if !strings.Contains(text, `"path"`) || !strings.Contains(text, `"content"`) || !strings.Contains(text, "empty path") {
		t.Fatalf("missing diagnostic structure:\n%s", text)
	}
}

func TestTerminalFailureSummary(t *testing.T) {
	code, timedOut, failed := terminalFailureSummary("shell: powershell\nexit_code: 7\nstderr:\nprivate\n")
	if code != 7 || timedOut || !failed {
		t.Fatalf("code=%d timedOut=%v failed=%v", code, timedOut, failed)
	}
	code, timedOut, failed = terminalFailureSummary("shell: bash\nexit_code: 0\ntimeout: yes\n")
	if code != 0 || !timedOut || !failed {
		t.Fatalf("timeout code=%d timedOut=%v failed=%v", code, timedOut, failed)
	}
}

func TestRecordArgumentDecodeErrorKeepsOnlyPartialJSONStructure(t *testing.T) {
	dir := t.TempDir()
	raw := `{"path":"C:/Users/Admin/Desktop/asd/index.html","content":"private generated page`
	RecordArgumentDecodeError(dir, "write_file", raw, errors.New("unexpected end of JSON input"))
	entries, err := os.ReadDir(filepath.Join(dir, logx.ErrorsDirName))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("logs = %d, want 1", len(entries))
	}
	data, err := os.ReadFile(filepath.Join(dir, logx.ErrorsDirName, entries[0].Name()))
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, forbidden := range []string{"C:/Users/Admin/Desktop/asd/index.html", "private generated page"} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("diagnostic leaked malformed argument value %q:\n%s", forbidden, text)
		}
	}
	for _, want := range []string{`"path"`, `"content"`, `"in_string": true`} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing partial JSON detail %q:\n%s", want, text)
		}
	}
}
