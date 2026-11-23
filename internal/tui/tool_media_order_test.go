package tui

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/lilith/li/internal/media"
	"github.com/lilith/li/internal/providers/openai"
)

// Regresion del bug de vision: la imagen que read adjunta via AttachMedia
// debe entrar al historial DESPUES del mensaje tool de su resultado, como
// mensaje user, y debe hacerlo aunque el batch no haya materializado
// herramientas nuevas. Antes el drain corria dentro de
// `if len(v.materialized) > 0` y ANTES de appendHistory(results): la imagen
// quedaba entre el assistant tool_call y su tool result, rompiendo el
// emparejamiento tool_call/tool que Chat Completions y la plantilla de
// llama.cpp esperan, y el modelo alucinaba la descripcion porque en la
// practica nunca veia la imagen.
func TestToolMediaImageLandsAfterToolResult(t *testing.T) {
	m := newInputTestChat(t)
	if err := m.beginTurn(); err != nil {
		t.Fatalf("beginTurn: %v", err)
	}
	turnID := m.activeTurnID

	call := makeToolCall("read", `{"path":"IMG_4863.JPG"}`)
	m.appendHistory(
		openai.Message{Role: "user", Content: "mira la foto IMG_4863.JPG y dime que ves"},
		openai.Message{Role: "assistant", ToolCalls: []openai.ToolCall{call}},
	)
	// Lo que hace la tool read con VisionCapable: acumula el media via
	// env.AttachMedia (el mismo slice que consume drainToolMedia).
	m.toolMedia = append(m.toolMedia, media.Attachment{
		Path: "IMG_4863.JPG", Name: "IMG_4863.JPG",
		MimeType: "image/jpeg", Data: []byte{0xFF, 0xD8, 0xFF, 0xE0},
	})

	// materialized vacio a proposito: el drain no puede depender de que el
	// batch haya materializado herramientas nuevas.
	_, _ = m.Update(toolResultsMsg{
		turnID: turnID,
		calls:  []openai.ToolCall{call},
		results: []openai.Message{{
			Role: "tool", ToolCallID: call.ID, Name: "read",
			Content: "[image jpeg, 4 bytes \u2014 attached as visual content: the model receives the image itself and can inspect it directly]",
		}},
	})

	if len(m.toolMedia) != 0 {
		t.Fatalf("toolMedia debio quedar drenado, quedan %d", len(m.toolMedia))
	}
	toolIdx := -1
	for i, msg := range m.history {
		if msg.Role == "tool" && msg.ToolCallID == call.ID {
			toolIdx = i
		}
	}
	if toolIdx < 0 {
		t.Fatalf("el tool result no entro al historial: %+v", m.history)
	}
	if toolIdx+1 >= len(m.history) {
		t.Fatalf("no hay mensaje tras el tool result; la imagen no entro al historial: %+v", m.history)
	}
	imgMsg := m.history[toolIdx+1]
	if imgMsg.Role != "user" {
		t.Fatalf("la imagen debe viajar en un mensaje user tras el tool result, rol=%q", imgMsg.Role)
	}
	hasImage := false
	for _, p := range imgMsg.Parts {
		if p.Type == "image" && p.ImageData != "" {
			hasImage = true
		}
	}
	if !hasImage {
		t.Fatalf("el mensaje user posterior al tool result no trae la parte de imagen: %+v", imgMsg)
	}

	// El payload serializado respeta el mismo orden: el image_url va despues
	// del tool result, nunca dentro del mensaje tool.
	raw, err := json.Marshal(m.history)
	if err != nil {
		t.Fatalf("marshal history: %v", err)
	}
	toolPos := strings.LastIndex(string(raw), `"tool_call_id"`)
	imgPos := strings.Index(string(raw), `"image_url"`)
	if imgPos < 0 {
		t.Fatal("el payload no contiene image_url")
	}
	if toolPos < 0 || imgPos < toolPos {
		t.Fatalf("orden del payload roto: tool_call_id@%d image_url@%d", toolPos, imgPos)
	}
}
