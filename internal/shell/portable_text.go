package shell

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"

	portablesh "github.com/YahirHub/go-portable-shell"
)

// This file adds the classic text-processing commands to the portable Go
// toolbox: sed, sort, uniq, cut, tr, rev, xargs and diff (awk lives in
// portable_awk.go). Each handler implements a documented, bounded subset of
// the GNU tool; anything outside the subset fails with an explicit usage
// error instead of silently approximating another tool.

// portableInputLimit caps how much text a single toolbox command reads from
// files or stdin, matching the spirit of the existing bounded handlers.
const portableInputLimit = 64 << 20

// portableReadFiles concatenates the contents of files. An empty list (or a
// "-" entry) reads stdin. Read errors are reported in the usual toolbox
// style and abort the command with exit status 1.
func portableReadFiles(ctx context.Context, hc portableHandlerContext, cmdName string, files []string) ([]byte, error) {
	if len(files) == 0 {
		return readAllLimited(ctx, hc.Stdin, portableInputLimit)
	}
	var buf bytes.Buffer
	for _, name := range files {
		if name == "-" {
			data, err := readAllLimited(ctx, hc.Stdin, portableInputLimit)
			if err != nil {
				return nil, portableIOError(hc, cmdName, err)
			}
			buf.Write(data)
			continue
		}
		f, err := os.Open(resolvePortablePath(hc.Dir, name))
		if err != nil {
			fmt.Fprintf(hc.Stderr, "%s: %s: %v\n", cmdName, name, err)
			return nil, portablesh.ExitStatus(1)
		}
		data, readErr := readAllLimited(ctx, f, portableInputLimit)
		_ = f.Close()
		if readErr != nil {
			return nil, portableIOError(hc, cmdName, readErr)
		}
		buf.Write(data)
	}
	return buf.Bytes(), nil
}

// portableSplitLines splits data into lines without terminators. A trailing
// newline does not produce a phantom final line.
func portableSplitLines(data []byte) []string {
	if len(data) == 0 {
		return nil
	}
	lines := strings.Split(string(data), "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

func portableWriteLines(hc portableHandlerContext, lines []string) {
	for _, line := range lines {
		fmt.Fprintln(hc.Stdout, line)
	}
}

// ---------- sed ----------

// sedAddress is one address: a line number, `$` (last line) or a regex.
type sedAddress struct {
	kind byte // 'n' number, '$' last, 'r' regex
	num  int
	re   *regexp.Regexp
}

func (a *sedAddress) matches(line string, num int, last bool) bool {
	if a == nil {
		return true
	}
	switch a.kind {
	case 'n':
		return num == a.num
	case '$':
		return last
	case 'r':
		return a.re.MatchString(line)
	}
	return false
}

type sedCommand struct {
	a1, a2 *sedAddress
	op     byte // 's', 'd' or 'p'
	re     *regexp.Regexp
	repl   string
	flagG  bool
	flagP  bool
	nth    int
	active bool // range state, reset per input file
}

func (c *sedCommand) applies(line string, num int, last bool) bool {
	if c.a1 == nil {
		return true
	}
	if c.a2 == nil {
		return c.a1.matches(line, num, last)
	}
	if !c.active {
		if !c.a1.matches(line, num, last) {
			return false
		}
		c.active = true
		if c.a2.kind == 'n' && c.a2.num <= num {
			c.active = false
		}
		return true
	}
	if c.a2.matches(line, num, last) {
		c.active = false
	}
	return true
}

// parseSedScript parses the supported sed subset: commands separated by ';'
// or newlines, each an optional address or address range plus one of the
// commands s, d or p.
func parseSedScript(script string) ([]*sedCommand, error) {
	var cmds []*sedCommand
	i := 0
	skipSep := func() {
		for i < len(script) && (script[i] == ';' || script[i] == '\n' || script[i] == ' ' || script[i] == '\t' || script[i] == '\r') {
			i++
		}
	}
	parseAddr := func() (*sedAddress, error) {
		if i >= len(script) {
			return nil, nil
		}
		switch {
		case script[i] >= '0' && script[i] <= '9':
			j := i
			for j < len(script) && script[j] >= '0' && script[j] <= '9' {
				j++
			}
			n, err := strconv.Atoi(script[i:j])
			if err != nil {
				return nil, err
			}
			i = j
			return &sedAddress{kind: 'n', num: n}, nil
		case script[i] == '$':
			i++
			return &sedAddress{kind: '$'}, nil
		case script[i] == '/':
			pat, next, err := scanSedField(script, i+1, '/')
			if err != nil {
				return nil, err
			}
			i = next
			re, err := regexp.Compile(pat)
			if err != nil {
				return nil, fmt.Errorf("invalid address regex %q: %v", pat, err)
			}
			return &sedAddress{kind: 'r', re: re}, nil
		}
		return nil, nil
	}
	for {
		skipSep()
		if i >= len(script) {
			break
		}
		a1, err := parseAddr()
		if err != nil {
			return nil, err
		}
		var a2 *sedAddress
		if i < len(script) && script[i] == ',' {
			i++
			a2, err = parseAddr()
			if err != nil {
				return nil, err
			}
			if a2 == nil {
				return nil, fmt.Errorf("missing second address in range")
			}
		}
		for i < len(script) && (script[i] == ' ' || script[i] == '\t') {
			i++
		}
		if i >= len(script) {
			return nil, fmt.Errorf("missing command after address")
		}
		op := script[i]
		i++
		switch op {
		case 'd', 'p':
			cmds = append(cmds, &sedCommand{a1: a1, a2: a2, op: op})
		case 's':
			if i >= len(script) {
				return nil, fmt.Errorf("missing delimiter after s")
			}
			delim := script[i]
			if delim == '\\' || delim == '\n' || (delim >= 'a' && delim <= 'z') || (delim >= 'A' && delim <= 'Z') || (delim >= '0' && delim <= '9') {
				return nil, fmt.Errorf("invalid s delimiter %q", delim)
			}
			i++
			pat, next, err := scanSedField(script, i, delim)
			if err != nil {
				return nil, err
			}
			i = next
			repl, next2, err := scanSedField(script, i, delim)
			if err != nil {
				return nil, err
			}
			i = next2
			if pat == "" {
				return nil, fmt.Errorf("empty s pattern (regex reuse is outside the portable subset)")
			}
			cmd := &sedCommand{a1: a1, a2: a2, op: 's', repl: repl}
			ignoreCase := false
			for i < len(script) && script[i] != ';' && script[i] != '\n' {
				switch f := script[i]; {
				case f == 'g':
					cmd.flagG = true
				case f == 'p':
					cmd.flagP = true
				case f == 'i':
					ignoreCase = true
				case f >= '1' && f <= '9':
					cmd.nth = int(f - '0')
				case f == ' ' || f == '\t':
				default:
					return nil, fmt.Errorf("unsupported s flag %q (subset: g, i, p, 1-9)", f)
				}
				i++
			}
			if ignoreCase {
				pat = "(?i)" + pat
			}
			re, err := regexp.Compile(pat)
			if err != nil {
				return nil, fmt.Errorf("invalid s pattern %q: %v", pat, err)
			}
			cmd.re = re
			cmds = append(cmds, cmd)
		default:
			return nil, fmt.Errorf("unsupported sed command %q (subset: s, d, p)", op)
		}
	}
	if len(cmds) == 0 {
		return nil, fmt.Errorf("empty script")
	}
	return cmds, nil
}

// scanSedField reads until an unescaped delimiter, keeping backslash escapes
// verbatim for the regexp/replacement layers. It returns the field and the
// index just past the closing delimiter.
func scanSedField(s string, start int, delim byte) (string, int, error) {
	var b strings.Builder
	for i := start; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			b.WriteByte(s[i])
			b.WriteByte(s[i+1])
			i++
			continue
		}
		if s[i] == delim {
			return b.String(), i + 1, nil
		}
		b.WriteByte(s[i])
	}
	return "", 0, fmt.Errorf("unterminated sed field (delimiter %q)", delim)
}

