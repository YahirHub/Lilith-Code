package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"golang.org/x/text/unicode/norm"

	mkedit "github.com/ThowiLabs/modelkit/edit"

	"github.com/lilith/li/internal/media"
)

// MaxFileBytes bounds what a single read injects into the context.
const MaxFileBytes = 128 << 10

// resolve joins a user-supplied path to the project root. Absolute paths are
// allowed (so a running skill can read scripts/assets from its own directory
// under ~/.li/skills) and relative paths are anchored to the project root.
// We only block obviously sensitive prefixes to keep foot-guns off the table.
func resolve(root, p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", errors.New("empty path")
	}
	if strings.IndexByte(p, 0) >= 0 {
		return "", errors.New("path contains a NUL byte")
	}
	// Some providers occasionally serialize a missing path as the literal text
	// "null" (or an equivalent placeholder). Treating that as a real filename
	// silently creates junk in the project root, so reject it centrally before
	// any read, write, edit, diff or OCR tool reaches the filesystem.
	logical := strings.ReplaceAll(strings.ToLower(p), `\`, "/")
	logical = path.Clean(logical)
	logical = strings.TrimPrefix(logical, "./")
	switch logical {
	case "null", "undefined", "nil", "<nil>", "(null)":
		return "", fmt.Errorf("invalid placeholder path %q: provide a real file path", p)
	}
	var clean string
	if filepath.IsAbs(p) {
		clean = filepath.Clean(p)
	} else {
		clean = filepath.Clean(filepath.Join(root, p))
	}
	return clean, nil
}

// createFileParameters intentionally uses structs instead of map[string]any.
// encoding/json preserves struct field order, so `path` is serialized before
// `content` in the tool schema. Streaming models tend to follow that order;
// receiving the path first lets Lilith preflight an existing target before the
// model spends hundreds of tokens generating a body that will be rejected.
type createFileParameters struct {
	Type       string               `json:"type"`
	Properties createFileProperties `json:"properties"`
	Required   []string             `json:"required"`
}

type createFileProperties struct {
	Path    map[string]any `json:"path"`
	Content map[string]any `json:"content"`
}

func newCreateFileParameters() createFileParameters {
	return createFileParameters{
		Type: "object",
		Properties: createFileProperties{
			Path:    map[string]any{"type": "string", "description": "Target file path (project-relative or absolute). Emit this argument before content."},
			Content: map[string]any{"type": "string", "description": "Full, final content of the NEW file. No placeholders, no `...`, no `// rest of code`."},
		},
		Required: []string{"path", "content"},
	}
}

var skipDirs = map[string]bool{
	".git": true, "node_modules": true, "dist": true, "build": true,
	"vendor": true, ".next": true, "target": true, "bin": true, ".li": true,
}

// PreflightCreateFile checks a create-only target without writing anything.
// It is also used by the TUI while tool arguments are still streaming so an
// existing path can be rejected before the model spends tokens generating the
// rest of a large file body.
func PreflightCreateFile(root, rel string) (result string, exists bool, err error) {
	full, err := resolve(root, rel)
	if err != nil {
		return "", false, err
	}
	info, statErr := os.Stat(full)
	if errors.Is(statErr, os.ErrNotExist) {
		return "", false, nil
	}
	if statErr != nil {
		return "", false, statErr
	}
	if info.IsDir() {
		return fmt.Sprintf("FILE_EXISTS: %s already exists and is a directory. Choose a new file path.", rel), true, nil
	}
	return fmt.Sprintf("FILE_EXISTS: %s already exists (%d bytes). Use edit for targeted edits or patch for a unified diff.", rel, info.Size()), true, nil
}

