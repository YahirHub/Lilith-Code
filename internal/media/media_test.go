package media

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func pngBytes(w, h int) []byte {
	data := make([]byte, 33)
	copy(data, []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A})
	binary.BigEndian.PutUint32(data[16:20], uint32(w))
	binary.BigEndian.PutUint32(data[20:24], uint32(h))
	return data
}

func TestDimensionsPNG(t *testing.T) {
	w, h := Dimensions(pngBytes(800, 600))
	if w != 800 || h != 600 {
		t.Fatalf("got %dx%d, want 800x600", w, h)
	}
}

func TestDimensionsGIF(t *testing.T) {
	data := append([]byte("GIF89a"), 0x40, 0x01, 0xC8, 0x00)
	w, h := Dimensions(data)
	if w != 320 || h != 200 {
		t.Fatalf("got %dx%d, want 320x200", w, h)
	}
}

func TestMimeForSniffing(t *testing.T) {
	if got := MimeFor("foto.bin", pngBytes(1, 1)); got != "image/png" {
		t.Fatalf("got %q", got)
	}
	if got := MimeFor("doc.pdf", []byte("%PDF-1.7")); got != "application/pdf" {
		t.Fatalf("got %q", got)
	}
	if got := MimeFor("notas.md", []byte("# hola")); got != "text/plain" {
		t.Fatalf("got %q", got)
	}
}

func TestLoadFileImageAndReference(t *testing.T) {
	dir := t.TempDir()
	img := filepath.Join(dir, "shot.png")
	if err := os.WriteFile(img, pngBytes(64, 48), 0o644); err != nil {
		t.Fatal(err)
	}
	a, err := LoadFile(img)
	if err != nil {
		t.Fatal(err)
	}
	if !a.IsImage() || a.Width != 64 || a.Height != 48 {
		t.Fatalf("unexpected attachment: %+v", a)
	}
	if a.Preview() == "" {
		t.Fatal("empty preview")
	}

	txt := filepath.Join(dir, "notas.txt")
	if err := os.WriteFile(txt, []byte("hola"), 0o644); err != nil {
		t.Fatal(err)
	}
	b, err := LoadFile(txt)
	if err != nil {
		t.Fatal(err)
	}
	if b.IsImage() || len(b.Data) != 0 || b.Size != 4 {
		t.Fatalf("text file must be reference-only: %+v", b)
	}
}
