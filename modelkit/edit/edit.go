// Package edit implements exact find-and-replace file editing with the
// semantics of OpenCode's edit tool (packages/core/src/tool/plugin/edit.ts):
//
//   - matching happens against the LF view a reader shows the model, with
//     offsets mapped back to the source, so CRLF and mixed-ending files
//     match and keep their bytes outside the edited region;
//   - three match tiers, in order: exact, typographic-normalized (curly
//     quotes, Unicode dashes, special spaces), and per-line trailing
//     whitespace-insensitive;
//   - without ReplaceAll the target must match exactly once;
//   - replacement lines inherit the line endings of the region they replace
//     (LCS alignment), so mixed files stay mixed;
//   - a miss produces a hint: either "newString is already in the file" or
//     the closest numbered lines, voted by whitespace-insensitive line
//     matches — so a small model can retry without re-reading the file.
package edit

import (
	"fmt"
	"sort"
	"strings"
	"unicode"
)

// Error is a typed edit failure. Hint, when non-empty, carries the
// model-actionable miss hint.
type Error struct {
	Kind        string // "identical", "empty", "not_found", "ambiguous", "unchanged"
	Message     string
	Hint        string
	Occurrences int // for Kind == "ambiguous": how many matches were found
}

func (e *Error) Error() string {
	if e.Hint != "" {
		return e.Message + "\n\n" + e.Hint
	}
	return e.Message
}

const crlf = "\r\n"

// Apply replaces oldString with newString in content and returns the new
// content and the number of replacements applied.
func Apply(content, oldString, newString string, replaceAll bool) (string, int, error) {
	if oldString == newString {
		return "", 0, &Error{Kind: "identical", Message: "No changes to apply: oldString and newString are identical."}
	}
	if oldString == "" {
		return "", 0, &Error{Kind: "empty", Message: "oldString must not be empty. Use write to create or overwrite a file."}
	}

	// Strings differing only in \r ask to change line endings themselves:
	// apply to the exact bytes. Every other edit matches the LF view.
	endingsOnly := strings.ReplaceAll(oldString, "\r", "") == strings.ReplaceAll(newString, "\r", "")
	var matches []match
	var replace func(match) string
	if endingsOnly {
		src := []rune(content)
		matches = findOccurrences(src, []rune(oldString))
		replace = func(match) string { return newString }
	} else {
		matches, replace = matchView(content, oldString, newString)
	}

	if len(matches) == 0 {
		hint := ""
		if !endingsOnly {
			hint = missHint(content, oldString, newString)
		}
		return "", 0, &Error{
			Kind:    "not_found",
			Message: "Could not find oldString in the file. It must match exactly, including whitespace and indentation.",
			Hint:    hint,
		}
	}
	if len(matches) > 1 && !replaceAll {
		return "", 0, &Error{
			Kind:        "ambiguous",
			Occurrences: len(matches),
			Message:     fmt.Sprintf("Found %d matches for oldString, but expected exactly one. Add more surrounding context to make oldString unique, or set replaceAll to true to replace every occurrence.", len(matches)),
		}
	}

	selected := matches
	if !replaceAll {
		selected = matches[:1]
	}
	runes := []rune(content)
	// Apply from the end backwards so offsets stay valid.
	for i := len(selected) - 1; i >= 0; i-- {
		m := selected[i]
		rep := []rune(replace(m))
		next := make([]rune, 0, len(runes)-(m.end-m.start)+len(rep))
		next = append(next, runes[:m.start]...)
		next = append(next, rep...)
		next = append(next, runes[m.end:]...)
		runes = next
	}
	result := string(runes)
	if result == content {
		return "", 0, &Error{Kind: "unchanged", Message: "No changes to apply: the edit leaves the file unchanged. Line endings follow the file; to change them, write \\r explicitly in oldString or newString."}
	}
	return result, len(selected), nil
}

// match is a [start,end) span in source rune offsets.
type match struct{ start, end int }

// matchView matches against the LF view and returns matches in source rune
// offsets plus the region-aware replacement builder.
func matchView(source, oldString, newString string) ([]match, func(match) string) {
	src := []rune(source)
	// Build LF view + positions (in view coords) of newlines born from CRLF.
	view := make([]rune, 0, len(src))
	removed := []int{}
	for i := 0; i < len(src); i++ {
		if src[i] == '\r' && i+1 < len(src) && src[i+1] == '\n' {
			removed = append(removed, len(view))
			view = append(view, '\n')
			i++
			continue
		}
		view = append(view, src[i])
	}
	fileEnding := lineEnding(source, "\n")
	search := lfRunes(oldString)
	replacement := lfString(newString)

	exact := findOccurrences(view, search)
	found := exact
	if len(found) == 0 {
		found = findOccurrences(normalizeRunes(view), normalizeRunes(search))
	}
	if len(found) == 0 {
		found = findLineOccurrences(view, search)
	}
	matches := make([]match, len(found))
	for i, m := range found {
		matches[i] = match{
			start: m.start + countBefore(removed, m.start),
			end:   m.end + countBefore(removed, m.end),
		}
	}
	replace := func(m match) string {
		region := string(src[m.start:m.end])
		return withRegionEndings(region, replacement, lineEnding(region, fileEnding))
	}
	return matches, replace
}

