# modelkit

A provider-agnostic LLM client toolkit in Go, ported semantically from
OpenCode's AI layer (`packages/ai`) and tool runtime. It exists so agents
built on it behave well with the majority of models — including small ones
that emit imperfect tool-call JSON — across the major wire protocols.

## Packages

- `modelkit` — common types: `Message`, `ToolDef`, `ToolCall`, `Chunk`,
  `Request`, and the `Driver` interface.
- `client` — streaming drivers over `net/http`:
  - `NewOpenAIChat` — OpenAI Chat Completions (`/chat/completions`, SSE).
  - `NewOpenAICompatible` — same protocol for any OpenAI-compatible base URL
    (DeepSeek, Groq, OpenRouter, local servers, gateways) with custom
    headers and extra body fields.
  - `NewOpenAIResponses` — OpenAI Responses API (`/responses`).
  - `NewAnthropic` — Anthropic Messages API (`/v1/messages`).
  - `NewGemini` — Google Gemini (`:streamGenerateContent?alt=sse`), with
    JSON Schema projected onto Gemini's OpenAPI subset.
- `partialjson` — tolerant JSON parsing for streamed arguments: strict
  parse, then string repair (literal control chars, invalid escapes), then
  a partial parser (unterminated strings/objects/arrays/numbers/literals)
  gated by `Allow` flags.
- `toolstream` — per-protocol tool-call accumulator keyed by the provider's
  stream-local id (numeric index for OpenAI Chat/Anthropic, item id for
  Responses). Final authoritative input wins; unparseable arguments surface
  as `*InputError` with the raw text — never a silent `{}`.
- `repair` — schema-driven tool-input repair before validation:
  `"20"`→`20`, `"false"`→`false`, stringified objects/arrays decoded,
  scalars wrapped into arrays, `null`/`{}` placeholders for optional fields
  dropped, `$ref`/`prefixItems`/typed dictionaries handled.
- `edit` — exact find-and-replace with OpenCode `edit` semantics: LF view
  matching with offsets mapped back to the source (CRLF/mixed files keep
  their bytes), typographic and trailing-whitespace match tiers, unique
  match enforcement or `replaceAll`, per-region line-ending preservation,
  and an actionable miss hint with the closest numbered lines.

## Example

```go
d := client.NewOpenAICompatible(client.Config{
    BaseURL: "https://api.deepseek.com/v1",
    APIKey:  os.Getenv("DEEPSEEK_API_KEY"),
})
ch, err := d.Stream(ctx, modelkit.Request{
    Model:    "deepseek-chat",
    Messages: []modelkit.Message{{Role: modelkit.RoleUser, Content: "List the files"}},
    Tools:    []modelkit.ToolDef{{Name: "read", Description: "...", Parameters: schema}},
})
text, reasoning, calls, err := modelkit.Collect(ch)
```

## Tests

`go test ./...` covers the partial parser, the accumulator, input repair,
the edit algorithm (CRLF/mixed endings, match tiers, miss hints) and all
four streaming drivers against local SSE test servers.