// InterceptLegacyWrite handles the ambiguous model-hallucinated `write` call without
// ever mutating disk directly. Those names are deliberately not exposed in Lilith's
// schemas, but some coding models still emit them because other agents use them
// for overwrite semantics. When the call carries its complete content, the payload
// is stashed in the pending-write registry (see pending_writes.go) and the result
// hands the model a confirm-XXXX code: one short confirm_write call materializes
// the file — creating it, or replacing the existing target the stash names —
// instead of forcing the model to re-emit the whole body. When no complete
// content is available (the streaming preflight cut the call at its path), the
// historical compact redirects below are returned instead.
func InterceptLegacyWrite(root, toolName, rel string, content []byte) (string, error) {
	if toolName != "write" {
		return "", fmt.Errorf("unsupported legacy write tool: %s", toolName)
	}
	path := strings.TrimSpace(rel)
	if path == "" {
		return "WRITE_BLOCKED: missing path. Use write_file for complete content, create_file for a guaranteed-new file, or str_replace/apply_diff for an existing source file.", nil
	}
	result, exists, err := PreflightCreateFile(root, path)
	if err != nil {
		return "", err
	}
	if len(content) > 0 {
		if entry, stashErr := stashLegacyWrite(root, path, content, exists); stashErr == nil && entry != nil {
			return entry.stashedMessage(), nil
		}
		// Stash failures fall through to the plain redirects below: the model
		// can still recover by re-sending the content with the supported tools.
	}
	if exists {
		return result + " The ambiguous legacy write call was blocked before writing any bytes. Use write_file for an intentional full replacement.", nil
	}
	return fmt.Sprintf("USE_CREATE_FILE: %s does not exist. Use create_file for a guaranteed-new target or write_file for complete generated content; the ambiguous legacy tool `write` is not executable in Lilith.", path), nil
}

// stashLegacyWrite stores a complete legacy write payload unless the target
// is a directory (which a file write can never replace). A nil entry with a
// nil error means "do not stash; use the plain redirect".
func stashLegacyWrite(root, rel string, content []byte, exists bool) (*pendingWrite, error) {
	if full, err := resolve(root, rel); err == nil {
		if info, statErr := os.Stat(full); statErr == nil && info.IsDir() {
			return nil, nil
		}
	}
	return StashPendingWrite(root, rel, content, exists)
}