func sedExpand(repl, line string, m []int) string {
	var b strings.Builder
	for i := 0; i < len(repl); i++ {
		switch ch := repl[i]; {
		case ch == '&':
			b.WriteString(line[m[0]:m[1]])
		case ch == '\\' && i+1 < len(repl):
			i++
			d := repl[i]
			switch {
			case d >= '1' && d <= '9':
				gi := int(d-'0') * 2
				if gi+1 < len(m) && m[gi] >= 0 {
					b.WriteString(line[m[gi]:m[gi+1]])
				}
			case d == '&':
				b.WriteByte('&')
			case d == 'n':
				b.WriteByte('\n')
			case d == '\\':
				b.WriteByte('\\')
			default:
				b.WriteByte(d)
			}
		default:
			b.WriteByte(ch)
		}
	}
	return b.String()
}

func sedSubstitute(c *sedCommand, line string) string {
	locs := c.re.FindAllStringSubmatchIndex(line, -1)
	if len(locs) == 0 {
		return line
	}
	var b strings.Builder
	lastEnd := 0
	for i, m := range locs {
		n := i + 1
		selected := false
		switch {
		case c.flagG && c.nth == 0:
			selected = true
		case c.flagG && c.nth > 0:
			selected = n >= c.nth
		case c.nth > 0:
			selected = n == c.nth
		default:
			selected = n == 1
		}
		if !selected {
			continue
		}
		b.WriteString(line[lastEnd:m[0]])
		b.WriteString(sedExpand(c.repl, line, m))
		lastEnd = m[1]
	}
	b.WriteString(line[lastEnd:])
	return b.String()
}

func sedRun(cmds []*sedCommand, lines []string, suppress bool) []string {
	for _, c := range cmds {
		c.active = false
	}
	var out []string
	for i, line := range lines {
		num := i + 1
		last := i == len(lines)-1
		cur := line
		deleted := false
		for _, c := range cmds {
			if !c.applies(cur, num, last) {
				continue
			}
			switch c.op {
			case 'd':
				deleted = true
			case 'p':
				out = append(out, cur)
			case 's':
				cur = sedSubstitute(c, cur)
				if c.flagP {
					out = append(out, cur)
				}
			}
			if deleted {
				break
			}
		}
		if !deleted && !suppress {
			out = append(out, cur)
		}
	}
	return out
}

func portableSed(ctx context.Context, hc portableHandlerContext, args []string) error {
	var scripts []string
	suppress, inPlace := false, false
	var files []string
	positionalScript := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-n":
			suppress = true
		case a == "-i":
			inPlace = true
		case a == "-e":
			i++
			if i >= len(args) {
				return portableUsage(hc, "sed", "-e requires an argument")
			}
			scripts = append(scripts, args[i])
		case strings.HasPrefix(a, "-e") && len(a) > 2:
			scripts = append(scripts, a[2:])
		case strings.HasPrefix(a, "-") && a != "-":
			ok := len(a) > 1
			for _, r := range a[1:] {
				switch r {
				case 'n':
					suppress = true
				case 'i':
					inPlace = true
				default:
					ok = false
				}
			}
			if !ok {
				return portableUsage(hc, "sed", "unsupported option: "+a+" (subset: -n, -i, -e)")
			}
		default:
			if len(scripts) == 0 && !positionalScript {
				scripts = append(scripts, a)
				positionalScript = true
			} else {
				files = append(files, a)
			}
		}
	}
	if len(scripts) == 0 {
		return portableUsage(hc, "sed", "no script given (subset: s///, d, p with optional line/$/regex addresses)")
	}
	cmds, err := parseSedScript(strings.Join(scripts, "\n"))
	if err != nil {
		return portableUsage(hc, "sed", err.Error())
	}
	if inPlace {
		if len(files) == 0 {
			return portableUsage(hc, "sed", "-i requires at least one file")
		}
		for _, name := range files {
			if name == "-" {
				return portableUsage(hc, "sed", "-i cannot edit stdin")
			}
			data, err := portableReadFiles(ctx, hc, "sed", []string{name})
			if err != nil {
				return err
			}
			out := sedRun(cmds, portableSplitLines(data), suppress)
			content := strings.Join(out, "\n")
			if len(out) > 0 && (len(data) == 0 || data[len(data)-1] == '\n') {
				content += "\n"
			}
			path := resolvePortablePath(hc.Dir, name)
			mode := os.FileMode(0o644)
			if info, statErr := os.Stat(path); statErr == nil {
				mode = info.Mode().Perm()
			}
			if err := os.WriteFile(path, []byte(content), mode); err != nil {
				return portableIOError(hc, "sed", err)
			}
		}
		return nil
	}
	if len(files) == 0 {
		files = []string{"-"}
	}
	for _, name := range files {
		data, err := portableReadFiles(ctx, hc, "sed", []string{name})
		if err != nil {
			return err
		}
		portableWriteLines(hc, sedRun(cmds, portableSplitLines(data), suppress))
	}
	return nil
}