func lfRunes(s string) []rune  { return []rune(lfString(s)) }
func lfString(s string) string { return strings.ReplaceAll(s, crlf, "\n") }

func findOccurrences(content, search []rune) []match {
	var result []match
	if len(search) == 0 {
		return result
	}
	for offset := 0; offset+len(search) <= len(content); {
		idx := indexRunes(content, search, offset)
		if idx < 0 {
			break
		}
		result = append(result, match{start: idx, end: idx + len(search)})
		offset = idx + len(search)
	}
	return result
}

func indexRunes(haystack, needle []rune, from int) int {
	for i := from; i+len(needle) <= len(haystack); i++ {
		ok := true
		for j := range needle {
			if haystack[i+j] != needle[j] {
				ok = false
				break
			}
		}
		if ok {
			return i
		}
	}
	return -1
}

// normalizeForMatch maps typographic variants to ASCII, one rune to one
// rune, so offsets are preserved.
func normalizeRune(r rune) rune {
	switch r {
	case '‘', '’', '‚', '‛':
		return '\''
	case '“', '”', '„', '‟':
		return '"'
	case '‐', '‑', '‒', '–', '—', '―', '−':
		return '-'
	case ' ', ' ', ' ', '　',
		' ', ' ', ' ', ' ', ' ', ' ', ' ', ' ', ' ':
		return ' '
	}
	return r
}

func normalizeRunes(in []rune) []rune {
	out := make([]rune, len(in))
	for i, r := range in {
		out[i] = normalizeRune(r)
	}
	return out
}

func normalizeString(s string) string { return string(normalizeRunes([]rune(s))) }

func trimEndRunes(in []rune) []rune {
	end := len(in)
	for end > 0 && unicode.IsSpace(in[end-1]) {
		end--
	}
	return in[:end]
}

// findLineOccurrences matches whole lines, comparing with trailing
// whitespace ignored (after typographic normalization).
func findLineOccurrences(content, search []rune) []match {
	trailingNewline := len(search) > 0 && search[len(search)-1] == '\n'
	expected := splitRunesLines(search)
	if trailingNewline {
		expected = expected[:len(expected)-1]
	}
	if len(expected) == 0 {
		return nil
	}
	type lineInfo struct {
		start, end int
		text       []rune
		contentEnd int
		newline    bool
	}
	var lines []lineInfo
	for i := 0; i < len(content); {
		j := i
		for j < len(content) && content[j] != '\n' {
			j++
		}
		hasNL := j < len(content)
		end := j
		if hasNL {
			end = j + 1
		}
		text := content[i:j]
		contentEnd := i + len(text)
		if len(text) > 0 && text[len(text)-1] == '\r' {
			contentEnd--
		}
		lines = append(lines, lineInfo{start: i, end: end, text: text, contentEnd: contentEnd, newline: hasNL})
		i = end
	}
	var candidates []match
	for idx := 0; idx+len(expected) <= len(lines); idx++ {
		ok := true
		for k := 0; k < len(expected); k++ {
			a := normalizeRunes(trimEndRunes(lines[idx+k].text))
			b := normalizeRunes(trimEndRunes(expected[k]))
			if string(a) != string(b) {
				ok = false
				break
			}
		}
		if !ok {
			continue
		}
		last := lines[idx+len(expected)-1]
		if trailingNewline && !last.newline {
			continue
		}
		end := last.contentEnd
		if trailingNewline {
			end = last.end
		}
		candidates = append(candidates, match{start: lines[idx].start, end: end})
	}
	// Drop overlapping candidates, keeping the earliest.
	var result []match
	for _, c := range candidates {
		overlap := false
		for _, m := range result {
			if m.end > c.start && m.start < c.end {
				overlap = true
				break
			}
		}
		if !overlap {
			result = append(result, c)
		}
	}
	return result
}

func splitRunesLines(in []rune) [][]rune {
	var lines [][]rune
	start := 0
	for i, r := range in {
		if r == '\n' {
			lines = append(lines, in[start:i])
			start = i + 1
		}
	}
	lines = append(lines, in[start:])
	return lines
}

// lineEnding returns the dominant line ending of text, or fallback on a tie
// or when there are no line endings.
func lineEnding(text, fallback string) string {
	crlfCount := strings.Count(text, crlf)
	lfCount := strings.Count(text, "\n") - crlfCount
	if crlfCount == lfCount {
		return fallback
	}
	if crlfCount > lfCount {
		return crlf
	}
	return "\n"
}