func init() {
	register(Definition{
		Name: "read",
		Description: "Read a file or list a directory. Text files come back with line numbers; use offset/limit to paginate large files. " +
			"If the path is a directory, its entries are listed. Images are delivered as visual content when the active model supports vision.",
		PromptSnippet: "Read a file (line-numbered, paginated) or list a directory",
		PromptGuidelines: []string{
			"Use read to inspect source before reasoning about exact code; paginate large files instead of loading them all at once.",
		},
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path": map[string]any{
					"type":        "string",
					"description": "File or directory path. Relative paths resolve against the project root; absolute paths are allowed.",
				},
				"offset": map[string]any{
					"type":        "integer",
					"description": "Optional 1-indexed line number to start reading from. Omit to start at line 1.",
				},
				"limit": map[string]any{
					"type":        "integer",
					"description": "Optional maximum number of lines (or directory entries) to return.",
				},
			},
			"required": []string{"path"},
		},
		Run: func(_ context.Context, args map[string]any, env Env) (string, error) {
			rel := str(args, "path")
			full, err := resolve(env.Root, rel)
			if err != nil {
				return "", err
			}
			info, err := os.Stat(full)
			if err != nil {
				return "", err
			}
			if info.IsDir() {
				entries, err := os.ReadDir(full)
				if err != nil {
					return "", err
				}
				sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
				limit := intArg(args, "limit", 500)
				var b strings.Builder
				fmt.Fprintf(&b, "%s:\n", rel)
				shown := 0
				for _, e := range entries {
					if shown >= limit {
						fmt.Fprintf(&b, "[truncated at %d entries of %d — raise `limit` to see more]\n", limit, len(entries))
						break
					}
					if e.IsDir() {
						fmt.Fprintf(&b, "  %s/\n", e.Name())
					} else {
						fmt.Fprintf(&b, "  %s\n", e.Name())
					}
					shown++
				}
				return b.String(), nil
			}
			data, err := os.ReadFile(full)
			if err != nil {
				return "", err
			}
			if kind := imageKind(full); kind != "" {
				if env.VisionCapable && env.AttachMedia != nil {
					if att, aerr := media.LoadFile(full); aerr == nil && att.IsImage() {
						env.AttachMedia(att)
						if att.Resized() {
							return fmt.Sprintf("[image %s, %d bytes — reduced from %dx%d to %dx%d before attaching (very large images degrade llama.cpp/mmproj backends) — attached as visual content: the model receives the image itself and can inspect it directly]", kind, len(att.Data), att.OriginalWidth, att.OriginalHeight, att.Width, att.Height), nil
						}
						return fmt.Sprintf("[image %s, %d bytes — attached as visual content: the model receives the image itself and can inspect it directly]", kind, len(att.Data)), nil
					}
				}
				if env.VisionCapable {
					return fmt.Sprintf("[image %s, %d bytes — binary content not inlined; use extract_image_text to obtain OCR, spatial layout and coordinates]", kind, len(data)), nil
				}
				return fmt.Sprintf("[image %s, %d bytes — NOT shown to the model: the active model (%s) has no vision access. Use extract_image_text to obtain OCR, spatial layout and coordinates, or switch to a vision-capable model.]", kind, len(data), env.ModelID), nil
			}
			if isBinary(data) {
				return fmt.Sprintf("[binary file, %d bytes — refusing to inline; use webfetch or a specialised tool]", len(data)), nil
			}
			offset := intArg(args, "offset", 0)
			limit := intArg(args, "limit", 0)
			content, note := sliceLines(string(data), offset, limit)
			if note == "" && len(content) > MaxFileBytes {
				content = content[:MaxFileBytes]
				note = fmt.Sprintf("[truncated at %d bytes — use offset/limit to paginate]", MaxFileBytes)
			}
			start := offset
			if start <= 0 {
				start = 1
			}
			lines := strings.Split(content, "\n")
			var b strings.Builder
			fmt.Fprintf(&b, "== %s ==\n", rel)
			for i, line := range lines {
				fmt.Fprintf(&b, "%d: %s\n", start+i, line)
			}
			if note != "" {
				fmt.Fprintf(&b, "%s\n", note)
			}
			return b.String(), nil
		},
	})

	register(Definition{
		Name: "edit",
		Description: "Edit a file by replacing oldString with newString. oldString must match exactly, including whitespace and indentation; " +
			"by default it must occur exactly once in the file — set replaceAll to replace every occurrence. Read the file first and copy the exact current text.",
		PromptSnippet: "Replace an exact text block in a file (modelkit/edit)",
		PromptGuidelines: []string{
			"For an edit, copy oldString exactly from the current file content shown by read, including whitespace; do not retype it from memory.",
		},
		Mutating: true,
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path": map[string]any{
					"type":        "string",
					"description": "Path of the existing file to edit (project-relative or absolute).",
				},
				"oldString": map[string]any{
					"type":        "string",
					"description": "The exact current text to find. Must be non-empty and, unless replaceAll is set, occur exactly once.",
				},
				"newString": map[string]any{
					"type":        "string",
					"description": "Replacement text for oldString; may be empty only to delete the matched region.",
				},
				"replaceAll": map[string]any{
					"type":        "boolean",
					"description": "Replace every occurrence of oldString instead of requiring exactly one (default false).",
				},
			},
			"required": []string{"path", "oldString", "newString"},
		},
		Run: func(ctx context.Context, args map[string]any, env Env) (string, error) {
			rel := str(args, "path")
			full, err := resolve(env.Root, rel)
			if err != nil {
				return "", err
			}
			mu := lockFile(full)
			mu.Lock()
			defer mu.Unlock()
			data, err := os.ReadFile(full)
			if err != nil {
				return "", err
			}
			oldText := str(args, "oldString")
			newText := str(args, "newString")
			replaceAll, _ := args["replaceAll"].(bool)
			if oldText == newText {
				return fmt.Sprintf("no changes needed in %s (replacement was already identical).", rel), nil
			}
			if replaceAll {
				out, count, err := mkedit.Apply(string(data), oldText, newText, true)
				if err != nil {
					return "", enrichStrReplaceError(err, data, rel)
				}
				if count == 0 || out == string(data) {
					return fmt.Sprintf("no changes needed in %s (replacement already identical).", rel), nil
				}
				if _, err := atomicWriteFile(ctx, full, []byte(out), 0o644); err != nil {
					return "", err
				}
				return fmt.Sprintf("edited %s (%d replacements).", rel, count), nil
			}
			out, applied, err := applyEdits(string(data), []editPair{{old: oldText, new: newText}}, rel)
			if err != nil {
				return "", enrichStrReplaceError(err, data, rel)
			}
			if applied == 0 {
				return fmt.Sprintf("no changes needed in %s (replacement was already identical).", rel), nil
			}
			if _, err := atomicWriteFile(ctx, full, []byte(out), 0o644); err != nil {
				return "", err
			}
			return fmt.Sprintf("edited %s (1 replacement).", rel), nil
		},
	})

	register(Definition{
		Name:          "glob",
		Description:   "Find files matching a glob pattern (e.g. `**/*.go` or `internal/**/*_test.go`). Optionally search under a different base path.",
		PromptSnippet: "Find files by glob pattern",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"pattern": map[string]any{"type": "string", "description": "Glob pattern, e.g. `**/*.go`."},
				"path":    map[string]any{"type": "string", "description": "Optional base directory for the search (default: project root)."},
				"limit":   map[string]any{"type": "integer", "description": "Maximum number of results (default 200)."},
			},
			"required": []string{"pattern"},
		},
		Run: func(_ context.Context, args map[string]any, env Env) (string, error) {
			pattern := str(args, "pattern")
			root := env.Root
			if base := str(args, "path"); base != "" {
				full, err := resolve(env.Root, base)
				if err != nil {
					return "", err
				}
				root = full
			}
			limit := intArg(args, "limit", 200)
			matches, err := globWalk(root, pattern, limit)
			if err != nil {
				return "", err
			}
			if len(matches) == 0 {
				return "no matches.", nil
			}
			sort.Strings(matches)
			return strings.Join(matches, "\n"), nil
		},
	})
}

