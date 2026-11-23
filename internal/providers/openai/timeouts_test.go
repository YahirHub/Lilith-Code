package openai

import (
	"net/http"
	"testing"
	"time"
)

func TestProviderTimeoutsFollowOpenCodePolicy(t *testing.T) {
	c := NewClient(t.TempDir())
	if got := c.streamIdleTimeout(); got != 900*time.Second {
		t.Fatalf("stream idle timeout = %s, want 900s (OpenCode chunk timeout)", got)
	}
	if got := c.partialResponseIdleTimeout(); got != 900*time.Second {
		t.Fatalf("partial idle timeout = %s, want 900s (OpenCode chunk timeout)", got)
	}
	tr, ok := c.HTTP.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("transport type %T", c.HTTP.Transport)
	}
	if tr.ResponseHeaderTimeout != 300*time.Second {
		t.Fatalf("response header timeout = %s, want 300s (OpenCode request timeout)", tr.ResponseHeaderTimeout)
	}
}

func TestProviderTimeoutsAreConfigurableViaEnv(t *testing.T) {
	t.Setenv("LILITH_CHUNK_TIMEOUT_MS", "123000")
	t.Setenv("LILITH_REQUEST_TIMEOUT_MS", "45000")
	if got := ChunkTimeout(); got != 123*time.Second {
		t.Fatalf("ChunkTimeout = %s", got)
	}
	if got := RequestTimeout(); got != 45*time.Second {
		t.Fatalf("RequestTimeout = %s", got)
	}
	t.Setenv("LILITH_CHUNK_TIMEOUT_MS", "not-a-number")
	if got := ChunkTimeout(); got != 900*time.Second {
		t.Fatalf("invalid env must keep the default, got %s", got)
	}
}
