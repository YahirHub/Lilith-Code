package openai

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestMessageMarshalTextOnlyUnchanged(t *testing.T) {
	got, err := json.Marshal(Message{Role: "user", Content: "hola"})
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != `{"role":"user","content":"hola"}` {
		t.Fatalf("text-only wire shape changed: %s", got)
	}
}

func TestMessageMarshalWithImagePart(t *testing.T) {
	msg := Message{
		Role:    "user",
		Content: "¿qué ves?",
		Parts:   []ContentPart{ImagePart("image/png", []byte{1, 2, 3})},
	}
	got, err := json.Marshal(msg)
	if err != nil {
		t.Fatal(err)
	}
	var wire struct {
		Content []map[string]any `json:"content"`
	}
	if err := json.Unmarshal(got, &wire); err != nil {
		t.Fatal(err)
	}
	if len(wire.Content) != 2 {
		t.Fatalf("want text+image parts, got %s", got)
	}
	img, ok := wire.Content[1]["image_url"].(map[string]any)
	if !ok || !strings.HasPrefix(img["url"].(string), "data:image/png;base64,") {
		t.Fatalf("bad image part: %s", got)
	}
}

func TestCodexPayloadIncludesInputImage(t *testing.T) {
	payload, err := buildCodexPayload(Request{Messages: []Message{
		{Role: "user", Content: "mira", Parts: []ContentPart{ImagePart("image/jpeg", []byte{9})}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(payload), `"input_image"`) || !strings.Contains(string(payload), "data:image/jpeg;base64,") {
		t.Fatalf("codex payload lacks input_image: %s", payload)
	}
}

func TestCommandCodeEnvelopeIncludesImagePart(t *testing.T) {
	env := buildCommandCodeEnvelope(Request{Messages: []Message{
		{Role: "user", Content: "mira", Parts: []ContentPart{ImagePart("image/png", []byte{7})}},
	}})
	raw, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"media_type":"image/png"`) {
		t.Fatalf("commandcode envelope lacks image part: %s", raw)
	}
}