// globWalk implements `**` semantics on top of filepath.Match.
func globWalk(root, pattern string, limit int) ([]string, error) {
	pattern = filepath.ToSlash(strings.TrimPrefix(pattern, "./"))
	var out []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if skipDirs[d.Name()] && path != root {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if matchGlob(pattern, rel) {
			out = append(out, rel)
			if len(out) >= limit {
				return fs.SkipAll
			}
		}
		return nil
	})
	return out, err
}

func matchGlob(pattern, name string) bool {
	if strings.Contains(pattern, "**/") {
		suffix := pattern[strings.LastIndex(pattern, "**/")+3:]
		prefix := pattern[:strings.Index(pattern, "**/")]
		if prefix != "" && !strings.HasPrefix(name, prefix) {
			return false
		}
		base := name
		for {
			if ok, _ := filepath.Match(suffix, base); ok {
				return true
			}
			i := strings.Index(base, "/")
			if i < 0 {
				return false
			}
			base = base[i+1:]
		}
	}
	ok, _ := filepath.Match(pattern, name)
	return ok
}

func strSlice(args map[string]any, key string) []string {
	v, ok := args[key]
	if !ok {
		return nil
	}
	switch t := v.(type) {
	case []any:
		out := make([]string, 0, len(t))
		for _, item := range t {
			if s, ok := item.(string); ok && s != "" {
				out = append(out, s)
			}
		}
		return out
	case string:
		if t == "" {
			return nil
		}
		return []string{t}
	}
	return nil
}

func intArg(args map[string]any, key string, def int) int {
	v, ok := args[key]
	if !ok {
		return def
	}
	switch t := v.(type) {
	case float64:
		if t > 0 {
			return int(t)
		}
	case int:
		if t > 0 {
			return t
		}
	}
	return def
}

// -----------------------------------------------------------------------------
// Helpers portados/inspirados en pi.dev (packages/agent/src/harness/tools):
// read pagination (offset/limit), multi-edit replacements y fuzzy matching.
// -----------------------------------------------------------------------------

// sliceLines returns a 1-indexed line window `[offset, offset+limit)` from src.
// When offset<=0 and limit<=0 it returns the whole content. When a window is
// selected it appends a hint noting the visible range and next offset.
func sliceLines(src string, offset, limit int) (string, string) {
	if offset <= 0 && limit <= 0 {
		return src, ""
	}
	lines := strings.Split(src, "\n")
	total := len(lines)
	start := offset - 1
	if start < 0 {
		start = 0
	}
	if start >= total {
		return "", fmt.Sprintf("[offset %d is beyond end of file (%d lines total)]", offset, total)
	}
	end := total
	if limit > 0 && start+limit < end {
		end = start + limit
	}
	out := strings.Join(lines[start:end], "\n")
	if end < total {
		return out, fmt.Sprintf("[showing lines %d-%d of %d — use offset=%d to continue]", start+1, end, total, end+1)
	}
	return out, fmt.Sprintf("[showing lines %d-%d of %d]", start+1, end, total)
}