// ---------- sort ----------

type sortKeySpec struct {
	startField int // 1-based
	startChar  int // 0-based byte offset inside the field, -1 = field start
	endField   int // 1-based, 0 = end of line
	endChar    int // 0-based, -1 = end of field
	numeric    *bool
	reverse    *bool
	fold       *bool
}

type sortOptions struct {
	numeric, reverse, fold, unique, stable bool
	sep                                    byte
	useSep                                 bool
	keys                                   []sortKeySpec
	output                                 string
}

func parseSortNumber(s string) float64 {
	s = strings.TrimLeft(s, " \t")
	end := 0
	if end < len(s) && (s[end] == '+' || s[end] == '-') {
		end++
	}
	digits := false
	for end < len(s) && s[end] >= '0' && s[end] <= '9' {
		end++
		digits = true
	}
	if end < len(s) && s[end] == '.' {
		end++
		for end < len(s) && s[end] >= '0' && s[end] <= '9' {
			end++
			digits = true
		}
	}
	if !digits {
		return 0
	}
	if end < len(s) && (s[end] == 'e' || s[end] == 'E') {
		j := end + 1
		if j < len(s) && (s[j] == '+' || s[j] == '-') {
			j++
		}
		k := j
		for k < len(s) && s[k] >= '0' && s[k] <= '9' {
			k++
		}
		if k > j {
			end = k
		}
	}
	v, err := strconv.ParseFloat(s[:end], 64)
	if err != nil {
		return 0
	}
	return v
}

// sortFieldsOf splits a line into fields and returns each field's start
// offset. With a separator byte the split is literal (empty fields count);
// otherwise fields are runs of non-blank characters.
func sortFieldsOf(line string, sep byte, useSep bool) (fields []string, starts []int) {
	if useSep {
		pos := 0
		for {
			idx := strings.IndexByte(line[pos:], sep)
			starts = append(starts, pos)
			if idx < 0 {
				fields = append(fields, line[pos:])
				break
			}
			fields = append(fields, line[pos:pos+idx])
			pos += idx + 1
		}
		return fields, starts
	}
	for i := 0; i < len(line); {
		for i < len(line) && (line[i] == ' ' || line[i] == '\t') {
			i++
		}
		if i >= len(line) {
			break
		}
		start := i
		for i < len(line) && line[i] != ' ' && line[i] != '\t' {
			i++
		}
		fields = append(fields, line[start:i])
		starts = append(starts, start)
	}
	return fields, starts
}

func sortKeyOf(line string, spec sortKeySpec, o sortOptions) string {
	if spec.startField <= 0 {
		return line
	}
	fields, starts := sortFieldsOf(line, o.sep, o.useSep)
	if spec.startField > len(fields) {
		return ""
	}
	start := starts[spec.startField-1]
	if spec.startChar > 0 {
		start += spec.startChar
		if start > len(line) {
			start = len(line)
		}
	}
	end := len(line)
	if spec.endField > 0 {
		if spec.endField > len(fields) {
			end = len(line)
		} else {
			fieldEnd := starts[spec.endField-1] + len(fields[spec.endField-1])
			end = fieldEnd
			if spec.endChar >= 0 {
				end = starts[spec.endField-1] + spec.endChar
				if end > fieldEnd {
					end = fieldEnd
				}
			}
		}
	}
	if end < start {
		end = start
	}
	return line[start:end]
}

func sortCompare(a, b string, numeric, fold bool) int {
	if fold {
		a = strings.ToUpper(a)
		b = strings.ToUpper(b)
	}
	if numeric {
		fa, fb := parseSortNumber(a), parseSortNumber(b)
		switch {
		case fa < fb:
			return -1
		case fa > fb:
			return 1
		}
		return 0
	}
	return strings.Compare(a, b)
}

func parseSortKeySpec(text string) (sortKeySpec, error) {
	spec := sortKeySpec{startChar: -1, endChar: -1}
	main := text
	// Trailing per-key modifiers (n, r, f, b) may follow the end position.
	for len(main) > 0 {
		last := main[len(main)-1]
		if last == 'n' || last == 'r' || last == 'f' || last == 'b' {
			v := true
			switch last {
			case 'n':
				spec.numeric = &v
			case 'r':
				spec.reverse = &v
			case 'f':
				spec.fold = &v
			}
			main = main[:len(main)-1]
			continue
		}
		break
	}
	parsePos := func(p string) (field, char int, err error) {
		char = -1
		num := p
		if dot := strings.IndexByte(p, '.'); dot >= 0 {
			num = p[:dot]
			c, cerr := strconv.Atoi(p[dot+1:])
			if cerr != nil || c < 0 {
				return 0, -1, fmt.Errorf("invalid key position %q", p)
			}
			char = c
		}
		f, ferr := strconv.Atoi(num)
		if ferr != nil || f < 1 {
			return 0, -1, fmt.Errorf("invalid key position %q", p)
		}
		return f, char, nil
	}
	if comma := strings.IndexByte(main, ','); comma >= 0 {
		f, c, err := parsePos(main[:comma])
		if err != nil {
			return spec, err
		}
		spec.startField, spec.startChar = f, c
		f, c, err = parsePos(main[comma+1:])
		if err != nil {
			return spec, err
		}
		spec.endField, spec.endChar = f, c
		return spec, nil
	}
	f, c, err := parsePos(main)
	if err != nil {
		return spec, err
	}
	spec.startField, spec.startChar = f, c
	return spec, nil
}

