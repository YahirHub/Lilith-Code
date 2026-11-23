package tui

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/lilith/li/internal/media"
	models "github.com/lilith/li/internal/models"
	"github.com/lilith/li/internal/providers/openai"
)

// Attachments in a terminal UI: there is no graphical drag & drop event.
// What reaches the app when a user "drops" a file onto a terminal is a
// bracketed paste containing the file path(s) (terminals and file managers
// do exactly this), and some terminals deliver plain path text. Lilith
// detects that paste shape and turns it into pending attachments shown in a
// bar above the input; Enter sends them with the message, mirroring how
// OpenCode attaches files the model can then see (for images, as real visual
// content when the active model supports vision).

// pastedFilePaths interprets pasted text as a list of file paths. It only
// succeeds when every non-empty line resolves to an existing regular file:
// prose that merely mentions a path keeps pasting as text.
func pastedFilePaths(pasted, root string) ([]string, bool) {
	lines := strings.Split(strings.TrimSpace(pasted), "\n")
	if len(lines) == 0 || len(lines) > 8 {
		return nil, false
	}
	paths := make([]string, 0, len(lines))
	for _, line := range lines {
		p := strings.TrimSpace(line)
		p = strings.Trim(p, "\"'`")
		if strings.HasPrefix(p, "file://") {
			if u, err := url.Parse(p); err == nil {
				if decoded, derr := url.PathUnescape(u.Path); derr == nil {
					p = decoded
				}
			}
		}
		if p == "" {
			return nil, false
		}
		if strings.HasPrefix(p, "~/") {
			if home, err := os.UserHomeDir(); err == nil {
				p = filepath.Join(home, p[2:])
			}
		}
		if !filepath.IsAbs(p) {
			p = filepath.Join(root, p)
		}
		info, err := os.Stat(p)
		if err != nil || info.IsDir() {
			return nil, false
		}
		paths = append(paths, p)
	}
	return paths, len(paths) > 0
}

// tryAttachPastedFiles converts a paste of file paths into pending
// attachments. It reports whether the paste was consumed as attachments.
func (m *ChatModel) tryAttachPastedFiles(pasted string) bool {
	root := m.project
	if root == "" {
		root, _ = os.Getwd()
	}
	paths, ok := pastedFilePaths(pasted, root)
	if !ok {
		return false
	}
	added := 0
	for _, p := range paths {
		att, err := media.LoadFile(p)
		if err != nil {
			continue
		}
		m.pendingAttachments = append(m.pendingAttachments, att)
		added++
	}
	return added > 0
}

// attachmentsBar renders the pending-attachments line shown above the input:
// one textual preview per attachment (name, type, size, image dimensions).
// A graphical thumbnail is not possible in a text terminal; this line is the
// faithful equivalent.
func (m *ChatModel) attachmentsBar() string {
	if len(m.pendingAttachments) == 0 {
		return ""
	}
	parts := make([]string, 0, len(m.pendingAttachments))
	for _, att := range m.pendingAttachments {
		parts = append(parts, "[adjunto] "+att.Preview())
	}
	return strings.Join(parts, "   ") + "   (Enter para enviar · Backspace con el input vacío quita el último)"
}

// activeModelSupportsVision reports whether the model that will receive the
// next turn accepts image input.
func (m *ChatModel) activeModelSupportsVision() bool {
	_, modelID := m.compactionSelection()
	return modelID != "" && models.SupportsVision(modelID)
}

// consumePendingAttachments folds the pending attachments into the outgoing
// user message: images become real visual content parts when the active
// model supports vision; otherwise (and for non-image files) the message
// gains an explicit textual reference so the model can still read the file
// with its tools. It returns a short summary for the visible transcript and
// whether a no-vision warning must be shown. Pending attachments are cleared.
func (m *ChatModel) consumePendingAttachments(msg *openai.Message) (summary string, warnNoVision bool) {
	if len(m.pendingAttachments) == 0 {
		return "", false
	}
	vision := m.activeModelSupportsVision()
	var notes []string
	var summaryParts []string
	for _, att := range m.pendingAttachments {
		summaryParts = append(summaryParts, "[adjunto] "+att.Preview())
		switch {
		case att.IsImage() && vision:
			msg.Parts = append(msg.Parts, openai.ImagePart(att.MimeType, att.Data))
			notes = append(notes, fmt.Sprintf("[imagen adjunta: %s (%s) — incluida como contenido visual]", att.Name, att.Path))
		case att.IsImage():
			warnNoVision = true
			notes = append(notes, fmt.Sprintf("[imagen adjunta: %s (%s) — el modelo activo no tiene acceso a visión, así que la imagen NO se incluyó como contenido visual; puedes leerla con extract_image_text (OCR) si necesitas su contenido]", att.Name, att.Path))
		default:
			notes = append(notes, fmt.Sprintf("[archivo adjunto: %s (%s, %s) — disponible en disco para leerlo con las herramientas de archivo]", att.Name, att.Path, att.MimeType))
		}
	}
	if len(notes) > 0 {
		if strings.TrimSpace(msg.Content) != "" {
			msg.Content += "\n\n"
		}
		msg.Content += strings.Join(notes, "\n")
	}
	m.pendingAttachments = nil
	return strings.Join(summaryParts, "   "), warnNoVision
}

// drainToolMedia delivers media produced by tools during the previous step
// (today: images loaded by read_files for a vision-capable model) as a user
// message with real visual content parts, right before the next provider
// request is built. User-role placement keeps the assistant/tool pairing of
// the previous step intact for every protocol.
func (m *ChatModel) drainToolMedia() {
	m.toolMediaMu.Lock()
	pending := m.toolMedia
	m.toolMedia = nil
	m.toolMediaMu.Unlock()
	if len(pending) == 0 {
		return
	}
	msg := openai.Message{Role: "user"}
	var notes []string
	for _, att := range pending {
		if !att.IsImage() {
			continue
		}
		msg.Parts = append(msg.Parts, openai.ImagePart(att.MimeType, att.Data))
		notes = append(notes, fmt.Sprintf("[imagen de %s — incluida como contenido visual para tu inspección]", att.Path))
	}
	if len(msg.Parts) == 0 {
		return
	}
	msg.Content = strings.Join(notes, "\n")
	m.appendHistory(msg)
}