type editPair struct{ old, new string }

type editTargetError struct {
	EditIndex   int
	Kind        string
	Needle      string
	Occurrences int
	Rel         string
}

func (e *editTargetError) Error() string {
	switch e.Kind {
	case "ambiguous":
		return fmt.Sprintf("edits[%d]: target matches %d locations in %s. Read the affected region and add only enough surrounding context to make it unique", e.EditIndex, e.Occurrences, e.Rel)
	default:
		return fmt.Sprintf("edits[%d]: target text was not found in the current %s. Read the affected region and retry with current text", e.EditIndex, e.Rel)
	}
}

func enrichStrReplaceError(err error, data []byte, rel string) error {
	var targetErr *editTargetError
	if !errors.As(err, &targetErr) {
		return err
	}
	report := contentReport(data, 0o644)
	var b strings.Builder
	b.WriteString(targetErr.Error())
	fmt.Fprintf(&b, "\ncurrent_file: %s\ncurrent_bytes: %d\ncurrent_lines: %d\ncurrent_sha256: %s", rel, report.Bytes, report.Lines, report.SHA256)
	start, end, excerpt := closestCurrentText(string(data), targetErr.Needle, 3)
	if excerpt != "" {
		fmt.Fprintf(&b, "\nnearby_current_text: lines %d-%d\n%s\nretry_hint: read path=%s offset=%d limit=%d, then retry with exact current text", start, end, excerpt, rel, start, end-start+1)
	} else {
		fmt.Fprintf(&b, "\nretry_hint: read path=%s with a narrow offset/limit, then retry against the current SHA-256 above", rel)
	}
	return errors.New(b.String())
}

func closestCurrentText(src, needle string, radius int) (int, int, string) {
	lines := strings.Split(normalizeToLF(src), "\n")
	if len(lines) == 0 {
		return 0, 0, ""
	}
	needleLine := ""
	for _, line := range strings.Split(normalizeToLF(needle), "\n") {
		if strings.TrimSpace(line) != "" {
			needleLine = strings.TrimSpace(line)
			break
		}
	}
	if needleLine == "" {
		return 0, 0, ""
	}
	needleLower := strings.ToLower(needleLine)
	bestIndex, bestScore := -1, 0
	needleTokens := tokenSet(needleLower)
	for i, line := range lines {
		lineLower := strings.ToLower(strings.TrimSpace(line))
		score := 0
		if strings.Contains(lineLower, needleLower) || strings.Contains(needleLower, lineLower) && lineLower != "" {
			score += 1000
		}
		for token := range tokenSet(lineLower) {
			if needleTokens[token] {
				score += 10 + len(token)
			}
		}
		for j := 0; j < len(lineLower) && j < len(needleLower) && lineLower[j] == needleLower[j]; j++ {
			score++
		}
		if score > bestScore {
			bestScore, bestIndex = score, i
		}
	}
	if bestIndex < 0 || bestScore == 0 {
		return 0, 0, ""
	}
	start := bestIndex - radius
	if start < 0 {
		start = 0
	}
	end := bestIndex + radius + 1
	if end > len(lines) {
		end = len(lines)
	}
	var b strings.Builder
	for i := start; i < end; i++ {
		line := lines[i]
		if len([]rune(line)) > 320 {
			line = string([]rune(line)[:319]) + "…"
		}
		fmt.Fprintf(&b, "%d | %s", i+1, line)
		if i+1 < end {
			b.WriteByte('\n')
		}
	}
	return start + 1, end, b.String()
}

func tokenSet(value string) map[string]bool {
	out := map[string]bool{}
	for _, field := range strings.FieldsFunc(value, func(r rune) bool {
		return !(r >= 'a' && r <= 'z') && !(r >= '0' && r <= '9') && r != '_'
	}) {
		if len(field) >= 3 {
			out[field] = true
		}
	}
	return out
}

