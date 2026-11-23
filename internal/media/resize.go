package media

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
)

// MaxImageSide is the largest width or height an attached image may have
// before LoadFile downscales it for the model. Vision backends such as
// llama.cpp with an mmproj degrade sharply on very large images (image
// token count and VRAM grow with pixel count), and hosted APIs commonly
// downscale to a similar bound anyway.
const MaxImageSide = 2048

// Downscale reduces a JPEG or PNG image whose largest side exceeds
// MaxImageSide so that side becomes MaxImageSide, preserving the aspect
// ratio. It returns the re-encoded bytes plus the original and new
// dimensions. ok is false when no reduction applies: the image is small
// enough, the format is not resizable with the stdlib (GIF and WebP pass
// through untouched), or the data does not decode.
func Downscale(data []byte, mime string) (out []byte, origW, origH, newW, newH int, ok bool) {
	var src image.Image
	var err error
	switch mime {
	case "image/jpeg":
		src, err = jpeg.Decode(bytes.NewReader(data))
	case "image/png":
		src, err = png.Decode(bytes.NewReader(data))
	default:
		return nil, 0, 0, 0, 0, false
	}
	if err != nil {
		return nil, 0, 0, 0, 0, false
	}
	b := src.Bounds()
	origW, origH = b.Dx(), b.Dy()
	longest := origW
	if origH > longest {
		longest = origH
	}
	if longest <= MaxImageSide || longest == 0 {
		return nil, 0, 0, 0, 0, false
	}
	scale := float64(MaxImageSide) / float64(longest)
	newW = int(float64(origW)*scale + 0.5)
	newH = int(float64(origH)*scale + 0.5)
	if newW < 1 {
		newW = 1
	}
	if newH < 1 {
		newH = 1
	}
	dst := scaleBilinear(src, newW, newH)
	var buf bytes.Buffer
	switch mime {
	case "image/jpeg":
		err = jpeg.Encode(&buf, dst, &jpeg.Options{Quality: 85})
	case "image/png":
		err = png.Encode(&buf, dst)
	}
	if err != nil {
		return nil, 0, 0, 0, 0, false
	}
	return buf.Bytes(), origW, origH, newW, newH, true
}

// scaleBilinear resamples src to w×h with bilinear interpolation. The
// stdlib has no scaler and this package stays dependency-free;
// attachments are at most a few megapixels, so a straightforward
// implementation is fast enough.
func scaleBilinear(src image.Image, w, h int) *image.RGBA {
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	flat := image.NewRGBA(image.Rect(0, 0, sw, sh))
	draw.Draw(flat, flat.Bounds(), src, sb.Min, draw.Src)
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		fy := (float64(y)+0.5)*float64(sh)/float64(h) - 0.5
		y0 := int(fy)
		if fy < 0 {
			y0, fy = 0, 0
		}
		if y0 > sh-1 {
			y0 = sh - 1
		}
		y1 := y0 + 1
		if y1 > sh-1 {
			y1 = sh - 1
		}
		ty := fy - float64(y0)
		if ty < 0 {
			ty = 0
		}
		if ty > 1 {
			ty = 1
		}
		for x := 0; x < w; x++ {
			fx := (float64(x)+0.5)*float64(sw)/float64(w) - 0.5
			x0 := int(fx)
			if fx < 0 {
				x0, fx = 0, 0
			}
			if x0 > sw-1 {
				x0 = sw - 1
			}
			x1 := x0 + 1
			if x1 > sw-1 {
				x1 = sw - 1
			}
			tx := fx - float64(x0)
			if tx < 0 {
				tx = 0
			}
			if tx > 1 {
				tx = 1
			}
			dst.SetRGBA(x, y, mixRGBA(
				flat.RGBAAt(x0, y0), flat.RGBAAt(x1, y0),
				flat.RGBAAt(x0, y1), flat.RGBAAt(x1, y1), tx, ty))
		}
	}
	return dst
}

func mixRGBA(c00, c10, c01, c11 color.RGBA, tx, ty float64) color.RGBA {
	lerp := func(a, b, c, d uint8) uint8 {
		top := float64(a)*(1-tx) + float64(b)*tx
		bot := float64(c)*(1-tx) + float64(d)*tx
		return uint8(top*(1-ty) + bot*ty + 0.5)
	}
	return color.RGBA{
		R: lerp(c00.R, c10.R, c01.R, c11.R),
		G: lerp(c00.G, c10.G, c01.G, c11.G),
		B: lerp(c00.B, c10.B, c01.B, c11.B),
		A: lerp(c00.A, c10.A, c01.A, c11.A),
	}
}
