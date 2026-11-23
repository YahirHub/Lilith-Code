// Package partialjson parses complete or incomplete JSON, repairing the
// defects streamed LLM tool-call arguments commonly carry.
//
// Semantic port of OpenCode's packages/ai/src/protocols/utils/partial-json.ts
// (itself adapted from partial-json-parser-js, MIT, Promplate Dev Team):
//
//  1. try a strict parse;
//  2. repair string contents (escape literal control characters, fix invalid
//     backslash escapes) and retry the strict parse;
//  3. fall back to a partial parser that accepts unterminated strings,
//     objects, arrays, numbers and literals, gated by Allow flags.
package partialjson

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// Allow flags control which partial values the fallback parser accepts.
type Allow uint16

const (
	AllowStr      Allow = 1 << iota // unterminated string
	AllowNum                        // truncated number (123. / 1e)
	AllowArr                        // array missing ']'
	AllowObj                        // object missing '}'
	AllowNull                       // "nu" -> null
	AllowBool                       // "tr"/"fa" -> true/false
	AllowNaN                        // "Na" -> NaN (returned as string "NaN")
	AllowInfinity                   // "Inf" -> +Inf (returned as string "Infinity")

	AllowSpecial = AllowNull | AllowBool | AllowNaN | AllowInfinity
	AllowAtom    = AllowStr | AllowNum | AllowSpecial
	AllowAll     = AllowAtom | AllowArr | AllowObj
)

// ErrPartial reports input that ended before the value was complete.
type ErrPartial struct{ Msg string }

func (e *ErrPartial) Error() string { return "partial JSON: " + e.Msg }

// ErrMalformed reports input that is not JSON at all.
type ErrMalformed struct{ Msg string }

func (e *ErrMalformed) Error() string { return "malformed JSON: " + e.Msg }

// Parse parses complete or incomplete JSON. Numbers decode as float64,
// objects as map[string]any, arrays as []any.
func Parse(input string, allow Allow) (any, error) {
	trimmed := strings.TrimSpace(input)
	if trimmed == "" {
		return nil, &ErrMalformed{Msg: "empty input"}
	}
	var v any
	if err := json.Unmarshal([]byte(trimmed), &v); err == nil {
		return v, nil
	}
	repaired := Repair(trimmed)
	if repaired != trimmed {
		if err := json.Unmarshal([]byte(repaired), &v); err == nil {
			return v, nil
		}
	}
	p := &parser{s: trimmed, allow: allow}
	out, err := p.parseAny()
	if err != nil && repaired != trimmed {
		p2 := &parser{s: repaired, allow: allow}
		if out2, err2 := p2.parseAny(); err2 == nil {
			return out2, nil
		}
	}
	return out, err
}

// ParseObject is Parse specialized to a top-level JSON object. It returns
// ok=false when the (possibly repaired/partial) value is not an object.
func ParseObject(input string, allow Allow) (map[string]any, bool) {
	v, err := Parse(input, allow)
	if err != nil {
		return nil, false
	}
	m, ok := v.(map[string]any)
	return m, ok
}