// withRegionEndings joins the replacement's lines with the line endings of
// the matched source region: lines kept or replaced in place reuse their
// counterpart's ending; only extra lines take fallback.
func withRegionEndings(region, replacement, fallback string) string {
	before, endings := splitKeepingEndings(region)
	after := strings.Split(replacement, "\n")
	key := func(line string) string { return normalizeString(string(trimEndRunes([]rune(line)))) }
	beforeKeys := make([]string, len(before))
	for i, l := range before {
		beforeKeys[i] = key(l)
	}
	afterKeys := make([]string, len(after))
	for i, l := range after {
		afterKeys[i] = key(l)
	}
	source := alignLines(beforeKeys, afterKeys)
	var b strings.Builder
	for i, line := range after {
		b.WriteString(line)
		if i == len(after)-1 {
			break
		}
		ending := fallback
		if i < len(source) && source[i] >= 0 && source[i] < len(endings) {
			ending = endings[source[i]]
		}
		b.WriteString(ending)
	}
	return b.String()
}

func splitKeepingEndings(s string) (lines []string, endings []string) {
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			lineEnd := i
			ending := "\n"
			if i > start && s[i-1] == '\r' {
				lineEnd = i - 1
				ending = crlf
			}
			lines = append(lines, s[start:lineEnd])
			endings = append(endings, ending)
			start = i + 1
		}
	}
	lines = append(lines, s[start:])
	return lines, endings
}

// alignLines: for each line of after, the index of the before line it keeps
// (LCS) or, between kept lines, the line it takes the place of; -1 when there
// is no counterpart.
func alignLines(before, after []string) []int {
	width := len(after) + 1
	table := make([]uint32, (len(before)+1)*width)
	for i := len(before) - 1; i >= 0; i-- {
		for j := len(after) - 1; j >= 0; j-- {
			if before[i] == after[j] {
				table[i*width+j] = table[(i+1)*width+j+1] + 1
			} else if table[(i+1)*width+j] > table[i*width+j+1] {
				table[i*width+j] = table[(i+1)*width+j]
			} else {
				table[i*width+j] = table[i*width+j+1]
			}
		}
	}
	result := make([]int, len(after))
	for i := range result {
		result[i] = -1
	}
	var gapBefore, gapAfter []int
	flush := func() {
		for k, j := range gapAfter {
			if k < len(gapBefore) {
				result[j] = gapBefore[k]
			}
		}
		gapBefore = gapBefore[:0]
		gapAfter = gapAfter[:0]
	}
	i, j := 0, 0
	for i < len(before) && j < len(after) {
		if before[i] == after[j] {
			flush()
			result[j] = i
			i++
			j++
			continue
		}
		if table[(i+1)*width+j] >= table[i*width+j+1] {
			gapBefore = append(gapBefore, i)
			i++
		} else {
			gapAfter = append(gapAfter, j)
			j++
		}
	}
	for ; i < len(before); i++ {
		gapBefore = append(gapBefore, i)
	}
	for ; j < len(after); j++ {
		gapAfter = append(gapAfter, j)
	}
	flush()
	return result
}

const hintLines = 12
const hintLineLength = 200

// missHint builds the retry hint for a miss: newString already present, or
// the closest numbered lines voted by whitespace-insensitive line matches.
func missHint(source, oldString, newString string) string {
	view := lfString(source)
	replacement := lfString(newString)
	if len([]rune(strings.TrimSpace(replacement))) >= 20 &&
		strings.Contains(normalizeString(view), normalizeString(replacement)) {
		return "newString is already in the file, so this edit may already be applied."
	}
	key := func(line string) string {
		return strings.Join(strings.Fields(normalizeString(line)), " ")
	}
	distinct := func(line string) bool {
		for _, r := range line {
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				return true
			}
		}
		return false
	}
	lines := strings.Split(view, "\n")
	search := strings.Split(lfString(oldString), "\n")
	positions := map[string][]int{}
	for idx, line := range lines {
		v := key(line)
		if !distinct(v) {
			continue
		}
		positions[v] = append(positions[v], idx)
	}
	votes := map[int]int{}
	wanted := 0
	for offset, line := range search {
		v := key(line)
		if !distinct(v) {
			continue
		}
		wanted++
		for _, idx := range positions[v] {
			votes[idx-offset]++
		}
	}
	bestStart, bestCount := 0, 0
	for start, count := range votes {
		if count > bestCount {
			bestStart, bestCount = start, count
		}
	}
	if bestCount == 0 || bestCount*2 < wanted {
		return ""
	}
	var matched []int
	for offset, line := range search {
		v := key(line)
		idx := bestStart + offset
		if v != "" && idx >= 0 && idx < len(lines) && key(lines[idx]) == v {
			matched = append(matched, idx)
		}
	}
	if len(matched) == 0 {
		return ""
	}
	from := matched[0]
	to := matched[len(matched)-1] + 1
	if to > from+hintLines {
		to = from + hintLines
	}
	var b strings.Builder
	b.WriteString("The closest lines in the file:")
	for idx := from; idx < to && idx < len(lines); idx++ {
		line := lines[idx]
		if r := []rune(line); len(r) > hintLineLength {
			line = string(r[:hintLineLength]) + "…"
		}
		fmt.Fprintf(&b, "\n%d: %s", idx+1, line)
	}
	return b.String()
}

// countBefore returns the number of sorted positions strictly before offset.
func countBefore(positions []int, offset int) int {
	return sort.Search(len(positions), func(i int) bool { return positions[i] >= offset })
}