func portableSort(ctx context.Context, hc portableHandlerContext, args []string) error {
	var o sortOptions
	var files []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		valueArg := func(letter byte) (string, bool, error) {
			idx := strings.IndexByte(a, letter)
			if idx >= 0 && idx+1 < len(a) {
				return a[idx+1:], true, nil
			}
			if i+1 < len(args) {
				i++
				return args[i], true, nil
			}
			return "", false, fmt.Errorf("sort: option -%c requires an argument", letter)
		}
		if a == "--" {
			files = append(files, args[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "-") && a != "-" {
			if strings.HasPrefix(a, "--") {
				return portableUsage(hc, "sort", "long options are outside the portable subset: "+a)
			}
			consumed := false
			for j := 1; j < len(a); j++ {
				switch a[j] {
				case 'n':
					o.numeric = true
				case 'r':
					o.reverse = true
				case 'f':
					o.fold = true
				case 'u':
					o.unique = true
				case 's':
					o.stable = true
				case 'b':
					// Ignoring leading blanks is the natural key behavior here.
				case 'k', 't', 'o':
					v, _, err := valueArg(a[j])
					if err != nil {
						return portableUsage(hc, "sort", err.Error())
					}
					switch a[j] {
					case 'k':
						spec, err := parseSortKeySpec(v)
						if err != nil {
							return portableUsage(hc, "sort", err.Error())
						}
						o.keys = append(o.keys, spec)
					case 't':
						if len(v) != 1 {
							return portableUsage(hc, "sort", "-t separator must be a single character")
						}
						o.sep, o.useSep = v[0], true
					case 'o':
						o.output = v
					}
					consumed = true
					j = len(a)
				default:
					return portableUsage(hc, "sort", "unsupported option: -"+string(a[j])+" (subset: -n -r -f -u -s -b -k -t -o)")
				}
				_ = consumed
			}
			continue
		}
		files = append(files, a)
	}
	data, err := portableReadFiles(ctx, hc, "sort", files)
	if err != nil {
		return err
	}
	lines := portableSplitLines(data)
	type sortItem struct {
		line string
		keys []string
	}
	items := make([]sortItem, len(lines))
	for i, line := range lines {
		item := sortItem{line: line}
		if len(o.keys) == 0 {
			item.keys = []string{line}
		} else {
			for _, spec := range o.keys {
				item.keys = append(item.keys, sortKeyOf(line, spec, o))
			}
		}
		items[i] = item
	}
	keyCmp := func(x, y sortItem) int {
		specs := o.keys
		for ki := range x.keys {
			numeric, reverse, fold := o.numeric, o.reverse, o.fold
			if ki < len(specs) {
				if specs[ki].numeric != nil {
					numeric = *specs[ki].numeric
				}
				if specs[ki].reverse != nil {
					reverse = *specs[ki].reverse
				}
				if specs[ki].fold != nil {
					fold = *specs[ki].fold
				}
			}
			c := sortCompare(x.keys[ki], y.keys[ki], numeric, fold)
			if reverse {
				c = -c
			}
			if c != 0 {
				return c
			}
		}
		return 0
	}
	sort.SliceStable(items, func(i, j int) bool {
		c := keyCmp(items[i], items[j])
		if c != 0 {
			return c < 0
		}
		if o.stable || o.unique {
			return false
		}
		c = strings.Compare(items[i].line, items[j].line)
		if o.reverse {
			c = -c
		}
		return c < 0
	})
	out := make([]string, 0, len(items))
	var prev *sortItem
	for i := range items {
		if o.unique && prev != nil && keyCmp(*prev, items[i]) == 0 {
			continue
		}
		out = append(out, items[i].line)
		copy := items[i]
		prev = &copy
	}
	if o.output != "" {
		content := strings.Join(out, "\n")
		if len(out) > 0 {
			content += "\n"
		}
		if err := os.WriteFile(resolvePortablePath(hc.Dir, o.output), []byte(content), 0o644); err != nil {
			return portableIOError(hc, "sort", err)
		}
		return nil
	}
	portableWriteLines(hc, out)
	return nil
}

// ---------- uniq ----------

func uniqCompareKey(line string, skipFields, skipChars int, fold bool) string {
	rest := line
	for f := 0; f < skipFields; f++ {
		rest = strings.TrimLeft(rest, " \t")
		idx := strings.IndexAny(rest, " \t")
		if idx < 0 {
			return ""
		}
		rest = rest[idx:]
	}
	rest = strings.TrimLeft(rest, " \t")
	if skipChars > 0 {
		if skipChars >= len(rest) {
			return ""
		}
		rest = rest[skipChars:]
	}
	if fold {
		rest = strings.ToUpper(rest)
	}
	return rest
}

func portableUniq(ctx context.Context, hc portableHandlerContext, args []string) error {
	countFlag, dupOnly, uniqOnly, fold := false, false, false, false
	skipFields, skipChars := 0, 0
	var positional []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") && a != "-" && len(positional) == 0 {
			if strings.HasPrefix(a, "--") {
				return portableUsage(hc, "uniq", "long options are outside the portable subset: "+a)
			}
			bad := false
			for j := 1; j < len(a); j++ {
				switch a[j] {
				case 'c':
					countFlag = true
				case 'd':
					dupOnly = true
				case 'u':
					uniqOnly = true
				case 'i':
					fold = true
				case 'f', 's':
					var v string
					if j+1 < len(a) {
						v = a[j+1:]
					} else if i+1 < len(args) {
						i++
						v = args[i]
					} else {
						return portableUsage(hc, "uniq", "option -"+string(a[j])+" requires an argument")
					}
					n, err := strconv.Atoi(v)
					if err != nil || n < 0 {
						return portableUsage(hc, "uniq", "invalid count: "+v)
					}
					if a[j] == 'f' {
						skipFields = n
					} else {
						skipChars = n
					}
					j = len(a)
				default:
					bad = true
				}
				if bad {
					break
				}
			}
			if bad {
				return portableUsage(hc, "uniq", "unsupported option in "+a+" (subset: -c -d -u -i -f -s)")
			}
			continue
		}
		positional = append(positional, a)
	}
	if len(positional) > 2 {
		return portableUsage(hc, "uniq", "expected at most input and output files")
	}
	var data []byte
	var err error
	if len(positional) >= 1 {
		data, err = portableReadFiles(ctx, hc, "uniq", positional[:1])
	} else {
		data, err = portableReadFiles(ctx, hc, "uniq", nil)
	}
	if err != nil {
		return err
	}
	lines := portableSplitLines(data)
	var out []string
	emit := func(line string, count int) {
		if dupOnly && count < 2 {
			return
		}
		if uniqOnly && count != 1 {
			return
		}
		if countFlag {
			out = append(out, fmt.Sprintf("%7d %s", count, line))
		} else {
			out = append(out, line)
		}
	}
	for i := 0; i < len(lines); {
		j := i + 1
		key := uniqCompareKey(lines[i], skipFields, skipChars, fold)
		for j < len(lines) && uniqCompareKey(lines[j], skipFields, skipChars, fold) == key {
			j++
		}
		emit(lines[i], j-i)
		i = j
	}
	if len(positional) == 2 {
		content := strings.Join(out, "\n")
		if len(out) > 0 {
			content += "\n"
		}
		if err := os.WriteFile(resolvePortablePath(hc.Dir, positional[1]), []byte(content), 0o644); err != nil {
			return portableIOError(hc, "uniq", err)
		}
		return nil
	}
	portableWriteLines(hc, out)
	return nil
}