// Models trained on other coding agents sometimes keep the host tool name but
// emit that agent's argument vocabulary. Accept the common Claude/Pi-style
// aliases without advertising them in the primary schema, so native calls stay
// simple while compatible providers do not enter a retry loop.
var strReplaceOldKeys = []string{
	"old", "oldText", "old_text", "oldString", "old_string",
	"search", "searchText", "search_text", "searchString", "search_string",
}

var strReplaceNewKeys = []string{
	"new", "newText", "new_text", "newString", "new_string",
	"replace", "replacement", "replaceText", "replace_text", "replaceString", "replace_string",
}

func strReplaceReceivedFields(args map[string]any) string {
	keys := make([]string, 0, len(args))
	for key := range args {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	if len(keys) == 0 {
		return "none"
	}
	return strings.Join(keys, ", ")
}

func strReplaceCompatibleString(values map[string]any, keys []string) (string, bool) {
	for _, key := range keys {
		value, ok := values[key]
		if !ok {
			continue
		}
		text, ok := value.(string)
		if ok {
			return text, true
		}
	}
	return "", false
}

func strReplacePair(values map[string]any) (oldText, newText string, oldOK, newOK bool) {
	oldText, oldOK = strReplaceCompatibleString(values, strReplaceOldKeys)
	newText, newOK = strReplaceCompatibleString(values, strReplaceNewKeys)
	return oldText, newText, oldOK, newOK
}

// collectEdits accepts Lilith's native {old,new} shape plus common aliases used
// by Claude/Pi-style agents. Some models serialize edits[] as a JSON string; pi
// tolerates that, so Lilith normalizes it before validating as well.
func collectEdits(args map[string]any) ([]editPair, error) {
	var rawList []any
	if raw, ok := args["edits"]; ok && raw != nil {
		switch value := raw.(type) {
		case []any:
			rawList = value
		case []map[string]any:
			rawList = make([]any, len(value))
			for i := range value {
				rawList[i] = value[i]
			}
		case string:
			if strings.TrimSpace(value) != "" {
				if err := json.Unmarshal([]byte(value), &rawList); err != nil {
					return nil, fmt.Errorf("`edits` is a string but is not a valid JSON array: %w", err)
				}
			}
		default:
			return nil, errors.New("`edits` must be an array of {old, new} objects")
		}
	}

	out := make([]editPair, 0, len(rawList))
	for i, item := range rawList {
		m, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("edits[%d] must be an object with `old` and `new` string fields", i)
		}
		old, newText, oldOK, newOK := strReplacePair(m)
		if !oldOK || !newOK {
			return nil, fmt.Errorf("edits[%d] must contain a target and replacement string (use old/new; compatible aliases are accepted). received fields: %s", i, strReplaceReceivedFields(m))
		}
		if old == "" {
			return nil, fmt.Errorf("edits[%d] target is empty. Use real current text as an anchor; to insert, repeat that anchor inside the replacement", i)
		}
		out = append(out, editPair{old: old, new: newText})
	}

	if len(out) == 0 {
		old, newText, oldOK, newOK := strReplacePair(args)
		if !oldOK || old == "" {
			return nil, fmt.Errorf("`old` must not be empty. Pass path plus old/new (aliases such as old_string/new_string are accepted) or a non-empty edits[] array. received fields: %s", strReplaceReceivedFields(args))
		}
		if !newOK {
			return nil, fmt.Errorf("str_replace requires an explicit replacement string. Pass new (it may be empty only for an intentional deletion) or a compatible alias such as new_string. received fields: %s", strReplaceReceivedFields(args))
		}
		out = append(out, editPair{old: old, new: newText})
	}
	return out, nil
}

type textReplacement struct {
	editIndex            int
	matchIndex, matchLen int
	newText              string
}

type lineSpan struct{ start, end int }

func detectLineEnding(content string) string {
	lf := strings.IndexByte(content, '\n')
	if lf < 0 {
		return "\n"
	}
	if lf > 0 && content[lf-1] == '\r' {
		return "\r\n"
	}
	return "\n"
}

func normalizeToLF(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	return strings.ReplaceAll(text, "\r", "\n")
}

func restoreLineEndings(text, ending string) string {
	if ending == "\r\n" {
		return strings.ReplaceAll(text, "\n", "\r\n")
	}
	return text
}

