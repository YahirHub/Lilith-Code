// Package media describes file attachments (images and other files) that can
// travel with a chat message: pasted/dragged paths in the TUI, images returned
// by read tools, and the multimodal content parts built from them.
//
// It is deliberately dependency-free (stdlib only) so tools, the TUI and the
// provider layer can all share the same attachment representation.
package media

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// MaxImageBytes mirrors OpenCode's media ingest cap for the read tool
// (MAX_MEDIA_INGEST_BYTES = 20 MiB). Larger images stay reference-only.
const MaxImageBytes = 20 << 20

// Attachment is one file bound to a message. Data is populated only for
// images within MaxImageBytes; other files are reference-only (the model is
// told the path and can read the file with its normal tools).
type Attachment struct {
	Path     string
	Name     string
	MimeType string
	Data     []byte
	Size     int64
	Width    int
	Height   int
	// OriginalWidth/OriginalHeight are set only when LoadFile downscaled
	// the image (see Downscale): they record the size the file had before
	// reduction, while Width/Height describe the bytes in Data.
	OriginalWidth  int
	OriginalHeight int
}

// Resized reports whether the attachment's image bytes were downscaled
// from a larger original (whose size is in OriginalWidth/OriginalHeight).
func (a Attachment) Resized() bool {
	return a.OriginalWidth > 0 && a.OriginalHeight > 0
}

// IsImage reports whether the attachment carries inline image bytes.
func (a Attachment) IsImage() bool {
	return IsImageMime(a.MimeType) && len(a.Data) > 0
}

// IsImageMime reports whether mime is one of the image types providers accept
// as visual input (the same set OpenCode's read tool treats as media).
func IsImageMime(mime string) bool {
	switch mime {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return true
	}
	return false
}

// MimeFor sniffs the content type from magic bytes, falling back to the file
// extension. Only the provider-accepted media types are returned precisely;
// anything else degrades to a generic type by extension.
func MimeFor(path string, data []byte) string {
	switch {
	case len(data) >= 8 && data[0] == 0x89 && data[1] == 'P' && data[2] == 'N' && data[3] == 'G':
		return "image/png"
	case len(data) >= 3 && data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF:
		return "image/jpeg"
	case len(data) >= 6 && (string(data[:6]) == "GIF87a" || string(data[:6]) == "GIF89a"):
		return "image/gif"
	case len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP":
		return "image/webp"
	case len(data) >= 5 && string(data[:5]) == "%PDF-":
		return "application/pdf"
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".pdf":
		return "application/pdf"
	case ".txt", ".md", ".markdown":
		return "text/plain"
	case ".json":
		return "application/json"
	default:
		return "application/octet-stream"
	}
}

// LoadFile reads path and builds an Attachment. Images up to MaxImageBytes are
// loaded inline with their pixel dimensions; everything else is reference-only
// (metadata only), so attaching a huge file never balloons memory.
func LoadFile(path string) (Attachment, error) {
	info, err := os.Stat(path)
	if err != nil {
		return Attachment{}, err
	}
	if info.IsDir() {
		return Attachment{}, fmt.Errorf("%s is a directory", path)
	}
	a := Attachment{Path: path, Name: filepath.Base(path), Size: info.Size()}
	// Sniff with a small prefix first so non-images are never fully read.
	head, err := readPrefix(path, 512)
	if err != nil {
		return Attachment{}, err
	}
	a.MimeType = MimeFor(path, head)
	if IsImageMime(a.MimeType) && info.Size() <= MaxImageBytes {
		data, err := os.ReadFile(path)
		if err != nil {
			return Attachment{}, err
		}
		a.Data = data
		a.Width, a.Height = Dimensions(data)
		if out, ow, oh, nw, nh, ok := Downscale(data, a.MimeType); ok {
			a.Data = out
			a.OriginalWidth, a.OriginalHeight = ow, oh
			a.Width, a.Height = nw, nh
		}
	}
	return a, nil
}

func readPrefix(path string, n int) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	buf := make([]byte, n)
	m, err := f.Read(buf)
	if err != nil && m == 0 {
		return nil, err
	}
	return buf[:m], nil
}