// Repair escapes literal control characters inside JSON strings and fixes
// invalid backslash escapes, mirroring repairJSON in the TS source. Text
// outside strings is copied unchanged.
func Repair(input string) string {
	var b strings.Builder
	b.Grow(len(input) + 16)
	quoted := false
	for i := 0; i < len(input); i++ {
		c := input[i]
		if !quoted {
			b.WriteByte(c)
			if c == '"' {
				quoted = true
			}
			continue
		}
		if c == '"' {
			b.WriteByte(c)
			quoted = false
			continue
		}
		if c == '\\' {
			if i+1 < len(input) {
				next := input[i+1]
				if next == 'u' && i+6 <= len(input) && isHex4(input[i+2:]) {
					b.WriteString(input[i : i+6])
					i += 5
					continue
				}
				if strings.IndexByte(`"\/bfnrtu`, next) >= 0 {
					b.WriteByte('\\')
					b.WriteByte(next)
					i++
					continue
				}
			}
			b.WriteString(`\\`)
			continue
		}
		if c <= 0x1f {
			fmt.Fprintf(&b, `\u%04x`, c)
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}

func isHex4(s string) bool {
	if len(s) < 4 {
		return false
	}
	for i := 0; i < 4; i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}

// --- partial parser ---

type parser struct {
	s     string
	i     int
	allow Allow
}

func (p *parser) parseAny() (any, error) {
	p.skipBlank()
	if p.i >= len(p.s) {
		return nil, &ErrPartial{Msg: fmt.Sprintf("unexpected end of input at %d", p.i)}
	}
	switch c := p.s[p.i]; {
	case c == '"':
		return p.parseStr()
	case c == '{':
		return p.parseObj()
	case c == '[':
		return p.parseArr()
	}
	rest := p.s[p.i:]
	if strings.HasPrefix(rest, "null") {
		p.i += 4
		return nil, nil
	}
	if strings.HasPrefix(rest, "true") {
		p.i += 4
		return true, nil
	}
	if strings.HasPrefix(rest, "false") {
		p.i += 5
		return false, nil
	}
	// Partial literals at end of input.
	if p.allow&AllowNull != 0 && len(rest) < 4 && strings.HasPrefix("null", rest) {
		p.i = len(p.s)
		return nil, nil
	}
	if p.allow&AllowBool != 0 {
		if len(rest) < 4 && strings.HasPrefix("true", rest) {
			p.i = len(p.s)
			return true, nil
		}
		if len(rest) < 5 && strings.HasPrefix("false", rest) {
			p.i = len(p.s)
			return false, nil
		}
	}
	if p.allow&AllowNaN != 0 && len(rest) < 3 && strings.HasPrefix("NaN", rest) {
		p.i = len(p.s)
		return "NaN", nil
	}
	if p.allow&AllowInfinity != 0 && len(rest) < 8 && strings.HasPrefix("Infinity", rest) {
		p.i = len(p.s)
		return "Infinity", nil
	}
	return p.parseNum()
}

func (p *parser) parseStr() (any, error) {
	start := p.i
	esc := false
	p.i++
	for p.i < len(p.s) {
		c := p.s[p.i]
		if c == '"' && !esc {
			raw := p.s[start : p.i+1]
			var out string
			if err := json.Unmarshal([]byte(raw), &out); err != nil {
				return nil, &ErrMalformed{Msg: err.Error()}
			}
			p.i++
			return out, nil
		}
		if c == '\\' {
			esc = !esc
		} else {
			esc = false
		}
		p.i++
	}
	// Unterminated string.
	if p.allow&AllowStr == 0 {
		return nil, &ErrPartial{Msg: "unterminated string"}
	}
	body := p.s[start:p.i]
	if esc { // trailing lone backslash: drop it
		body = body[:len(body)-1]
	}
	var out string
	if err := json.Unmarshal([]byte(body+`"`), &out); err == nil {
		return out, nil
	}
	// Truncated \u escape at the end: cut back to the last backslash.
	if idx := strings.LastIndex(body, `\`); idx > 0 {
		if err := json.Unmarshal([]byte(body[:idx]+`"`), &out); err == nil {
			return out, nil
		}
	}
	return nil, &ErrMalformed{Msg: "unterminated string cannot be repaired"}
}

func (p *parser) parseObj() (any, error) {
	p.i++ // consume '{'
	obj := map[string]any{}
	p.skipBlank()
	if p.i < len(p.s) && p.s[p.i] == '}' {
		p.i++
		return obj, nil
	}
	for {
		p.skipBlank()
		if p.i >= len(p.s) {
			if p.allow&AllowObj != 0 {
				return obj, nil
			}
			return nil, &ErrPartial{Msg: "unterminated object"}
		}
		if p.s[p.i] == '}' {
			p.i++
			return obj, nil
		}
		kv, err := p.parseStr()
		if err != nil {
			if p.allow&AllowObj != 0 {
				return obj, nil
			}
			return nil, err
		}
		key, _ := kv.(string)
		p.skipBlank()
		if p.i >= len(p.s) || p.s[p.i] != ':' {
			if p.allow&AllowObj != 0 {
				return obj, nil
			}
			return nil, &ErrPartial{Msg: "expected ':' in object"}
		}
		p.i++
		val, err := p.parseAny()
		if err != nil {
			if p.allow&AllowObj != 0 {
				return obj, nil
			}
			return nil, err
		}
		obj[key] = val
		p.skipBlank()
		if p.i < len(p.s) && p.s[p.i] == ',' {
			p.i++
			continue
		}
		if p.i < len(p.s) && p.s[p.i] == '}' {
			p.i++
			return obj, nil
		}
		if p.i >= len(p.s) {
			if p.allow&AllowObj != 0 {
				return obj, nil
			}
			return nil, &ErrPartial{Msg: "unterminated object"}
		}
	}
}

func (p *parser) parseArr() (any, error) {
	p.i++ // consume '['
	arr := []any{}
	p.skipBlank()
	if p.i < len(p.s) && p.s[p.i] == ']' {
		p.i++
		return arr, nil
	}
	for {
		p.skipBlank()
		if p.i < len(p.s) && p.s[p.i] == ']' {
			p.i++
			return arr, nil
		}
		val, err := p.parseAny()
		if err != nil {
			if p.allow&AllowArr != 0 {
				return arr, nil
			}
			return nil, err
		}
		arr = append(arr, val)
		p.skipBlank()
		if p.i < len(p.s) && p.s[p.i] == ',' {
			p.i++
			continue
		}
		if p.i < len(p.s) && p.s[p.i] == ']' {
			p.i++
			return arr, nil
		}
		if p.i >= len(p.s) {
			if p.allow&AllowArr != 0 {
				return arr, nil
			}
			return nil, &ErrPartial{Msg: "unterminated array"}
		}
	}
}

func (p *parser) parseNum() (any, error) {
	start := p.i
	if p.i < len(p.s) && p.s[p.i] == '-' {
		p.i++
	}
	for p.i < len(p.s) && strings.IndexByte("0123456789.eE+-", p.s[p.i]) >= 0 {
		p.i++
	}
	tok := p.s[start:p.i]
	atEnd := p.i >= len(p.s)
	if tok == "" || tok == "-" {
		if atEnd {
			return nil, &ErrPartial{Msg: "unterminated number"}
		}
		return nil, &ErrMalformed{Msg: fmt.Sprintf("invalid number at %d", start)}
	}
	if f, err := strconv.ParseFloat(tok, 64); err == nil {
		return f, nil
	}
	if atEnd && p.allow&AllowNum == 0 {
		return nil, &ErrPartial{Msg: "unterminated number"}
	}
	// Truncated exponent / trailing dot: trim to a parseable prefix.
	for len(tok) > 0 {
		tok = tok[:len(tok)-1]
		if f, err := strconv.ParseFloat(tok, 64); err == nil {
			return f, nil
		}
	}
	return nil, &ErrMalformed{Msg: fmt.Sprintf("invalid number %q", p.s[start:p.i])}
}

func (p *parser) skipBlank() {
	for p.i < len(p.s) {
		switch p.s[p.i] {
		case ' ', '\n', '\r', '\t':
			p.i++
		default:
			return
		}
	}
}