// ---------- cut ----------

type cutRange struct{ lo, hi int } // hi < 0 means open-ended

func parseCutList(text string) ([]cutRange, error) {
	if text == "" {
		return nil, fmt.Errorf("empty list")
	}
	var ranges []cutRange
	for _, item := range strings.Split(text, ",") {
		switch {
		case strings.HasPrefix(item, "-"):
			hi, err := strconv.Atoi(item[1:])
			if err != nil || hi < 1 {
				return nil, fmt.Errorf("invalid list item %q", item)
			}
			ranges = append(ranges, cutRange{lo: 1, hi: hi})
		case strings.HasSuffix(item, "-"):
			lo, err := strconv.Atoi(strings.TrimSuffix(item, "-"))
			if err != nil || lo < 1 {
				return nil, fmt.Errorf("invalid list item %q", item)
			}
			ranges = append(ranges, cutRange{lo: lo, hi: -1})
		case strings.Contains(item, "-"):
			parts := strings.SplitN(item, "-", 2)
			lo, err1 := strconv.Atoi(parts[0])
			hi, err2 := strconv.Atoi(parts[1])
			if err1 != nil || err2 != nil || lo < 1 || hi < lo {
				return nil, fmt.Errorf("invalid list item %q", item)
			}
			ranges = append(ranges, cutRange{lo: lo, hi: hi})
		default:
			n, err := strconv.Atoi(item)
			if err != nil || n < 1 {
				return nil, fmt.Errorf("invalid list item %q", item)
			}
			ranges = append(ranges, cutRange{lo: n, hi: n})
		}
	}
	return ranges, nil
}

func cutSelected(pos int, ranges []cutRange) bool {
	for _, r := range ranges {
		if pos >= r.lo && (r.hi < 0 || pos <= r.hi) {
			return true
		}
	}
	return false
}

func portableCut(ctx context.Context, hc portableHandlerContext, args []string) error {
	delim := "\t"
	var fieldList, charList string
	suppress := false
	var files []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-s":
			suppress = true
		case a == "-d" || a == "-f" || a == "-c":
			i++
			if i >= len(args) {
				return portableUsage(hc, "cut", a+" requires an argument")
			}
			switch a {
			case "-d":
				delim = args[i]
			case "-f":
				fieldList = args[i]
			case "-c":
				charList = args[i]
			}
		case strings.HasPrefix(a, "-d"):
			delim = a[2:]
		case strings.HasPrefix(a, "-f"):
			fieldList = a[2:]
		case strings.HasPrefix(a, "-c"):
			charList = a[2:]
		case strings.HasPrefix(a, "-") && a != "-":
			return portableUsage(hc, "cut", "unsupported option: "+a+" (subset: -d, -f, -c, -s)")
		default:
			files = append(files, a)
		}
	}
	if (fieldList == "") == (charList == "") {
		return portableUsage(hc, "cut", "exactly one of -f or -c is required")
	}
	listText := fieldList
	if charList != "" {
		listText = charList
	}
	ranges, err := parseCutList(listText)
	if err != nil {
		return portableUsage(hc, "cut", err.Error())
	}
	data, err := portableReadFiles(ctx, hc, "cut", files)
	if err != nil {
		return err
	}
	var out []string
	for _, line := range portableSplitLines(data) {
		if charList != "" {
			runes := []rune(line)
			var picked []rune
			for pos, r := range runes {
				if cutSelected(pos+1, ranges) {
					picked = append(picked, r)
				}
			}
			out = append(out, string(picked))
			continue
		}
		if !strings.Contains(line, delim) {
			if !suppress {
				out = append(out, line)
			}
			continue
		}
		fields := strings.Split(line, delim)
		var picked []string
		for pos, f := range fields {
			if cutSelected(pos+1, ranges) {
				picked = append(picked, f)
			}
		}
		out = append(out, strings.Join(picked, delim))
	}
	portableWriteLines(hc, out)
	return nil
}

// ---------- tr ----------

