package client

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ThowiLabs/modelkit"
)

func visionRequest() modelkit.Request {
	return modelkit.Request{Model: "m", Messages: []modelkit.Message{
		{Role: modelkit.RoleUser, Content: "¿qué ves?", Parts: []modelkit.Part{modelkit.ImagePart("image/png", []byte{1, 2, 3})}},
	}}
}

func TestOpenAIChatImagePartWire(t *testing.T) {
	d := NewOpenAIChat(Config{})
	body := d.buildBody(visionRequest())
	raw, _ := json.Marshal(body)
	if !strings.Contains(string(raw), `"image_url"`) || !strings.Contains(string(raw), "data:image/png;base64,") {
		t.Fatalf("openai chat body lacks image_url data URL: %s", raw)
	}
}

func TestAnthropicImagePartWire(t *testing.T) {
	d := NewAnthropic(Config{})
	body := d.buildBody(visionRequest())
	raw, _ := json.Marshal(body)
	if !strings.Contains(string(raw), `"media_type":"image/png"`) || !strings.Contains(string(raw), `"type":"image"`) {
		t.Fatalf("anthropic body lacks image source: %s", raw)
	}
}

func TestGeminiImagePartWire(t *testing.T) {
	d := NewGemini(Config{})
	body := d.buildBody(visionRequest())
	raw, _ := json.Marshal(body)
	if !strings.Contains(string(raw), `"inline_data"`) || !strings.Contains(string(raw), `"mime_type":"image/png"`) {
		t.Fatalf("gemini body lacks inline_data: %s", raw)
	}
}

func TestResponsesImagePartWire(t *testing.T) {
	d := NewOpenAIResponses(Config{})
	body := d.buildBody(visionRequest())
	raw, _ := json.Marshal(body)
	if !strings.Contains(string(raw), `"input_image"`) {
		t.Fatalf("responses body lacks input_image: %s", raw)
	}
}