func stripUTF8BOM(content string) (string, string) {
	if strings.HasPrefix(content, "\uFEFF") {
		return "\uFEFF", strings.TrimPrefix(content, "\uFEFF")
	}
	return "", content
}

func splitLinesWithEndings(content string) []string {
	if content == "" {
		return nil
	}
	var lines []string
	for len(content) > 0 {
		i := strings.IndexByte(content, '\n')
		if i < 0 {
			lines = append(lines, content)
			break
		}
		lines = append(lines, content[:i+1])
		content = content[i+1:]
	}
	return lines
}

func lineSpans(content string) []lineSpan {
	lines := splitLinesWithEndings(content)
	out := make([]lineSpan, 0, len(lines))
	offset := 0
	for _, line := range lines {
		out = append(out, lineSpan{start: offset, end: offset + len(line)})
		offset += len(line)
	}
	return out
}

func replacementLineRange(lines []lineSpan, repl textReplacement) (int, int, error) {
	start, end := repl.matchIndex, repl.matchIndex+repl.matchLen
	startLine := -1
	for i, line := range lines {
		if start >= line.start && start < line.end {
			startLine = i
			break
		}
	}
	if startLine < 0 {
		return 0, 0, errors.New("replacement range is outside the base content")
	}
	endLine := startLine
	for endLine < len(lines) && lines[endLine].end < end {
		endLine++
	}
	if endLine >= len(lines) {
		return 0, 0, errors.New("replacement range is outside the base content")
	}
	return startLine, endLine + 1, nil
}

func applyTextReplacements(content string, replacements []textReplacement, offset int) string {
	out := content
	for i := len(replacements) - 1; i >= 0; i-- {
		r := replacements[i]
		idx := r.matchIndex - offset
		out = out[:idx] + r.newText + out[idx+r.matchLen:]
	}
	return out
}

// applyReplacementsPreservingUnchangedLines mirrors pi.dev's edit-diff logic.
// When fuzzy matching requires a normalized view, only lines touched by edits
// are rebuilt from that view; untouched lines retain their original bytes.
func applyReplacementsPreservingUnchangedLines(original, base string, replacements []textReplacement) (string, error) {
	originalLines := splitLinesWithEndings(original)
	baseLines := lineSpans(base)
	if len(originalLines) != len(baseLines) {
		return "", errors.New("cannot preserve unchanged lines because normalized content changed the line count")
	}
	type group struct {
		startLine, endLine int
		replacements       []textReplacement
	}
	sorted := append([]textReplacement(nil), replacements...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].matchIndex < sorted[j].matchIndex })
	var groups []group
	for _, repl := range sorted {
		startLine, endLine, err := replacementLineRange(baseLines, repl)
		if err != nil {
			return "", err
		}
		if len(groups) > 0 && startLine < groups[len(groups)-1].endLine {
			g := &groups[len(groups)-1]
			if endLine > g.endLine {
				g.endLine = endLine
			}
			g.replacements = append(g.replacements, repl)
			continue
		}
		groups = append(groups, group{startLine: startLine, endLine: endLine, replacements: []textReplacement{repl}})
	}

	var b strings.Builder
	originalLineIndex := 0
	for _, g := range groups {
		for _, line := range originalLines[originalLineIndex:g.startLine] {
			b.WriteString(line)
		}
		groupStart := baseLines[g.startLine].start
		groupEnd := baseLines[g.endLine-1].end
		b.WriteString(applyTextReplacements(base[groupStart:groupEnd], g.replacements, groupStart))
		originalLineIndex = g.endLine
	}
	for _, line := range originalLines[originalLineIndex:] {
		b.WriteString(line)
	}
	return b.String(), nil
}

func fuzzyFind(content, oldText string) (index, matchLen int, usedFuzzy, found bool) {
	if idx := strings.Index(content, oldText); idx >= 0 {
		return idx, len(oldText), false, true
	}
	fuzzyContent := normalizeFuzzy(content)
	fuzzyOld := normalizeFuzzy(oldText)
	if fuzzyOld == "" {
		return -1, 0, false, false
	}
	if idx := strings.Index(fuzzyContent, fuzzyOld); idx >= 0 {
		return idx, len(fuzzyOld), true, true
	}
	return -1, 0, false, false
}

