package logx

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

const (
	ErrorsDirName          = "errors"
	errorReportSchema      = 1
	maxShapeDepth          = 10
	maxShapeProperties     = 96
	maxArrayShapeVariants  = 6
	maxPartialJSONKeys     = 96
	maxErrorMessageRunes   = 2048
	maxMetadataStringRunes = 512
)

var errorFileSequence atomic.Uint64

// ErrorReport is a privacy-preserving diagnostic record. JSONValues are never
// serialized verbatim: RecordError stores only their structural shape. RawJSON
// receives the same treatment and also reports useful balance/key information
// when the payload is incomplete.
type ErrorReport struct {
	Component   string
	Operation   string
	Err         error
	Message     string
	Metadata    map[string]any
	JSONValues  map[string]any
	RawJSON     map[string][]byte
	Inspections map[string]JSONInspection
}

type persistedErrorReport struct {
	SchemaVersion int                       `json:"schema_version"`
	Timestamp     string                    `json:"timestamp"`
	Component     string                    `json:"component"`
	Operation     string                    `json:"operation,omitempty"`
	Error         string                    `json:"error"`
	Runtime       persistedRuntime          `json:"runtime"`
	Metadata      map[string]any            `json:"metadata,omitempty"`
	JSON          map[string]JSONInspection `json:"json,omitempty"`
}

type persistedRuntime struct {
	GOOS   string `json:"goos"`
	GOARCH string `json:"goarch"`
	PID    int    `json:"pid"`
}

// JSONInspection contains only structural information. String values, numbers,
// booleans and null values are never persisted.
type JSONInspection struct {
	Valid   bool             `json:"valid"`
	Bytes   int              `json:"bytes"`
	Shape   *JSONShape       `json:"shape,omitempty"`
	Partial *PartialJSONInfo `json:"partial,omitempty"`
}

// JSONShape describes the type/layout of a valid JSON value without recording
// any of its scalar contents.
type JSONShape struct {
	Type       string               `json:"type"`
	Bytes      int                  `json:"bytes,omitempty"`
	Runes      int                  `json:"runes,omitempty"`
	Length     int                  `json:"length,omitempty"`
	Properties map[string]JSONShape `json:"properties,omitempty"`
	Items      []JSONShape          `json:"item_shapes,omitempty"`
	Truncated  bool                 `json:"truncated,omitempty"`
}

// PartialJSONInfo is a lexical summary for malformed/truncated JSON. Keys are
// structural object keys only; scalar values are discarded.
type PartialJSONInfo struct {
	Keys           []string `json:"keys,omitempty"`
	OpenObjects    int      `json:"open_objects,omitempty"`
	OpenArrays     int      `json:"open_arrays,omitempty"`
	MaxDepth       int      `json:"max_depth,omitempty"`
	InString       bool     `json:"in_string,omitempty"`
	TrailingEscape bool     `json:"trailing_escape,omitempty"`
}

// RecordError writes one JSON file beneath <configDir>/errors. The directory is
// private and every error gets its own sortable file so a broken session cannot
// overwrite the evidence from a previous failure.
func RecordError(configDir string, report ErrorReport) (string, error) {
	configDir = strings.TrimSpace(configDir)
	if configDir == "" {
		return "", errors.New("diagnostic config dir is empty")
	}

	message := strings.TrimSpace(report.Message)
	if message == "" && report.Err != nil {
		message = report.Err.Error()
	}
	message = SafeErrorText(message)
	if message == "" {
		message = "error sin mensaje"
	}

	jsonInfo := make(map[string]JSONInspection, len(report.JSONValues)+len(report.RawJSON)+len(report.Inspections))
	for name, value := range report.JSONValues {
		if strings.TrimSpace(name) == "" {
			continue
		}
		data, err := json.Marshal(value)
		if err != nil {
			jsonInfo[name] = JSONInspection{Valid: false, Partial: &PartialJSONInfo{}}
			continue
		}
		jsonInfo[name] = InspectJSON(data)
	}
	for name, raw := range report.RawJSON {
		if strings.TrimSpace(name) == "" {
			continue
		}
		jsonInfo[name] = InspectJSON(raw)
	}
	for name, inspection := range report.Inspections {
		if strings.TrimSpace(name) == "" {
			continue
		}
		jsonInfo[name] = inspection
	}
	if len(jsonInfo) == 0 {
		jsonInfo = nil
	}

	record := persistedErrorReport{
		SchemaVersion: errorReportSchema,
		Timestamp:     time.Now().UTC().Format(time.RFC3339Nano),
		Component:     sanitizeLabel(report.Component, "lilith"),
		Operation:     sanitizeLabel(report.Operation, ""),
		Error:         message,
		Runtime: persistedRuntime{
			GOOS: runtime.GOOS, GOARCH: runtime.GOARCH, PID: os.Getpid(),
		},
		Metadata: sanitizeMetadataMap(report.Metadata, 0),
		JSON:     jsonInfo,
	}

	data, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return "", err
	}
	data = append(data, '\n')

	dir := filepath.Join(configDir, ErrorsDirName)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	_ = os.Chmod(dir, 0o700)

	stamp := time.Now().UTC().Format("20060102T150405.000000000Z")
	component := fileLabel(record.Component)
	for tries := 0; tries < 16; tries++ {
		seq := errorFileSequence.Add(1)
		name := fmt.Sprintf("%s-%06d-%s.json", stamp, seq%1_000_000, component)
		path := filepath.Join(dir, name)
		f, openErr := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if errors.Is(openErr, os.ErrExist) {
			continue
		}
		if openErr != nil {
			return "", openErr
		}
		_, writeErr := f.Write(data)
		closeErr := f.Close()
		if writeErr != nil {
			_ = os.Remove(path)
			return "", writeErr
		}
		if closeErr != nil {
			_ = os.Remove(path)
			return "", closeErr
		}
		_ = os.Chmod(path, 0o600)
		return path, nil
	}
	return "", errors.New("no se pudo reservar un nombre de log de error")
}

