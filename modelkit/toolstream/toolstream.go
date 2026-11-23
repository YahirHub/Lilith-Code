// Package toolstream accumulates streamed tool calls whose identity and JSON
// argument text arrive across separate chunks.
//
// Semantic port of OpenCode's packages/ai/src/protocols/utils/tool-stream.ts.
// State is keyed by the provider's stream-local identifier — NOT the final
// call id: OpenAI Chat and Anthropic use numeric indexes, OpenAI Responses
// uses string item ids, Gemini uses a synthetic sequence. Each protocol
// driver keeps its own key type via the generic parameter.
package toolstream

import (
	"fmt"

	"modelkit"
	"modelkit/partialjson"
)

// Pending is one in-flight tool call: identity plus the raw JSON argument
// text collected so far (not yet parsed).
type Pending struct {
	ID    string
	Name  string
	Input string
}

// InputError reports a finished tool call whose accumulated arguments could
// not be parsed even with partial-JSON repair. Unlike Lilith's legacy
// sanitizer, this is surfaced explicitly instead of silently degrading the
// arguments to "{}".
type InputError struct {
	ID   string
	Name string
	Raw  string
	Err  error
}

func (e *InputError) Error() string {
	return fmt.Sprintf("tool %s (%s): unparseable arguments: %v", e.Name, e.ID, e.Err)
}

// Accumulator holds pending calls keyed by stream-local key K.
type Accumulator[K comparable] struct {
	pending map[K]*Pending
	order   []K
}

// New creates an empty accumulator.
func New[K comparable]() *Accumulator[K] {
	return &Accumulator[K]{pending: map[K]*Pending{}}
}

// Start registers a call whose start event arrived before any argument
// deltas (Anthropic content_block_start, Responses output_item.added).
func (a *Accumulator[K]) Start(key K, id, name, initialInput string) {
	if _, ok := a.pending[key]; !ok {
		a.order = append(a.order, key)
	}
	a.pending[key] = &Pending{ID: id, Name: name, Input: initialInput}
}

// AppendOrStart appends argument text, starting the call if this provider
// encodes identity on the first delta (OpenAI Chat: id/name appear only on
// the first delta for an index). It errors when identity is still missing.
func (a *Accumulator[K]) AppendOrStart(key K, id, name, text string) error {
	cur, ok := a.pending[key]
	if !ok {
		if id == "" || name == "" {
			return fmt.Errorf("tool delta for key %v arrived before identity (missing id/name)", key)
		}
		a.Start(key, id, name, text)
		return nil
	}
	if cur.ID == "" {
		cur.ID = id
	}
	if cur.Name == "" {
		cur.Name = name
	}
	cur.Input += text
	return nil
}

// Append adds argument text to a started call. It returns false when no call
// is open under key (protocols that ignore unmatched deltas use this).
func (a *Accumulator[K]) Append(key K, text string) bool {
	cur, ok := a.pending[key]
	if !ok {
		return false
	}
	cur.Input += text
	return true
}

// Pending returns the in-flight call under key, if any.
func (a *Accumulator[K]) Pending(key K) (*Pending, bool) {
	p, ok := a.pending[key]
	return p, ok
}

// Len reports how many calls are pending.
func (a *Accumulator[K]) Len() int { return len(a.pending) }

// PartialInput parses the accumulated arguments of one pending call with the
// partial-JSON parser — the live-preview parse OpenCode performs on every
// delta. Returns nil when nothing parseable exists yet.
func (a *Accumulator[K]) PartialInput(key K) any {
	cur, ok := a.pending[key]
	if !ok || cur.Input == "" {
		return nil
	}
	v, err := partialjson.Parse(cur.Input, partialjson.AllowAll)
	if err != nil {
		return nil
	}
	return v
}

// Finish finalizes one pending call: the accumulated raw JSON is parsed
// (strict, then repaired, then partial). When finalInput is non-nil it is
// authoritative and wins over the accumulated deltas (OpenAI Responses sends
// the completed arguments again on output_item.done). Missing keys are a
// no-op (ok=false, err=nil). Unparseable arguments yield *InputError with
// the raw text — never a silent "{}".
func (a *Accumulator[K]) Finish(key K, finalInput *string) (call modelkit.ToolCall, ok bool, err error) {
	cur, exists := a.pending[key]
	if !exists {
		return modelkit.ToolCall{}, false, nil
	}
	delete(a.pending, key)
	for i, k := range a.order {
		if k == key {
			a.order = append(a.order[:i], a.order[i+1:]...)
			break
		}
	}
	raw := cur.Input
	if finalInput != nil {
		raw = *finalInput
	}
	call, err = finalize(cur.ID, cur.Name, raw)
	if err != nil {
		return modelkit.ToolCall{}, true, err
	}
	return call, true, nil
}

// FinishAll finalizes every pending call in arrival order (OpenAI Chat emits
// no per-tool stop events; all calls close at the terminal finish_reason).
// Parse failures are collected per call and returned alongside the good ones.
func (a *Accumulator[K]) FinishAll() (calls []modelkit.ToolCall, errs []*InputError) {
	keys := append([]K(nil), a.order...)
	for _, key := range keys {
		call, ok, err := a.Finish(key, nil)
		if !ok {
			continue
		}
		if err != nil {
			if ie, isIE := err.(*InputError); isIE {
				errs = append(errs, ie)
				continue
			}
			errs = append(errs, &InputError{Err: err})
			continue
		}
		calls = append(calls, call)
	}
	return calls, errs
}

func finalize(id, name, raw string) (modelkit.ToolCall, error) {
	trimmed := raw
	if trimmed == "" {
		trimmed = "{}"
	}
	v, err := partialjson.Parse(trimmed, partialjson.AllowAll)
	if err != nil {
		return modelkit.ToolCall{}, &InputError{ID: id, Name: name, Raw: raw, Err: err}
	}
	obj, isObj := v.(map[string]any)
	if !isObj {
		return modelkit.ToolCall{}, &InputError{ID: id, Name: name, Raw: raw, Err: fmt.Errorf("arguments are not a JSON object")}
	}
	// Re-serialize the repaired value so downstream always sees valid JSON.
	canonical, mErr := marshalJSON(obj)
	if mErr != nil {
		return modelkit.ToolCall{}, &InputError{ID: id, Name: name, Raw: raw, Err: mErr}
	}
	// Preserve byte-for-byte when the raw text was already a valid object:
	// some gateways are sensitive to key order/number formatting.
	if _, strictErr := partialjson.Parse(raw, 0); strictErr == nil && isStrictObject(raw) {
		canonical = raw
	}
	return modelkit.ToolCall{ID: id, Name: name, Arguments: canonical}, nil
}
