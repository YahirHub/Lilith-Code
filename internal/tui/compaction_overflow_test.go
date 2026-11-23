package tui

import (
	"errors"
	"testing"
)

func TestIsContextOverflowErrorProviderWordings(t *testing.T) {
	overflow := []string{
		// Gemini
		"The input token count exceeds the maximum number of input tokens allowed (1048576), 1049000",
		// Mistral
		"Input sequence length 200000 exceeds the maximum sequence length 131072",
		// llama.cpp / Ollama local servers
		"the request exceeds the available context size, try increasing the context length",
		// xAI
		"Context size has grown beyond the model's limit",
		// generic gateways
		"HTTP 413: Request Entity Too Large",
		"Your request was too large for the model to process",
		"Please reduce the length of the messages",
	}
	for _, msg := range overflow {
		if !isContextOverflowError(errors.New(msg)) {
			t.Errorf("expected overflow detection for %q", msg)
		}
	}
	notOverflow := []string{
		"provider returned 401 unauthorized",
		"rate limit reached: too many requests",
		"connection reset by peer",
	}
	for _, msg := range notOverflow {
		if isContextOverflowError(errors.New(msg)) {
			t.Errorf("false positive overflow detection for %q", msg)
		}
	}
}
