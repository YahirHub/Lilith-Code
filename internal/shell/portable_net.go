package shell

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	portablesh "github.com/YahirHub/go-portable-shell"
)

// Network and data handlers for the portable toolbox: curl and wget over
// net/http, and jq over an order-preserving JSON implementation. Requests
// use the sandbox's normal networking; there is no extra sandboxing layer.

const portableNetLimit = 64 << 20

func portableHTTPClient(follow bool) *http.Client {
	client := &http.Client{Timeout: 120 * time.Second}
	if !follow {
		client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		}
	}
	return client
}

// ---------- curl ----------

type curlOptions struct {
	url        string
	method     string
	data       string
	hasData    bool
	headers    []string
	outFile    string
	useRemote  bool
	silent     bool
	showError  bool
	fail       bool
	follow     bool
	userAgent  string
	maxTime    int
	headerOnly bool
}

func portableCurl(ctx context.Context, hc portableHandlerContext, args []string) error {
	var opts curlOptions
	for i := 0; i < len(args); i++ {
		a := args[i]
		next := func(label string) (string, error) {
			i++
			if i >= len(args) {
				return "", portableUsage(hc, "curl", label+" requires an argument")
			}
			return args[i], nil
		}
		switch {
		case a == "-o" || a == "--output":
			v, err := next("-o")
			if err != nil {
				return err
			}
			opts.outFile = v
		case strings.HasPrefix(a, "-o") && len(a) > 2:
			opts.outFile = a[2:]
		case a == "-O" || a == "--remote-name":
			opts.useRemote = true
		case a == "-L" || a == "--location":
			opts.follow = true
		case a == "-s" || a == "--silent":
			opts.silent = true
		case a == "-S" || a == "--show-error":
			opts.showError = true
		case a == "-f" || a == "--fail":
			opts.fail = true
		case a == "-I" || a == "--head":
			opts.headerOnly = true
			opts.method = "HEAD"
		case a == "-k" || a == "--insecure":
			return portableUsage(hc, "curl", "-k/--insecure is not supported in the portable subset (TLS verification stays on)")
		case a == "-X" || a == "--request":
			v, err := next("-X")
			if err != nil {
				return err
			}
			opts.method = strings.ToUpper(v)
		case strings.HasPrefix(a, "-X") && len(a) > 2:
			opts.method = strings.ToUpper(a[2:])
		case a == "-H" || a == "--header":
			v, err := next("-H")
			if err != nil {
				return err
			}
			opts.headers = append(opts.headers, v)
		case strings.HasPrefix(a, "-H") && len(a) > 2:
			opts.headers = append(opts.headers, a[2:])
		case a == "-d" || a == "--data" || a == "--data-raw" || a == "--data-binary":
			v, err := next("-d")
			if err != nil {
				return err
			}
			opts.data, opts.hasData = v, true
		case strings.HasPrefix(a, "-d") && len(a) > 2:
			opts.data, opts.hasData = a[2:], true
		case a == "-A" || a == "--user-agent":
			v, err := next("-A")
			if err != nil {
				return err
			}
			opts.userAgent = v
		case a == "--max-time":
			v, err := next("--max-time")
			if err != nil {
				return err
			}
			n, convErr := strconv.Atoi(v)
			if convErr != nil || n < 1 {
				return portableUsage(hc, "curl", "invalid --max-time value: "+v)
			}
			opts.maxTime = n
		case (strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && len(a) > 2 && a[1] != 'o' && a[1] != 'X' && a[1] != 'H' && a[1] != 'd' && a[1] != 'A'):
			// Common flag clusters such as -sSL or -fsSL.
			clusterOK := true
			for _, r := range a[1:] {
				switch r {
				case 's':
					opts.silent = true
				case 'S':
					opts.showError = true
				case 'f':
					opts.fail = true
				case 'L':
					opts.follow = true
				default:
					clusterOK = false
				}
			}
			if !clusterOK {
				return portableUsage(hc, "curl", "unsupported option: "+a)
			}
		case strings.HasPrefix(a, "-") && a != "-":
			return portableUsage(hc, "curl", "unsupported option: "+a+" (subset: -o, -O, -L, -H, -d, -X, -A, -I, -s, -S, -f, --max-time)")
		default:
			if opts.url != "" {
				return portableUsage(hc, "curl", "only one URL is supported in the portable subset")
			}
			opts.url = a
		}
	}
	if opts.url == "" {
		return portableUsage(hc, "curl", "no URL given")
	}
	if strings.HasPrefix(opts.data, "@") {
		return portableUsage(hc, "curl", "-d @file is not supported in the portable subset")
	}
	return curlExecute(ctx, hc, opts)
}

