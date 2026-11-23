package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lilith/li/internal/media"
)

func TestPastedFilePaths(t *testing.T) {
	dir := t.TempDir()
	img := filepath.Join(dir, "shot.png")
	if err := os.WriteFile(img, []byte{0x89, 'P', 'N', 'G'}, 0o644); err != nil {
		t.Fatal(err)
	}
	txt := filepath.Join(dir, "notas.txt")
	if err := os.WriteFile(txt, []byte("hola"), 0o644); err != nil {
		t.Fatal(err)
	}

	if paths, ok := pastedFilePaths(img, dir); !ok || len(paths) != 1 {
		t.Fatalf("single dropped path not detected: %v %v", paths, ok)
	}
	if paths, ok := pastedFilePaths(img+"\n"+txt, dir); !ok || len(paths) != 2 {
		t.Fatalf("two dropped paths not detected: %v %v", paths, ok)
	}
	if _, ok := pastedFilePaths("file://"+img, dir); !ok {
		t.Fatal("file:// drop not detected")
	}
	if _, ok := pastedFilePaths("mira este archivo: "+img, dir); ok {
		t.Fatal("prose mentioning a path must keep pasting as text")
	}
	if _, ok := pastedFilePaths(filepath.Join(dir, "no-existe.png"), dir); ok {
		t.Fatal("nonexistent path must not attach")
	}
}

func TestAttachmentsBarPreview(t *testing.T) {
	m := &ChatModel{pendingAttachments: []media.Attachment{
		{Name: "shot.png", MimeType: "image/png", Size: 2048, Width: 800, Height: 600, Data: []byte{1}},
	}}
	bar := m.attachmentsBar()
	if !strings.Contains(bar, "shot.png") || !strings.Contains(bar, "800×600") {
		t.Fatalf("bar lacks preview info: %q", bar)
	}
}