// trExpandSet expands a tr set specification: ranges (a-z), POSIX classes
// ([:upper:] and friends) and backslash escapes.
func trExpandSet(spec string) ([]byte, error) {
	classes := map[string]string{
		"upper":  "ABCDEFGHIJKLMNOPQRSTUVWXYZ",
		"lower":  "abcdefghijklmnopqrstuvwxyz",
		"digit":  "0123456789",
		"alpha":  "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz",
		"alnum":  "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz",
		"space":  " \t\n\v\f\r",
		"blank":  " \t",
		"xdigit": "0123456789ABCDEFabcdef",
		"punct":  "!\"#$%&'()*+,-./:;<=>?@[\\]^_`{|}~",
		"print":  "",
		"cntrl":  "",
	}
	for c := 32; c <= 126; c++ {
		classes["print"] += string(byte(c))
	}
	for c := 0; c < 32; c++ {
		classes["cntrl"] += string(byte(c))
	}
	classes["cntrl"] += string(byte(127))
	var out []byte
	readUnit := func(i int) (byte, int, error) {
		if spec[i] == '\\' && i+1 < len(spec) {
			switch e := spec[i+1]; e {
			case 'n':
				return '\n', i + 2, nil
			case 't':
				return '\t', i + 2, nil
			case 'r':
				return '\r', i + 2, nil
			case '0':
				return 0, i + 2, nil
			default:
				return e, i + 2, nil
			}
		}
		return spec[i], i + 1, nil
	}
	for i := 0; i < len(spec); {
		if strings.HasPrefix(spec[i:], "[:") {
			end := strings.Index(spec[i:], ":]")
			if end < 0 {
				return nil, fmt.Errorf("unterminated character class in set %q", spec)
			}
			name := spec[i+2 : i+end]
			members, ok := classes[name]
			if !ok {
				return nil, fmt.Errorf("unknown character class %q", name)
			}
			out = append(out, members...)
			i += end + 2
			continue
		}
		lo, next, err := readUnit(i)
		if err != nil {
			return nil, err
		}
		if next < len(spec) && spec[next] == '-' && next+1 < len(spec) {
			hi, after, err := readUnit(next + 1)
			if err != nil {
				return nil, err
			}
			if hi < lo {
				return nil, fmt.Errorf("invalid range %q in set", spec[i:after])
			}
			for c := lo; ; c++ {
				out = append(out, c)
				if c == hi {
					break
				}
			}
			i = after
			continue
		}
		out = append(out, lo)
		i = next
	}
	return out, nil
}

func trByteSet(items []byte) map[byte]bool {
	set := make(map[byte]bool, len(items))
	for _, b := range items {
		set[b] = true
	}
	return set
}

func portableTr(ctx context.Context, hc portableHandlerContext, args []string) error {
	deleteFlag, squeezeFlag, complementFlag, truncateFlag := false, false, false, false
	var sets []string
	for _, a := range args {
		if strings.HasPrefix(a, "-") && a != "-" && len(sets) == 0 {
			bad := false
			for _, r := range a[1:] {
				switch r {
				case 'd':
					deleteFlag = true
				case 's':
					squeezeFlag = true
				case 'c', 'C':
					complementFlag = true
				case 't':
					truncateFlag = true
				default:
					bad = true
				}
			}
			if bad {
				return portableUsage(hc, "tr", "unsupported option in "+a+" (subset: -d, -s, -c, -t)")
			}
			continue
		}
		sets = append(sets, a)
	}
	if len(sets) == 0 || len(sets) > 2 {
		return portableUsage(hc, "tr", "expected one or two sets")
	}
	if deleteFlag && len(sets) == 2 && !squeezeFlag {
		return portableUsage(hc, "tr", "two sets with -d require -s (delete + squeeze)")
	}
	if !deleteFlag && len(sets) == 1 && !squeezeFlag {
		return portableUsage(hc, "tr", "translation requires two sets")
	}
	set1, err := trExpandSet(sets[0])
	if err != nil {
		return portableUsage(hc, "tr", err.Error())
	}
	var set2 []byte
	if len(sets) == 2 {
		set2, err = trExpandSet(sets[1])
		if err != nil {
			return portableUsage(hc, "tr", err.Error())
		}
	}
	data, err := readAllLimited(ctx, hc.Stdin, portableInputLimit)
	if err != nil {
		return portableIOError(hc, "tr", err)
	}
	if complementFlag {
		inSet := trByteSet(set1)
		var comp []byte
		for b := 0; b < 256; b++ {
			if !inSet[byte(b)] {
				comp = append(comp, byte(b))
			}
		}
		set1 = comp
	}
	out := data
	if deleteFlag {
		del := trByteSet(set1)
		kept := out[:0]
		for _, b := range out {
			if !del[b] {
				kept = append(kept, b)
			}
		}
		out = kept
	} else if len(sets) == 2 {
		from := set1
		to := set2
		if truncateFlag && len(from) > len(to) {
			from = from[:len(to)]
		}
		mapping := make(map[byte]byte, len(from))
		for i, b := range from {
			repl := to[len(to)-1]
			if i < len(to) {
				repl = to[i]
			}
			mapping[b] = repl
		}
		for i, b := range out {
			if repl, ok := mapping[b]; ok {
				out[i] = repl
			}
		}
	}
	if squeezeFlag {
		var squeezeSet map[byte]bool
		switch {
		case deleteFlag && len(sets) == 2:
			squeezeSet = trByteSet(set2)
		case !deleteFlag && len(sets) == 2:
			squeezeSet = trByteSet(set2)
		default:
			squeezeSet = trByteSet(set1)
		}
		squeezed := out[:0]
		var prev byte
		for i, b := range out {
			if i > 0 && b == prev && squeezeSet[b] {
				continue
			}
			squeezed = append(squeezed, b)
			prev = b
		}
		out = squeezed
	}
	_, err = hc.Stdout.Write(out)
	return portableIOError(hc, "tr", err)
}

// ---------- rev ----------

func portableRev(ctx context.Context, hc portableHandlerContext, args []string) error {
	for _, a := range args {
		if strings.HasPrefix(a, "-") && a != "-" {
			return portableUsage(hc, "rev", "rev takes no options in the portable subset")
		}
	}
	data, err := portableReadFiles(ctx, hc, "rev", args)
	if err != nil {
		return err
	}
	var out []string
	for _, line := range portableSplitLines(data) {
		runes := []rune(line)
		for i, j := 0, len(runes)-1; i < j; i, j = i+1, j-1 {
			runes[i], runes[j] = runes[j], runes[i]
		}
		out = append(out, string(runes))
	}
	portableWriteLines(hc, out)
	return nil
}

// ---------- xargs ----------

