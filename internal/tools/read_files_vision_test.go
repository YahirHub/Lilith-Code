package tools

import (
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lilith/li/internal/media"
)

func writeTestPNG(t *testing.T, dir string) string {
	t.Helper()
	data := make([]byte, 33)
	copy(data, []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A})
	binary.BigEndian.PutUint32(data[16:20], 10)
	binary.BigEndian.PutUint32(data[20:24], 10)
	p := filepath.Join(dir, "shot.png")
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestReadFilesAttachesImageForVisionModel(t *testing.T) {
	dir := t.TempDir()
	writeTestPNG(t, dir)
	var attached []media.Attachment
	env := Env{
		Root:          dir,
		ModelID:       "gpt-5.5",
		VisionCapable: true,
		AttachMedia:   func(a media.Attachment) { attached = append(attached, a) },
	}
	out, err := Execute(context.Background(), "read_files", map[string]any{"paths": []any{"shot.png"}}, env)
	if err != nil {
		t.Fatal(err)
	}
	if len(attached) != 1 || !attached[0].IsImage() {
		t.Fatalf("expected one image attachment, got %v (out=%q)", attached, out)
	}
	if !strings.Contains(out, "attached as visual content") {
		t.Fatalf("unexpected output: %q", out)
	}
}

func TestReadFilesMarksNoVisionAccess(t *testing.T) {
	dir := t.TempDir()
	writeTestPNG(t, dir)
	env := Env{Root: dir, ModelID: "deepseek-v4-pro", VisionCapable: false}
	out, err := Execute(context.Background(), "read_files", map[string]any{"paths": []any{"shot.png"}}, env)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "no vision access") || !strings.Contains(out, "deepseek-v4-pro") {
		t.Fatalf("output must explicitly mark missing vision access: %q", out)
	}
}