func curlFail(hc portableHandlerContext, opts curlOptions, code int, err error) error {
	if !opts.silent || opts.showError {
		fmt.Fprintf(hc.Stderr, "curl: %v\n", err)
	}
	return portablesh.ExitStatus(code)
}

func curlExecute(ctx context.Context, hc portableHandlerContext, opts curlOptions) error {
	method := opts.method
	if method == "" {
		if opts.hasData {
			method = "POST"
		} else {
			method = "GET"
		}
	}
	reqCtx := ctx
	if opts.maxTime > 0 {
		var cancel context.CancelFunc
		reqCtx, cancel = context.WithTimeout(ctx, time.Duration(opts.maxTime)*time.Second)
		defer cancel()
	}
	var body io.Reader
	if opts.hasData {
		body = strings.NewReader(opts.data)
	}
	req, err := http.NewRequestWithContext(reqCtx, method, opts.url, body)
	if err != nil {
		return curlFail(hc, opts, 3, err)
	}
	for _, h := range opts.headers {
		name, value, ok := strings.Cut(h, ":")
		if !ok || strings.TrimSpace(name) == "" {
			return portableUsage(hc, "curl", "malformed header (expected 'Name: value'): "+h)
		}
		req.Header.Set(strings.TrimSpace(name), strings.TrimSpace(value))
	}
	if opts.hasData && req.Header.Get("Content-Type") == "" {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if opts.userAgent != "" {
		req.Header.Set("User-Agent", opts.userAgent)
	}
	resp, err := portableHTTPClient(opts.follow).Do(req)
	if err != nil {
		return curlFail(hc, opts, 7, err)
	}
	defer resp.Body.Close()
	if opts.fail && resp.StatusCode >= 400 {
		io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		return curlFail(hc, opts, 22, fmt.Errorf("the requested URL returned error: %s", resp.Status))
	}
	outName := opts.outFile
	if opts.useRemote {
		parsed, perr := url.Parse(opts.url)
		if perr == nil {
			outName = filepath.Base(parsed.Path)
		}
		if outName == "" || outName == "." || outName == "/" {
			outName = "index.html"
		}
	}
	var out io.Writer = hc.Stdout
	var file *os.File
	if outName != "" {
		f, err := os.Create(resolvePortablePath(hc.Dir, outName))
		if err != nil {
			return portableIOError(hc, "curl", err)
		}
		file = f
		out = f
	}
	var writeErr error
	if opts.headerOnly {
		var sb strings.Builder
		fmt.Fprintf(&sb, "%s %s\n", resp.Proto, resp.Status)
		resp.Header.Write(&sb)
		sb.WriteString("\n")
		_, writeErr = io.WriteString(out, sb.String())
	} else {
		_, writeErr = copyWithContext(ctx, out, io.LimitReader(resp.Body, portableNetLimit))
	}
	if file != nil {
		if cerr := file.Close(); writeErr == nil {
			writeErr = cerr
		}
	}
	if writeErr != nil {
		return curlFail(hc, opts, 1, writeErr)
	}
	return nil
}

// ---------- wget ----------

func portableWget(ctx context.Context, hc portableHandlerContext, args []string) error {
	outFile := ""
	toStdout := false
	quiet := false
	urlStr := ""
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-O" || a == "--output-document":
			i++
			if i >= len(args) {
				return portableUsage(hc, "wget", "-O requires an argument")
			}
			outFile = args[i]
			if outFile == "-" {
				toStdout, outFile = true, ""
			}
		case strings.HasPrefix(a, "-O") && len(a) > 2:
			outFile = a[2:]
			if outFile == "-" {
				toStdout, outFile = true, ""
			}
		case a == "-q" || a == "--quiet":
			quiet = true
		case strings.HasPrefix(a, "-") && a != "-":
			return portableUsage(hc, "wget", "unsupported option: "+a+" (subset: -O, -q)")
		default:
			if urlStr != "" {
				return portableUsage(hc, "wget", "only one URL is supported in the portable subset")
			}
			urlStr = a
		}
	}
	if urlStr == "" {
		return portableUsage(hc, "wget", "no URL given")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, urlStr, nil)
	if err != nil {
		return portableIOError(hc, "wget", err)
	}
	resp, err := portableHTTPClient(true).Do(req)
	if err != nil {
		fmt.Fprintf(hc.Stderr, "wget: %v\n", err)
		return portablesh.ExitStatus(4)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		fmt.Fprintf(hc.Stderr, "wget: server returned %s\n", resp.Status)
		return portablesh.ExitStatus(8)
	}
	if !toStdout && outFile == "" {
		parsed, perr := url.Parse(urlStr)
		if perr == nil {
			outFile = filepath.Base(parsed.Path)
		}
		if outFile == "" || outFile == "." || outFile == "/" {
			outFile = "index.html"
		}
	}
	var out io.Writer = hc.Stdout
	var file *os.File
	if !toStdout {
		f, err := os.Create(resolvePortablePath(hc.Dir, outFile))
		if err != nil {
			return portableIOError(hc, "wget", err)
		}
		file = f
		out = f
		if !quiet {
			fmt.Fprintf(hc.Stderr, "Saving to: %s\n", outFile)
		}
	}
	_, copyErr := copyWithContext(ctx, out, io.LimitReader(resp.Body, portableNetLimit))
	if file != nil {
		if cerr := file.Close(); copyErr == nil {
			copyErr = cerr
		}
	}
	if copyErr != nil {
		fmt.Fprintf(hc.Stderr, "wget: %v\n", copyErr)
		return portablesh.ExitStatus(4)
	}
	return nil
}