func xargsTokenize(s string) ([]string, error) {
	var items []string
	var cur strings.Builder
	inToken := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			if inToken {
				items = append(items, cur.String())
				cur.Reset()
				inToken = false
			}
		case c == '\\':
			if i+1 >= len(s) {
				return nil, fmt.Errorf("trailing backslash in xargs input")
			}
			i++
			cur.WriteByte(s[i])
			inToken = true
		case c == '\'' || c == '"':
			quote := c
			inToken = true
			closed := false
			for i++; i < len(s); i++ {
				if s[i] == quote {
					closed = true
					break
				}
				if quote == '"' && s[i] == '\\' && i+1 < len(s) && (s[i+1] == '"' || s[i+1] == '\\') {
					i++
				}
				cur.WriteByte(s[i])
			}
			if !closed {
				return nil, fmt.Errorf("unterminated quote in xargs input")
			}
		default:
			cur.WriteByte(c)
			inToken = true
		}
	}
	if inToken {
		items = append(items, cur.String())
	}
	return items, nil
}

// xargsQuoteArg renders one argv entry as a portable-shell word so xargs
// can re-dispatch the built command line through a full runner (builtins,
// native executables, Go handlers and the disabled set all apply, exactly
// as if the user had typed the command).
func xargsQuoteArg(arg string) string {
	if arg == "" {
		return "''"
	}
	safe := true
	for _, r := range arg {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("_@%+=:,./-", r)) {
			safe = false
			break
		}
	}
	if safe {
		return arg
	}
	return "'" + strings.ReplaceAll(arg, "'", `'"'"'`) + "'"
}

func xargsRunChild(ctx context.Context, hc portableHandlerContext, argv []string) int {
	if len(argv) == 0 {
		return 0
	}
	parts := make([]string, len(argv))
	for i, arg := range argv {
		parts[i] = xargsQuoteArg(arg)
	}
	runner, err := portablesh.New(portablesh.Config{
		Dir:    hc.Dir,
		Env:    hc.Env,
		Stdin:  bytes.NewReader(nil),
		Stdout: hc.Stdout,
		Stderr: hc.Stderr,
		Handler: func(hctx context.Context, cmd portablesh.Command) (bool, error) {
			if hc.SkillRT != nil {
				return portableCommandFallbackRT(hctx, cmd, hc.SkillRT)
			}
			return portableCommandFallbackDisabled(hctx, cmd, hc.Disabled)
		},
	})
	if err != nil {
		fmt.Fprintf(hc.Stderr, "xargs: %v\n", err)
		return 1
	}
	runErr := runner.Run(ctx, strings.Join(parts, " "))
	if runErr == nil {
		return 0
	}
	if status, ok := portablesh.Status(runErr); ok {
		return status
	}
	fmt.Fprintf(hc.Stderr, "xargs: %s: %v\n", argv[0], runErr)
	return 1
}

func portableXargs(ctx context.Context, hc portableHandlerContext, args []string) error {
	nulSep := false
	noRunIfEmpty := false
	echo := false
	maxArgs := 0
	repl := ""
	var delim byte
	useDelim := false
	var fixed []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if len(fixed) > 0 {
			fixed = append(fixed, a)
			continue
		}
		switch {
		case a == "-0":
			nulSep = true
		case a == "-r":
			noRunIfEmpty = true
		case a == "-t":
			echo = true
		case a == "-n" || strings.HasPrefix(a, "-n") && len(a) > 2:
			v := a[2:]
			if a == "-n" {
				i++
				if i >= len(args) {
					return portableUsage(hc, "xargs", "-n requires an argument")
				}
				v = args[i]
			}
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 {
				return portableUsage(hc, "xargs", "invalid -n value: "+v)
			}
			maxArgs = n
		case a == "-I" || strings.HasPrefix(a, "-I"):
			repl = a[2:]
			if a == "-I" {
				i++
				if i >= len(args) {
					return portableUsage(hc, "xargs", "-I requires an argument")
				}
				repl = args[i]
			}
			if repl == "" {
				return portableUsage(hc, "xargs", "empty -I replacement string")
			}
		case a == "-d" || strings.HasPrefix(a, "-d") && len(a) > 2:
			v := a[2:]
			if a == "-d" {
				i++
				if i >= len(args) {
					return portableUsage(hc, "xargs", "-d requires an argument")
				}
				v = args[i]
			}
			if len(v) != 1 {
				return portableUsage(hc, "xargs", "-d delimiter must be a single character")
			}
			delim, useDelim = v[0], true
		case strings.HasPrefix(a, "-") && a != "-":
			return portableUsage(hc, "xargs", "unsupported option: "+a+" (subset: -0, -n, -I, -d, -r, -t)")
		default:
			fixed = append(fixed, a)
		}
	}
	if len(fixed) == 0 {
		fixed = []string{"echo"}
	}
	data, err := readAllLimited(ctx, hc.Stdin, portableInputLimit)
	if err != nil {
		return portableIOError(hc, "xargs", err)
	}
	var items []string
	switch {
	case repl != "":
		for _, line := range portableSplitLines(data) {
			line = strings.TrimLeft(line, " \t")
			if line != "" {
				items = append(items, line)
			}
		}
	case nulSep:
		for _, part := range strings.Split(string(data), "\x00") {
			if part != "" {
				items = append(items, part)
			}
		}
	case useDelim:
		for _, part := range strings.Split(string(data), string(delim)) {
			if part != "" {
				items = append(items, part)
			}
		}
	default:
		tokens, err := xargsTokenize(string(data))
		if err != nil {
			return portableUsage(hc, "xargs", err.Error())
		}
		items = tokens
	}
	worst := 0
	run := func(argv []string) {
		if echo {
			fmt.Fprintf(hc.Stderr, "+ %s\n", strings.Join(argv, " "))
		}
		code := xargsRunChild(ctx, hc, argv)
		switch {
		case code == 127:
			worst = 127
		case code != 0 && worst != 127:
			worst = 123
		}
	}
	if len(items) == 0 {
		if !noRunIfEmpty {
			run(fixed)
		}
	} else if repl != "" {
		for _, item := range items {
			argv := make([]string, len(fixed))
			for k, fa := range fixed {
				argv[k] = strings.ReplaceAll(fa, repl, item)
			}
			run(argv)
		}
	} else {
		batch := maxArgs
		if batch <= 0 {
			batch = len(items)
		}
		for start := 0; start < len(items); start += batch {
			end := start + batch
			if end > len(items) {
				end = len(items)
			}
			argv := append(append([]string{}, fixed...), items[start:end]...)
			run(argv)
		}
	}
	if worst != 0 {
		return portablesh.ExitStatus(worst)
	}
	return nil
}