func fuzzyOccurrenceCount(content, oldText string) int {
	oldText = normalizeFuzzy(oldText)
	if oldText == "" {
		return 0
	}
	return strings.Count(normalizeFuzzy(content), oldText)
}

// applyEdits applies replacements with modelkit/edit, the Go port of
// OpenCode's edit tool semantics: matching happens against the LF view the
// model sees (offsets mapped back to the source, so CRLF/mixed-ending files
// keep their bytes outside the edited region), with exact, typographic and
// trailing-whitespace match tiers and unique-match enforcement. Each edit is
// applied to the current content in order, preserving pi.dev's safety
// property that replacements are checked against the file as it exists at
// execution time. A prior read_files call is useful for the model but is not
// trusted as a freshness guarantee.
func applyEdits(src string, edits []editPair, rel string) (string, int, error) {
	bom, content := stripUTF8BOM(src)
	applied := 0
	for i, edit := range edits {
		if edit.old == "" {
			return "", 0, fmt.Errorf("edits[%d].old must not be empty in %s", i, rel)
		}
		if edit.old == edit.new {
			continue
		}
		out, _, err := mkedit.Apply(content, edit.old, edit.new, false)
		if err != nil {
			var ee *mkedit.Error
			if errors.As(err, &ee) {
				switch ee.Kind {
				case "not_found":
					return "", 0, &editTargetError{EditIndex: i, Kind: "not_found", Needle: edit.old, Rel: rel}
				case "ambiguous":
					return "", 0, &editTargetError{EditIndex: i, Kind: "ambiguous", Needle: edit.old, Occurrences: ee.Occurrences, Rel: rel}
				}
			}
			return "", 0, fmt.Errorf("edits[%d] in %s: %w", i, rel, err)
		}
		content = out
		applied++
	}
	if applied == 0 {
		return src, 0, nil
	}
	return bom + content, applied, nil
}

// normalizeFuzzy mirrors pi.dev's normalizeForFuzzyMatch: NFKC + smart quotes
// -> ASCII, Unicode dashes -> '-', special spaces -> ' ', trailing whitespace
// stripped per line.
func normalizeFuzzy(s string) string {
	s = norm.NFKC.String(s)
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimRight(line, " \t\r")
	}
	s = strings.Join(lines, "\n")
	replacer := strings.NewReplacer(
		"\u2018", "'", "\u2019", "'", "\u201A", "'", "\u201B", "'",
		"\u201C", "\"", "\u201D", "\"", "\u201E", "\"", "\u201F", "\"",
		"\u2010", "-", "\u2011", "-", "\u2012", "-", "\u2013", "-",
		"\u2014", "-", "\u2015", "-", "\u2212", "-",
		"\u00A0", " ", "\u202F", " ", "\u205F", " ", "\u3000", " ",
		"\u2002", " ", "\u2003", " ", "\u2004", " ", "\u2005", " ",
		"\u2006", " ", "\u2007", " ", "\u2008", " ", "\u2009", " ", "\u200A", " ",
	)
	return replacer.Replace(s)
}

// imageKind reports a short kind ("png", "jpg", …) for common image
// extensions, or "" otherwise. Used by read_files to avoid inlining binary
// bytes into the model context while still surfacing that the path IS an
// image (useful for the model to route the file to a viewer / diff tool).
func imageKind(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png":
		return "png"
	case ".jpg", ".jpeg":
		return "jpeg"
	case ".gif":
		return "gif"
	case ".webp":
		return "webp"
	case ".bmp":
		return "bmp"
	case ".tif", ".tiff":
		return "tiff"
	case ".svg":
		// SVG is text/XML — return "" so it gets inlined as text.
		return ""
	}
	return ""
}

// isBinary returns true when the first 8KiB of `data` contains a NUL byte or
// >30% non-printable bytes — a cheap heuristic that keeps read_files from
// dumping executables, archives, .wasm, etc. into the prompt.
func isBinary(data []byte) bool {
	n := len(data)
	if n > 8192 {
		n = 8192
	}
	nonPrint := 0
	for i := 0; i < n; i++ {
		b := data[i]
		if b == 0 {
			return true
		}
		if b < 0x09 || (b > 0x0D && b < 0x20) {
			nonPrint++
		}
	}
	return n > 0 && nonPrint*100/n > 30
}