// ---------- jq ----------

// jqObject preserves object key order, like real jq output.
type jqObject struct {
	pairs []jqPair
}

type jqPair struct {
	key string
	val any
}

func (o *jqObject) get(key string) (any, bool) {
	for _, p := range o.pairs {
		if p.key == key {
			return p.val, true
		}
	}
	return nil, false
}

func jqParseValue(dec *json.Decoder) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch t := tok.(type) {
	case json.Delim:
		switch t {
		case '{':
			obj := &jqObject{}
			for dec.More() {
				ktok, err := dec.Token()
				if err != nil {
					return nil, err
				}
				key, ok := ktok.(string)
				if !ok {
					return nil, fmt.Errorf("jq: expected an object key")
				}
				val, err := jqParseValue(dec)
				if err != nil {
					return nil, err
				}
				obj.pairs = append(obj.pairs, jqPair{key: key, val: val})
			}
			if _, err := dec.Token(); err != nil {
				return nil, err
			}
			return obj, nil
		case '[':
			arr := []any{}
			for dec.More() {
				val, err := jqParseValue(dec)
				if err != nil {
					return nil, err
				}
				arr = append(arr, val)
			}
			if _, err := dec.Token(); err != nil {
				return nil, err
			}
			return arr, nil
		}
		return nil, fmt.Errorf("jq: unexpected delimiter %q", string(t))
	case json.Number:
		return t, nil
	case string:
		return t, nil
	case bool:
		return t, nil
	case nil:
		return nil, nil
	case float64:
		return json.Number(strconv.FormatFloat(t, 'g', -1, 64)), nil
	}
	return nil, fmt.Errorf("jq: unsupported JSON value")
}

