package media

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func encodeJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	c := color.RGBA{R: 120, G: 80, B: 40, A: 255}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestDownscaleLargeJPEG(t *testing.T) {
	data := encodeJPEG(t, 3024, 2016)
	out, ow, oh, nw, nh, ok := Downscale(data, "image/jpeg")
	if !ok {
		t.Fatal("Downscale(3024x2016 jpeg) ok = false, want true")
	}
	if ow != 3024 || oh != 2016 {
		t.Errorf("original = %dx%d, want 3024x2016", ow, oh)
	}
	if nw != MaxImageSide || nh != 1365 {
		t.Errorf("new = %dx%d, want %dx1365 (aspect preserved)", nw, nh, MaxImageSide)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(out))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Width != nw || cfg.Height != nh {
		t.Errorf("re-encoded image is %dx%d, want %dx%d", cfg.Width, cfg.Height, nw, nh)
	}
}

func TestDownscaleSmallImageUntouched(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 800, 600))
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, _, ok := Downscale(buf.Bytes(), "image/png"); ok {
		t.Error("Downscale(800x600 png) ok = true, want false (already small enough)")
	}
}

func TestDownscaleUnsupportedFormatPassesThrough(t *testing.T) {
	if _, _, _, _, _, ok := Downscale([]byte("GIF89a"), "image/gif"); ok {
		t.Error("Downscale(gif) ok = true, want false (format not resizable)")
	}
	if _, _, _, _, _, ok := Downscale([]byte("not an image"), "image/jpeg"); ok {
		t.Error("Downscale(garbage) ok = true, want false")
	}
}

func TestLoadFileDownscalesLargeImage(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "big.jpg")
	if err := os.WriteFile(p, encodeJPEG(t, 3000, 2000), 0o644); err != nil {
		t.Fatal(err)
	}
	att, err := LoadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if !att.Resized() {
		t.Fatalf("LoadFile(3000x2000) Resized() = false, want true (att=%+v)", att)
	}
	if att.OriginalWidth != 3000 || att.OriginalHeight != 2000 {
		t.Errorf("original = %dx%d, want 3000x2000", att.OriginalWidth, att.OriginalHeight)
	}
	if att.Width != MaxImageSide || att.Height != 1365 {
		t.Errorf("attached size = %dx%d, want %dx1365", att.Width, att.Height, MaxImageSide)
	}
	w, h := Dimensions(att.Data)
	if w != att.Width || h != att.Height {
		t.Errorf("attached bytes decode to %dx%d, want %dx%d", w, h, att.Width, att.Height)
	}
}

func TestLoadFileKeepsSmallImage(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "small.jpg")
	if err := os.WriteFile(p, encodeJPEG(t, 640, 480), 0o644); err != nil {
		t.Fatal(err)
	}
	att, err := LoadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if att.Resized() {
		t.Errorf("LoadFile(640x480) Resized() = true, want false (att=%+v)", att)
	}
	if att.Width != 640 || att.Height != 480 {
		t.Errorf("size = %dx%d, want 640x480", att.Width, att.Height)
	}
}
