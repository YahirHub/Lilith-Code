# modelkit

Streaming LLM clients for Go, one per wire protocol, behind a single
provider-agnostic interface. The semantics follow OpenCode's AI layer
(`packages/ai` in anomalyco/opencode), reimplemented in Go: drivers that
tolerate imperfect tool-call JSON from small models, repair tool inputs
against their schemas before validation, and an edit implementation with
the OpenCode `edit` tool's matching rules.

Module: `github.com/ThowiLabs/modelkit`. Go 1.24+. No dependencies outside
the standard library.

## Packages

- `modelkit`: common types (`Message`, `Part`, `ToolDef`, `ToolCall`,
  `Chunk`, `Request`), the `Driver` interface, and `Collect`, which drains
  a chunk stream into final text, reasoning and tool calls.
- `client`: streaming drivers over net/http.
  - `NewOpenAIChat`: OpenAI Chat Completions (`/chat/completions`, SSE).
  - `NewOpenAICompatible`: the same protocol against any
    OpenAI-compatible base URL (DeepSeek, Groq, OpenRouter, llama.cpp,
    gateways), with custom headers and extra body fields.
  - `NewOpenAIResponses`: OpenAI Responses API (`/responses`).
  - `NewAnthropic`: Anthropic Messages API (`/v1/messages`).
  - `NewGemini`: Google Gemini (`:streamGenerateContent?alt=sse`). Tool
    schemas are projected onto Gemini's OpenAPI subset.
  Messages with image parts are projected per protocol: `image_url` data
  URLs (Chat), `input_image` (Responses), base64 `image` sources
  (Anthropic), `inline_data` (Gemini).
- `partialjson`: tolerant parsing for streamed tool-call arguments.
  Strict parse first, then string repair (literal control characters,
  invalid escapes), then a partial parser for unterminated strings,
  objects, arrays, numbers and literals, gated by `Allow` flags.
- `toolstream`: per-protocol tool-call accumulator keyed by the
  provider's stream-local id (numeric index for OpenAI Chat and
  Anthropic, item id for Responses). The final authoritative input wins.
  Arguments that cannot be parsed surface as `*InputError` with the raw
  text, never as a silent `{}`.
- `repair`: schema-driven tool-input repair before validation. String
  scalars coerce to the declared number and boolean types, stringified
  objects and arrays decode, scalars wrap into arrays, `null` and `{}`
  placeholders for optional fields drop, and `$ref`, `prefixItems` and
  typed dictionaries are handled.
- `edit`: exact find-and-replace with OpenCode `edit` semantics. Matching
  runs against the LF view of the file with offsets mapped back to the
  source, so CRLF and mixed-ending files keep their bytes outside the
  edited region. Three match tiers (exact, typographic-normalized,
  trailing-whitespace-insensitive), unique-match enforcement or
  `replaceAll`, and a miss hint with the closest numbered lines.

## Example

```go
package main

import (
	"context"
	"fmt"
	"os"

	"github.com/ThowiLabs/modelkit"
	"github.com/ThowiLabs/modelkit/client"
)

func main() {
	d := client.NewOpenAICompatible(client.Config{
		BaseURL: "https://api.deepseek.com/v1",
		APIKey:  os.Getenv("DEEPSEEK_API_KEY"),
	})
	ch, err := d.Stream(context.Background(), modelkit.Request{
		Model:    "deepseek-chat",
		Messages: []modelkit.Message{{Role: modelkit.RoleUser, Content: "List the files"}},
	})
	if err != nil {
		panic(err)
	}
	text, _, _, err := modelkit.Collect(ch)
	fmt.Println(text, err)
}
```

## Tests

`go test ./...` covers the partial parser, the accumulator, input repair,
the edit algorithm (CRLF and mixed endings, match tiers, miss hints) and
all four streaming drivers against local SSE test servers. No test needs
network access or an API key.

## License

MIT. See [LICENSE](LICENSE).