func jqWriteValue(sb *strings.Builder, v any, compact bool, depth int) {
	switch val := v.(type) {
	case nil:
		sb.WriteString("null")
	case bool:
		sb.WriteString(strconv.FormatBool(val))
	case json.Number:
		sb.WriteString(val.String())
	case string:
		sb.WriteString(strconv.Quote(val))
	case []any:
		if len(val) == 0 {
			sb.WriteString("[]")
			return
		}
		sb.WriteString("[")
		for i, el := range val {
			if i > 0 {
				sb.WriteString(",")
			}
			if !compact {
				sb.WriteString("\n" + strings.Repeat("  ", depth+1))
			}
			jqWriteValue(sb, el, compact, depth+1)
		}
		if !compact {
			sb.WriteString("\n" + strings.Repeat("  ", depth))
		}
		sb.WriteString("]")
	case *jqObject:
		if len(val.pairs) == 0 {
			sb.WriteString("{}")
			return
		}
		sb.WriteString("{")
		for i, p := range val.pairs {
			if i > 0 {
				sb.WriteString(",")
			}
			if !compact {
				sb.WriteString("\n" + strings.Repeat("  ", depth+1))
			}
			sb.WriteString(strconv.Quote(p.key))
			if compact {
				sb.WriteString(":")
			} else {
				sb.WriteString(": ")
			}
			jqWriteValue(sb, p.val, compact, depth+1)
		}
		if !compact {
			sb.WriteString("\n" + strings.Repeat("  ", depth))
		}
		sb.WriteString("}")
	}
}

func jqTypeName(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case json.Number:
		return "number"
	case string:
		return "string"
	case []any:
		return "array"
	case *jqObject:
		return "object"
	}
	return "unknown"
}

// Filter AST: a filter is comma-separated alternatives; each alternative is
// a pipe of terms; a term is a path of steps, a builtin, or a sub-filter.
type jqStep struct {
	kind string // "field", "index", "iter"
	name string
	idx  int
}

type jqTerm struct {
	steps    []jqStep
	builtin  string
	sub      *jqFilter
	optional bool
}

type jqPipeline []jqTerm

type jqFilter struct {
	alts []jqPipeline
}

type jqParser struct {
	s string
	i int
}

func (p *jqParser) skipWS() {
	for p.i < len(p.s) && (p.s[p.i] == ' ' || p.s[p.i] == '\t' || p.s[p.i] == '\n') {
		p.i++
	}
}

func (p *jqParser) parseFilter() (*jqFilter, error) {
	f := &jqFilter{}
	for {
		pipe, err := p.parsePipeline()
		if err != nil {
			return nil, err
		}
		f.alts = append(f.alts, pipe)
		p.skipWS()
		if p.i < len(p.s) && p.s[p.i] == ',' {
			p.i++
			continue
		}
		return f, nil
	}
}

func (p *jqParser) parsePipeline() (jqPipeline, error) {
	var pipe jqPipeline
	for {
		term, err := p.parseTerm()
		if err != nil {
			return nil, err
		}
		pipe = append(pipe, term)
		p.skipWS()
		if p.i < len(p.s) && p.s[p.i] == '|' {
			p.i++
			continue
		}
		return pipe, nil
	}
}