// Dimensions extracts pixel dimensions from PNG, JPEG, GIF or WebP headers.
// It returns 0,0 for unknown or truncated data instead of failing: dimensions
// are a preview nicety, never a reason to reject an attachment.
func Dimensions(data []byte) (int, int) {
	switch {
	case len(data) >= 24 && data[0] == 0x89 && data[1] == 'P' && data[2] == 'N' && data[3] == 'G':
		w := int(data[16])<<24 | int(data[17])<<16 | int(data[18])<<8 | int(data[19])
		h := int(data[20])<<24 | int(data[21])<<16 | int(data[22])<<8 | int(data[23])
		return w, h
	case len(data) >= 10 && (string(data[:6]) == "GIF87a" || string(data[:6]) == "GIF89a"):
		return int(data[6]) | int(data[7])<<8, int(data[8]) | int(data[9])<<8
	case len(data) >= 3 && data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF:
		return jpegDimensions(data)
	case len(data) >= 30 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP":
		return webpDimensions(data)
	}
	return 0, 0
}

func jpegDimensions(data []byte) (int, int) {
	i := 2
	for i+9 < len(data) {
		if data[i] != 0xFF {
			i++
			continue
		}
		marker := data[i+1]
		if marker == 0xD8 || marker == 0x01 || (marker >= 0xD0 && marker <= 0xD7) {
			i += 2
			continue
		}
		length := int(data[i+2])<<8 | int(data[i+3])
		if length < 2 {
			return 0, 0
		}
		// SOF0..SOF15 except DHT(0xC4), JPG(0xC8), DAC(0xCC).
		if marker >= 0xC0 && marker <= 0xCF && marker != 0xC4 && marker != 0xC8 && marker != 0xCC {
			if i+9 <= len(data) {
				h := int(data[i+5])<<8 | int(data[i+6])
				w := int(data[i+7])<<8 | int(data[i+8])
				return w, h
			}
			return 0, 0
		}
		i += 2 + length
	}
	return 0, 0
}

func webpDimensions(data []byte) (int, int) {
	switch string(data[12:16]) {
	case "VP8 ":
		if len(data) >= 30 {
			w := int(data[26]) | int(data[27]&0x3F)<<8
			h := int(data[28]) | int(data[29]&0x3F)<<8
			return w, h
		}
	case "VP8L":
		if len(data) >= 25 {
			b0, b1, b2, b3 := int(data[21]), int(data[22]), int(data[23]), int(data[24])
			w := 1 + b0 + ((b1 & 0x3F) << 8)
			h := 1 + ((b1 >> 6) | (b2 << 2) | ((b3 & 0x0F) << 10))
			return w, h
		}
	case "VP8X":
		if len(data) >= 30 {
			w := 1 + int(data[24]) | int(data[25])<<8 | int(data[26])<<16
			h := 1 + int(data[27]) | int(data[28])<<8 | int(data[29])<<16
			return w, h
		}
	}
	return 0, 0
}

// HumanSize formats a byte count compactly for previews and notices.
func HumanSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	value := float64(n)
	for _, suffix := range []string{"KiB", "MiB", "GiB"} {
		value /= unit
		if value < unit {
			return fmt.Sprintf("%.1f %s", value, suffix)
		}
	}
	return fmt.Sprintf("%.1f GiB", value)
}

// Preview renders the one-line textual preview shown above the chat input for
// a pending attachment: name, type, size and, for images, pixel dimensions.
// A real graphical thumbnail is not possible in a text terminal; this line is
// the faithful equivalent (see RESUMEN-FASE2.md, frente D).
func (a Attachment) Preview() string {
	var b strings.Builder
	b.WriteString(a.Name)
	b.WriteString(" · ")
	b.WriteString(a.MimeType)
	b.WriteString(" · ")
	b.WriteString(HumanSize(a.Size))
	if a.Width > 0 && a.Height > 0 {
		fmt.Fprintf(&b, " · %d×%d", a.Width, a.Height)
	}
	return b.String()
}