// ---------- diff ----------

type diffOp struct {
	kind byte // ' ', '-', '+'
	line string
	aIdx int // 0-based index into a (for ' ' and '-')
	bIdx int // 0-based index into b (for ' ' and '+')
}

func diffScript(a, b []string) ([]diffOp, error) {
	if (len(a)+1)*(len(b)+1) > 30_000_000 {
		return nil, fmt.Errorf("files too large for the portable diff subset (%d x %d lines)", len(a), len(b))
	}
	n, m := len(a), len(b)
	dp := make([][]int, n+1)
	for i := range dp {
		dp[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if a[i] == b[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}
	var ops []diffOp
	i, j := 0, 0
	for i < n && j < m {
		switch {
		case a[i] == b[j]:
			ops = append(ops, diffOp{kind: ' ', line: a[i], aIdx: i, bIdx: j})
			i++
			j++
		case dp[i+1][j] >= dp[i][j+1]:
			ops = append(ops, diffOp{kind: '-', line: a[i], aIdx: i, bIdx: j})
			i++
		default:
			ops = append(ops, diffOp{kind: '+', line: b[j], aIdx: i, bIdx: j})
			j++
		}
	}
	for ; i < n; i++ {
		ops = append(ops, diffOp{kind: '-', line: a[i], aIdx: i, bIdx: j})
	}
	for ; j < m; j++ {
		ops = append(ops, diffOp{kind: '+', line: b[j], aIdx: i, bIdx: j})
	}
	return ops, nil
}

func diffRange(start, count int) string {
	// GNU prints the line before for empty ranges and omits ",1".
	dispStart := start
	if count == 0 {
		dispStart = start - 1
	}
	if count == 1 {
		return strconv.Itoa(dispStart)
	}
	return fmt.Sprintf("%d,%d", dispStart, count)
}

func portableDiff(ctx context.Context, hc portableHandlerContext, args []string) error {
	contextLines := 3
	var files []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-u":
			// Unified is the only output format in the subset.
		case a == "-U":
			i++
			if i >= len(args) {
				return portableUsage(hc, "diff", "-U requires an argument")
			}
			n, err := strconv.Atoi(args[i])
			if err != nil || n < 0 {
				return portableUsage(hc, "diff", "invalid -U value: "+args[i])
			}
			contextLines = n
		case strings.HasPrefix(a, "-U") && len(a) > 2:
			n, err := strconv.Atoi(a[2:])
			if err != nil || n < 0 {
				return portableUsage(hc, "diff", "invalid -U value: "+a)
			}
			contextLines = n
		case strings.HasPrefix(a, "-") && a != "-":
			return portableUsage(hc, "diff", "unsupported option: "+a+" (subset: -u, -U n; unified output only)")
		default:
			files = append(files, a)
		}
	}
	if len(files) != 2 {
		return portableUsage(hc, "diff", "expected exactly two files to compare")
	}
	readSide := func(name string) ([]string, string, error) {
		data, err := portableReadFiles(ctx, hc, "diff", []string{name})
		if err != nil {
			return nil, "", err
		}
		stamp := ""
		if name != "-" {
			if info, statErr := os.Stat(resolvePortablePath(hc.Dir, name)); statErr == nil {
				stamp = info.ModTime().Format("2006-01-02 15:04:05.999999999 -0700")
			}
		}
		return portableSplitLines(data), stamp, nil
	}
	aLines, aStamp, err := readSide(files[0])
	if err != nil {
		return err
	}
	bLines, bStamp, err := readSide(files[1])
	if err != nil {
		return err
	}
	ops, err := diffScript(aLines, bLines)
	if err != nil {
		return portableUsage(hc, "diff", err.Error())
	}
	hasChange := false
	for _, op := range ops {
		if op.kind != ' ' {
			hasChange = true
			break
		}
	}
	if !hasChange {
		return nil
	}
	var out strings.Builder
	header := func(prefix, label, stamp string) {
		out.WriteString(prefix + " " + label)
		if stamp != "" {
			out.WriteString("\t" + stamp)
		}
		out.WriteString("\n")
	}
	header("---", files[0], aStamp)
	header("+++", files[1], bStamp)
	for start := 0; start < len(ops); {
		// Find the next change, then grow the hunk by the context radius,
		// merging nearby change groups.
		idx := start
		for idx < len(ops) && ops[idx].kind == ' ' {
			idx++
		}
		if idx >= len(ops) {
			break
		}
		hunkStart := idx - contextLines
		if hunkStart < start {
			hunkStart = start
		}
		lastChange := idx
		for k := idx; k < len(ops); k++ {
			if ops[k].kind != ' ' {
				lastChange = k
			}
		}
		hunkEnd := lastChange + contextLines + 1
		if hunkEnd > len(ops) {
			hunkEnd = len(ops)
		}
		// Merge: if a later change group starts within the context window,
		// the loop above already extended to the final change; hunks are
		// emitted one per contiguous region separated by > 2*context
		// unchanged lines. Recompute end by scanning for a gap.
		hunkEnd = idx + 1
		lastChange = idx
		for k := idx + 1; k < len(ops); k++ {
			if ops[k].kind != ' ' {
				if k-lastChange > 2*contextLines+1 {
					break
				}
				lastChange = k
			}
		}
		hunkEnd = lastChange + contextLines + 1
		if hunkEnd > len(ops) {
			hunkEnd = len(ops)
		}
		aCount, bCount := 0, 0
		for k := hunkStart; k < hunkEnd; k++ {
			if ops[k].kind != '+' {
				aCount++
			}
			if ops[k].kind != '-' {
				bCount++
			}
		}
		aStart := ops[hunkStart].aIdx + 1
		bStart := ops[hunkStart].bIdx + 1
		fmt.Fprintf(&out, "@@ -%s +%s @@\n", diffRange(aStart, aCount), diffRange(bStart, bCount))
		for k := hunkStart; k < hunkEnd; k++ {
			out.WriteByte(ops[k].kind)
			out.WriteString(ops[k].line)
			out.WriteString("\n")
		}
		start = hunkEnd
	}
	fmt.Fprint(hc.Stdout, out.String())
	return portablesh.ExitStatus(1)
}