func jqIsIdentStart(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func jqIsIdentChar(c byte) bool {
	return jqIsIdentStart(c) || (c >= '0' && c <= '9')
}

func (p *jqParser) parseIdent() string {
	start := p.i
	for p.i < len(p.s) && jqIsIdentChar(p.s[p.i]) {
		p.i++
	}
	return p.s[start:p.i]
}

func (p *jqParser) parseBracket() (jqStep, error) {
	// p.s[p.i] == '['
	p.i++
	p.skipWS()
	if p.i < len(p.s) && p.s[p.i] == ']' {
		p.i++
		return jqStep{kind: "iter"}, nil
	}
	if p.i < len(p.s) && p.s[p.i] == '"' {
		start := p.i
		p.i++
		for p.i < len(p.s) && p.s[p.i] != '"' {
			if p.s[p.i] == '\\' {
				p.i++
			}
			p.i++
		}
		if p.i >= len(p.s) {
			return jqStep{}, fmt.Errorf("jq: unterminated string in brackets")
		}
		p.i++
		var key string
		if err := json.Unmarshal([]byte(p.s[start:p.i]), &key); err != nil {
			return jqStep{}, fmt.Errorf("jq: bad string in brackets: %v", err)
		}
		p.skipWS()
		if p.i >= len(p.s) || p.s[p.i] != ']' {
			return jqStep{}, fmt.Errorf("jq: expected ']' in filter")
		}
		p.i++
		return jqStep{kind: "field", name: key}, nil
	}
	start := p.i
	if p.i < len(p.s) && p.s[p.i] == '-' {
		p.i++
	}
	for p.i < len(p.s) && p.s[p.i] >= '0' && p.s[p.i] <= '9' {
		p.i++
	}
	if start == p.i || (p.s[start] == '-' && p.i == start+1) {
		return jqStep{}, fmt.Errorf("jq: unsupported bracket expression in the portable subset (only [n], [] and [\"key\"])")
	}
	n, err := strconv.Atoi(p.s[start:p.i])
	if err != nil {
		return jqStep{}, err
	}
	p.skipWS()
	if p.i >= len(p.s) || p.s[p.i] != ']' {
		return jqStep{}, fmt.Errorf("jq: slices and computed indices are not supported in the portable subset")
	}
	p.i++
	return jqStep{kind: "index", idx: n}, nil
}

var jqBuiltins = map[string]bool{
	"length": true, "keys": true, "values": true, "type": true,
	"empty": true, "tostring": true, "tonumber": true,
}

func (p *jqParser) parseTerm() (jqTerm, error) {
	p.skipWS()
	if p.i >= len(p.s) {
		return jqTerm{}, fmt.Errorf("jq: unexpected end of filter")
	}
	var term jqTerm
	c := p.s[p.i]
	switch {
	case c == '(':
		p.i++
		sub, err := p.parseFilter()
		if err != nil {
			return jqTerm{}, err
		}
		p.skipWS()
		if p.i >= len(p.s) || p.s[p.i] != ')' {
			return jqTerm{}, fmt.Errorf("jq: expected ')' in filter")
		}
		p.i++
		term.sub = sub
	case c == '.':
		p.i++
		// Path: .name, .[n], .[], ."key", then chained .name / [..] steps.
		for {
			if p.i < len(p.s) && p.s[p.i] == '[' {
				step, err := p.parseBracket()
				if err != nil {
					return jqTerm{}, err
				}
				term.steps = append(term.steps, step)
			} else if p.i < len(p.s) && jqIsIdentStart(p.s[p.i]) {
				term.steps = append(term.steps, jqStep{kind: "field", name: p.parseIdent()})
			} else if p.i < len(p.s) && p.s[p.i] == '"' {
				start := p.i
				p.i++
				for p.i < len(p.s) && p.s[p.i] != '"' {
					if p.s[p.i] == '\\' {
						p.i++
					}
					p.i++
				}
				if p.i >= len(p.s) {
					return jqTerm{}, fmt.Errorf("jq: unterminated string in filter")
				}
				p.i++
				var key string
				if err := json.Unmarshal([]byte(p.s[start:p.i]), &key); err != nil {
					return jqTerm{}, err
				}
				term.steps = append(term.steps, jqStep{kind: "field", name: key})
			} else {
				break // bare '.' identity
			}
			if p.i < len(p.s) && p.s[p.i] == '.' {
				p.i++
				continue
			}
			if p.i < len(p.s) && p.s[p.i] == '[' {
				continue
			}
			break
		}
	case jqIsIdentStart(c):
		name := p.parseIdent()
		if !jqBuiltins[name] {
			return jqTerm{}, fmt.Errorf("jq: function %q is not supported in the portable subset (supported: length, keys, values, type, empty, tostring, tonumber)", name)
		}
		term.builtin = name
	default:
		return jqTerm{}, fmt.Errorf("jq: unsupported syntax at %q in the portable subset", p.s[p.i:])
	}
	p.skipWS()
	if p.i < len(p.s) && p.s[p.i] == '?' {
		p.i++
		term.optional = true
	}
	return term, nil
}

func jqParseFilter(src string) (*jqFilter, error) {
	p := &jqParser{s: src}
	f, err := p.parseFilter()
	if err != nil {
		return nil, err
	}
	p.skipWS()
	if p.i != len(p.s) {
		return nil, fmt.Errorf("jq: trailing characters in filter: %q", p.s[p.i:])
	}
	return f, nil
}

func jqApplyStep(v any, step jqStep) ([]any, error) {
	switch step.kind {
	case "field":
		if v == nil {
			return []any{nil}, nil
		}
		obj, ok := v.(*jqObject)
		if !ok {
			return nil, fmt.Errorf("jq: cannot index %s with %q", jqTypeName(v), step.name)
		}
		val, found := obj.get(step.name)
		if !found {
			return []any{nil}, nil
		}
		return []any{val}, nil
	case "index":
		if v == nil {
			return []any{nil}, nil
		}
		arr, ok := v.([]any)
		if !ok {
			return nil, fmt.Errorf("jq: cannot index %s with a number", jqTypeName(v))
		}
		idx := step.idx
		if idx < 0 {
			idx += len(arr)
		}
		if idx < 0 || idx >= len(arr) {
			return []any{nil}, nil
		}
		return []any{arr[idx]}, nil
	case "iter":
		switch val := v.(type) {
		case []any:
			return append([]any{}, val...), nil
		case *jqObject:
			out := make([]any, 0, len(val.pairs))
			for _, pair := range val.pairs {
				out = append(out, pair.val)
			}
			return out, nil
		}
		return nil, fmt.Errorf("jq: cannot iterate over %s", jqTypeName(v))
	}
	return nil, fmt.Errorf("jq: unsupported path step")
}

func jqApplyBuiltin(v any, name string) ([]any, error) {
	switch name {
	case "empty":
		return nil, nil
	case "length":
		switch val := v.(type) {
		case nil:
			return []any{json.Number("0")}, nil
		case string:
			return []any{json.Number(strconv.Itoa(len([]rune(val))))}, nil
		case []any:
			return []any{json.Number(strconv.Itoa(len(val)))}, nil
		case *jqObject:
			return []any{json.Number(strconv.Itoa(len(val.pairs)))}, nil
		case json.Number:
			f, _ := val.Float64()
			if f < 0 {
				f = -f
			}
			return []any{json.Number(awkFormatNumber(f))}, nil
		}
		return nil, fmt.Errorf("jq: %s has no length", jqTypeName(v))
	case "keys":
		switch val := v.(type) {
		case *jqObject:
			keys := make([]any, 0, len(val.pairs))
			names := make([]string, 0, len(val.pairs))
			for _, pair := range val.pairs {
				names = append(names, pair.key)
			}
			sortStrings(names)
			for _, n := range names {
				keys = append(keys, n)
			}
			return []any{keys}, nil
		case []any:
			keys := make([]any, 0, len(val))
			for i := range val {
				keys = append(keys, json.Number(strconv.Itoa(i)))
			}
			return []any{keys}, nil
		}
		return nil, fmt.Errorf("jq: %s has no keys", jqTypeName(v))
	case "values":
		if v == nil {
			return nil, nil
		}
		return []any{v}, nil
	case "type":
		return []any{jqTypeName(v)}, nil
	case "tostring":
		if s, ok := v.(string); ok {
			return []any{s}, nil
		}
		var sb strings.Builder
		jqWriteValue(&sb, v, true, 0)
		return []any{sb.String()}, nil
	case "tonumber":
		if n, ok := v.(json.Number); ok {
			return []any{n}, nil
		}
		if s, ok := v.(string); ok {
			if _, err := strconv.ParseFloat(strings.TrimSpace(s), 64); err == nil {
				return []any{json.Number(strings.TrimSpace(s))}, nil
			}
		}
		return nil, fmt.Errorf("jq: cannot parse %s as a number", jqTypeName(v))
	}
	return nil, fmt.Errorf("jq: unsupported builtin %q", name)
}

func jqEvalTerm(v any, term jqTerm) ([]any, error) {
	var out []any
	var err error
	switch {
	case term.sub != nil:
		out, err = jqEvalFilter(v, term.sub)
	case term.builtin != "":
		out, err = jqApplyBuiltin(v, term.builtin)
	default:
		stream := []any{v}
		for _, step := range term.steps {
			var next []any
			for _, item := range stream {
				vals, stepErr := jqApplyStep(item, step)
				if stepErr != nil {
					err = stepErr
					break
				}
				next = append(next, vals...)
			}
			if err != nil {
				break
			}
			stream = next
		}
		out = stream
	}
	if err != nil {
		if term.optional {
			return nil, nil
		}
		return nil, err
	}
	return out, nil
}

func jqEvalFilter(input any, f *jqFilter) ([]any, error) {
	var results []any
	for _, pipe := range f.alts {
		stream := []any{input}
		for _, term := range pipe {
			var next []any
			for _, v := range stream {
				vals, err := jqEvalTerm(v, term)
				if err != nil {
					return nil, err
				}
				next = append(next, vals...)
			}
			stream = next
		}
		results = append(results, stream...)
	}
	return results, nil
}

func portableJq(ctx context.Context, hc portableHandlerContext, args []string) error {
	rawOut, compact, exitStatus, slurp, nullInput := false, false, false, false, false
	filterStr := ""
	var files []string
	for _, a := range args {
		switch {
		case a == "-r" || a == "--raw-output":
			rawOut = true
		case a == "-c" || a == "--compact-output":
			compact = true
		case a == "-e" || a == "--exit-status":
			exitStatus = true
		case a == "-s" || a == "--slurp":
			slurp = true
		case a == "-n" || a == "--null-input":
			nullInput = true
		case strings.HasPrefix(a, "-") && a != "-":
			return portableUsage(hc, "jq", "unsupported option: "+a+" (subset: -r, -c, -e, -s, -n)")
		default:
			if filterStr == "" {
				filterStr = a
			} else {
				files = append(files, a)
			}
		}
	}
	if filterStr == "" {
		return portableUsage(hc, "jq", "missing filter")
	}
	filter, err := jqParseFilter(filterStr)
	if err != nil {
		return portableUsage(hc, "jq", err.Error())
	}
	data, err := portableReadFiles(ctx, hc, "jq", files)
	if err != nil {
		return err
	}
	var inputs []any
	if nullInput {
		inputs = []any{nil}
	} else {
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.UseNumber()
		for {
			v, perr := jqParseValue(dec)
			if perr == io.EOF {
				break
			}
			if perr != nil {
				return portableIOError(hc, "jq", fmt.Errorf("parse error: %v", perr))
			}
			inputs = append(inputs, v)
		}
	}
	if slurp {
		arr := make([]any, len(inputs))
		copy(arr, inputs)
		inputs = []any{arr}
	}
	var out strings.Builder
	lastSet := false
	var lastVal any
	for _, input := range inputs {
		results, err := jqEvalFilter(input, filter)
		if err != nil {
			return portableUsage(hc, "jq", err.Error())
		}
		for _, r := range results {
			lastSet, lastVal = true, r
			if rawOut {
				if s, ok := r.(string); ok {
					out.WriteString(s + "\n")
					continue
				}
			}
			jqWriteValue(&out, r, compact, 0)
			out.WriteString("\n")
		}
	}
	if _, err := hc.Stdout.Write([]byte(out.String())); err != nil {
		return portableIOError(hc, "jq", err)
	}
	if exitStatus {
		if !lastSet || lastVal == nil {
			return portablesh.ExitStatus(1)
		}
		if b, ok := lastVal.(bool); ok && !b {
			return portablesh.ExitStatus(1)
		}
	}
	return nil
}