// InspectJSON converts a JSON payload into structural metadata only. Invalid
// payloads are never copied into the report; instead a lexical summary exposes
// whether braces/arrays/strings remained open and which object keys arrived.
func InspectJSON(raw []byte) JSONInspection {
	inspection := JSONInspection{Bytes: len(raw)}
	var value any
	if json.Unmarshal(raw, &value) == nil {
		inspection.Valid = true
		shape := shapeOf(value, 0)
		inspection.Shape = &shape
		return inspection
	}
	partial := inspectPartialJSON(raw)
	inspection.Partial = &partial
	return inspection
}

func shapeOf(value any, depth int) JSONShape {
	if depth >= maxShapeDepth {
		return JSONShape{Type: typeName(value), Truncated: true}
	}
	switch v := value.(type) {
	case nil:
		return JSONShape{Type: "null"}
	case string:
		return JSONShape{Type: "string", Bytes: len(v), Runes: utf8.RuneCountInString(v)}
	case bool:
		return JSONShape{Type: "boolean"}
	case float64, json.Number:
		return JSONShape{Type: "number"}
	case []any:
		out := JSONShape{Type: "array", Length: len(v)}
		seen := map[string]bool{}
		for _, item := range v {
			shape := shapeOf(item, depth+1)
			keyBytes, _ := json.Marshal(shape)
			key := string(keyBytes)
			if seen[key] {
				continue
			}
			seen[key] = true
			if len(out.Items) >= maxArrayShapeVariants {
				out.Truncated = true
				break
			}
			out.Items = append(out.Items, shape)
		}
		return out
	case map[string]any:
		out := JSONShape{Type: "object", Properties: map[string]JSONShape{}}
		keys := make([]string, 0, len(v))
		for key := range v {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for i, key := range keys {
			if i >= maxShapeProperties {
				out.Truncated = true
				break
			}
			out.Properties[key] = shapeOf(v[key], depth+1)
		}
		return out
	default:
		data, err := json.Marshal(v)
		if err == nil {
			var normalized any
			if json.Unmarshal(data, &normalized) == nil {
				return shapeOf(normalized, depth)
			}
		}
		return JSONShape{Type: typeName(v)}
	}
}

func typeName(value any) string {
	switch value.(type) {
	case nil:
		return "null"
	case string:
		return "string"
	case bool:
		return "boolean"
	case float64, json.Number:
		return "number"
	case []any:
		return "array"
	case map[string]any:
		return "object"
	default:
		return "value"
	}
}

func inspectPartialJSON(raw []byte) PartialJSONInfo {
	info := PartialJSONInfo{}
	keys := map[string]bool{}
	var stringStart int
	inString := false
	escaped := false
	objectDepth := 0
	arrayDepth := 0
	maxDepth := 0

	for i := 0; i < len(raw); i++ {
		b := raw[i]
		if inString {
			if escaped {
				escaped = false
				continue
			}
			if b == '\\' {
				escaped = true
				continue
			}
			if b != '"' {
				continue
			}
			inString = false
			j := i + 1
			for j < len(raw) && isJSONSpace(raw[j]) {
				j++
			}
			if objectDepth > 0 && j < len(raw) && raw[j] == ':' && len(keys) < maxPartialJSONKeys {
				quoted := string(raw[stringStart : i+1])
				if key, err := strconv.Unquote(quoted); err == nil && !keys[key] {
					keys[key] = true
					info.Keys = append(info.Keys, key)
				}
			}
			continue
		}

		switch b {
		case '"':
			inString = true
			escaped = false
			stringStart = i
		case '{':
			objectDepth++
		case '}':
			if objectDepth > 0 {
				objectDepth--
			}
		case '[':
			arrayDepth++
		case ']':
			if arrayDepth > 0 {
				arrayDepth--
			}
		}
		if depth := objectDepth + arrayDepth; depth > maxDepth {
			maxDepth = depth
		}
	}
	info.OpenObjects = objectDepth
	info.OpenArrays = arrayDepth
	info.MaxDepth = maxDepth
	info.InString = inString
	info.TrailingEscape = inString && escaped
	return info
}

func isJSONSpace(b byte) bool {
	return b == ' ' || b == '\n' || b == '\r' || b == '\t'
}

var (
	bearerPattern = regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+\-/=]+`)
	secretPattern = regexp.MustCompile(`(?i)\b(authorization|api[-_ ]?key|access[-_ ]?token|refresh[-_ ]?token|password|secret)\s*[:=]\s*[^\s,;]+`)
)

// SafeErrorText is deliberately conservative. Provider/body JSON is replaced
// by a placeholder and common credential spellings are redacted. Detailed JSON
// diagnostics belong in the structural `json` section of the report instead.
func SafeErrorText(message string) string {
	message = strings.TrimSpace(message)
	message = bearerPattern.ReplaceAllString(message, "Bearer [REDACTED]")
	message = secretPattern.ReplaceAllStringFunc(message, func(match string) string {
		if i := strings.IndexAny(match, ":="); i >= 0 {
			return strings.TrimSpace(match[:i]) + "=[REDACTED]"
		}
		return "[REDACTED]"
	})
	if idx := firstJSONPayloadStart(message); idx >= 0 {
		prefix := strings.TrimSpace(message[:idx])
		if prefix == "" {
			message = "<contenido JSON omitido>"
		} else {
			message = prefix + " <contenido JSON omitido>"
		}
	}
	message = strings.Join(strings.Fields(message), " ")
	return truncateRunes(message, maxErrorMessageRunes)
}

func firstJSONPayloadStart(s string) int {
	for i := 0; i < len(s); i++ {
		if s[i] != '{' && s[i] != '[' {
			continue
		}
		if i == 0 || s[i-1] == ':' || s[i-1] == ' ' || s[i-1] == '\t' {
			return i
		}
	}
	return -1
}

func sanitizeMetadataMap(in map[string]any, depth int) map[string]any {
	if len(in) == 0 || depth > 6 {
		return nil
	}
	out := make(map[string]any, len(in))
	for key, value := range in {
		out[key] = sanitizeMetadataValue(value, depth+1)
	}
	return out
}

func sanitizeMetadataValue(value any, depth int) any {
	if depth > 6 {
		return "<truncated>"
	}
	switch v := value.(type) {
	case nil, bool, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64:
		return v
	case string:
		return truncateRunes(SafeErrorText(v), maxMetadataStringRunes)
	case []string:
		out := make([]string, 0, len(v))
		for i, item := range v {
			if i >= 128 {
				break
			}
			out = append(out, truncateRunes(SafeErrorText(item), maxMetadataStringRunes))
		}
		return out
	case []any:
		out := make([]any, 0, len(v))
		for i, item := range v {
			if i >= 128 {
				break
			}
			out = append(out, sanitizeMetadataValue(item, depth+1))
		}
		return out
	case map[string]any:
		return sanitizeMetadataMap(v, depth+1)
	default:
		return truncateRunes(SafeErrorText(fmt.Sprint(v)), maxMetadataStringRunes)
	}
}

func sanitizeLabel(value, fallback string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return fallback
	}
	return truncateRunes(value, 96)
}

func fileLabel(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	var b strings.Builder
	for _, r := range value {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			continue
		}
		if b.Len() > 0 && b.String()[b.Len()-1] != '-' {
			b.WriteByte('-')
		}
		if b.Len() >= 48 {
			break
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "lilith"
	}
	return out
}

func truncateRunes(value string, limit int) string {
	if limit <= 0 || utf8.RuneCountInString(value) <= limit {
		return value
	}
	runes := []rune(value)
	return string(runes[:limit]) + "…"
}

// reportedError marks an error whose dedicated diagnostic file was already
// written, avoiding a second generic record at a higher layer.
type reportedError struct{ err error }

func (e reportedError) Error() string { return e.err.Error() }
func (e reportedError) Unwrap() error { return e.err }

func MarkReported(err error) error {
	if err == nil || IsReported(err) {
		return err
	}
	return reportedError{err: err}
}

func IsReported(err error) bool {
	if err == nil {
		return false
	}
	var target reportedError
	return errors.As(err, &target)
}
