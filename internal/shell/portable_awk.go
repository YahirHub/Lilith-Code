package shell

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// awk implements a documented awk subset: BEGIN/END blocks, regex and
// expression patterns, print/printf, fields $0..$NF, NR/NF/FNR, FS/OFS/ORS,
// comparison/arithmetic/logical operators, string functions (length,
// substr, index, split, tolower, toupper, sprintf, gsub, sub, match) and
// if/for/while statements. Unsupported constructs (user functions, arrays
// beyond split results, getline, nextfile, system calls) produce an
// explicit error instead of a silent approximation.

// ---------- lexer ----------

type awkToken struct {
	typ string // "num", "str", "id", "op", "re", "eof"
	s   string
	f   float64
}

func awkLex(src string) ([]awkToken, error) {
	var toks []awkToken
	isDigit := func(c byte) bool { return c >= '0' && c <= '9' }
	isAlpha := func(c byte) bool { return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') }
	prevOperand := false // last token can end an operand (decides / as regex vs divide)
	i := 0
	for i < len(src) {
		c := src[i]
		if c == ' ' || c == '\t' || c == '\r' {
			i++
			continue
		}
		if c == '#' {
			for i < len(src) && src[i] != '\n' {
				i++
			}
			continue
		}
		if c == '\n' || c == ';' {
			toks = append(toks, awkToken{typ: "op", s: ";"})
			prevOperand = false
			i++
			continue
		}
		if isDigit(c) || (c == '.' && i+1 < len(src) && isDigit(src[i+1])) {
			j := i
			seenDot := false
			for j < len(src) && (isDigit(src[j]) || (src[j] == '.' && !seenDot)) {
				if src[j] == '.' {
					seenDot = true
				}
				j++
			}
			if j < len(src) && (src[j] == 'e' || src[j] == 'E') {
				k := j + 1
				if k < len(src) && (src[k] == '+' || src[k] == '-') {
					k++
				}
				if k < len(src) && isDigit(src[k]) {
					for k < len(src) && isDigit(src[k]) {
						k++
					}
					j = k
				}
			}
			text := src[i:j]
			f, err := strconv.ParseFloat(text, 64)
			if err != nil {
				return nil, fmt.Errorf("awk: bad number %q", text)
			}
			toks = append(toks, awkToken{typ: "num", s: text, f: f})
			prevOperand = true
			i = j
			continue
		}
		if c == '"' {
			var sb strings.Builder
			closed := false
			for i++; i < len(src); i++ {
				if src[i] == '"' {
					closed = true
					i++
					break
				}
				if src[i] == '\\' && i+1 < len(src) {
					i++
					switch src[i] {
					case 'n':
						sb.WriteByte('\n')
					case 't':
						sb.WriteByte('\t')
					case 'r':
						sb.WriteByte('\r')
					case '\\':
						sb.WriteByte('\\')
					case '"':
						sb.WriteByte('"')
					default:
						sb.WriteByte('\\')
						sb.WriteByte(src[i])
					}
					continue
				}
				sb.WriteByte(src[i])
			}
			if !closed {
				return nil, fmt.Errorf("awk: unterminated string literal")
			}
			toks = append(toks, awkToken{typ: "str", s: sb.String()})
			prevOperand = true
			continue
		}
		if isAlpha(c) {
			j := i
			for j < len(src) && (isAlpha(src[j]) || isDigit(src[j])) {
				j++
			}
			toks = append(toks, awkToken{typ: "id", s: src[i:j]})
			prevOperand = true
			i = j
			continue
		}
		if c == '/' && !prevOperand {
			var sb strings.Builder
			closed := false
			inClass := false
			for i++; i < len(src); i++ {
				ch := src[i]
				if ch == '[' {
					inClass = true
				}
				if ch == ']' {
					inClass = false
				}
				if ch == '/' && !inClass {
					closed = true
					i++
					break
				}
				if ch == '\\' && i+1 < len(src) {
					sb.WriteByte(ch)
					i++
					sb.WriteByte(src[i])
					continue
				}
				if ch == '\n' {
					break
				}
				sb.WriteByte(ch)
			}
			if !closed {
				return nil, fmt.Errorf("awk: unterminated regex")
			}
			toks = append(toks, awkToken{typ: "re", s: sb.String()})
			prevOperand = true
			continue
		}
		two := ""
		if i+1 < len(src) {
			two = src[i : i+2]
		}
		switch two {
		case "==", "!=", "<=", ">=", "&&", "||", "++", "--", "+=", "-=", "*=", "/=", "%=", "!~":
			toks = append(toks, awkToken{typ: "op", s: two})
			prevOperand = two == "++" || two == "--"
			i += 2
			continue
		}
		switch c {
		case '{', '}', '(', ')', '[', ']', ',', '$', '~', '+', '-', '*', '/', '%', '<', '>', '=', '!', '?', ':':
			toks = append(toks, awkToken{typ: "op", s: string(c)})
			prevOperand = c == ')' || c == ']'
			i++
			continue
		}
		return nil, fmt.Errorf("awk: unexpected character %q", string(c))
	}
	toks = append(toks, awkToken{typ: "eof"})
	return toks, nil
}

// ---------- AST ----------

type awkExpr struct {
	kind string // num, str, var, field, idx, un, bin, call, regex, post
	s    string
	f    float64
	a, b *awkExpr
	args []*awkExpr
}

type awkStmt struct {
	kind string // block, expr, print, printf, if, for, forin, while, next, exit, break, continue, empty
	list []*awkStmt
	expr *awkExpr
	args []*awkExpr
	init *awkStmt
	cond *awkExpr
	post *awkStmt
	then *awkStmt
	els  *awkStmt
	body *awkStmt
	varn string
	arr  string
}

type awkRule struct {
	kind    string // "begin", "end", "main"
	pattern *awkExpr
	body    *awkStmt
}

type awkParser struct {
	toks []awkToken
	pos  int
}

func (p *awkParser) peek() awkToken { return p.toks[p.pos] }
func (p *awkParser) next() awkToken { t := p.toks[p.pos]; p.pos++; return t }
func (p *awkParser) isOp(s string) bool {
	t := p.peek()
	return t.typ == "op" && t.s == s
}
func (p *awkParser) acceptOp(s string) bool {
	if p.isOp(s) {
		p.pos++
		return true
	}
	return false
}
func (p *awkParser) expectOp(s string) error {
	if !p.acceptOp(s) {
		return fmt.Errorf("awk: expected %q, got %q", s, p.peek().s)
	}
	return nil
}
func (p *awkParser) skipSemi() {
	for p.isOp(";") {
		p.pos++
	}
}

func awkParseProgram(src string) ([]awkRule, error) {
	toks, err := awkLex(src)
	if err != nil {
		return nil, err
	}
	p := &awkParser{toks: toks}
	var rules []awkRule
	for {
		p.skipSemi()
		if p.peek().typ == "eof" {
			break
		}
		t := p.peek()
		if t.typ == "id" && (t.s == "BEGIN" || t.s == "END") {
			p.next()
			body, err := p.parseBlock()
			if err != nil {
				return nil, err
			}
			kind := "begin"
			if t.s == "END" {
				kind = "end"
			}
			rules = append(rules, awkRule{kind: kind, body: body})
			continue
		}
		if t.typ == "id" && t.s == "function" {
			return nil, fmt.Errorf("awk: user-defined functions are not supported in the portable subset")
		}
		if p.isOp("{") {
			body, err := p.parseBlock()
			if err != nil {
				return nil, err
			}
			rules = append(rules, awkRule{kind: "main", body: body})
			continue
		}
		pattern, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		if p.isOp("{") {
			body, err := p.parseBlock()
			if err != nil {
				return nil, err
			}
			rules = append(rules, awkRule{kind: "main", pattern: pattern, body: body})
		} else {
			// Pattern alone: default action is print $0.
			rules = append(rules, awkRule{kind: "main", pattern: pattern, body: &awkStmt{kind: "print"}})
		}
	}
	return rules, nil
}

func (p *awkParser) parseBlock() (*awkStmt, error) {
	if err := p.expectOp("{"); err != nil {
		return nil, err
	}
	block := &awkStmt{kind: "block"}
	for {
		p.skipSemi()
		if p.acceptOp("}") {
			return block, nil
		}
		if p.peek().typ == "eof" {
			return nil, fmt.Errorf("awk: unterminated block")
		}
		stmt, err := p.parseStmt()
		if err != nil {
			return nil, err
		}
		block.list = append(block.list, stmt)
	}
}

func (p *awkParser) parseStmt() (*awkStmt, error) {
	t := p.peek()
	if p.isOp("{") {
		return p.parseBlock()
	}
	if t.typ == "id" {
		switch t.s {
		case "print":
			p.next()
			stmt := &awkStmt{kind: "print"}
			if p.isOp(";") || p.isOp("}") || p.peek().typ == "eof" {
				return stmt, nil
			}
			if p.isOp(">") {
				return nil, fmt.Errorf("awk: output redirection is not supported in the portable subset")
			}
			for {
				e, err := p.parseExpr()
				if err != nil {
					return nil, err
				}
				stmt.args = append(stmt.args, e)
				if !p.acceptOp(",") {
					break
				}
			}
			return stmt, nil
		case "printf":
			p.next()
			stmt := &awkStmt{kind: "printf"}
			for {
				e, err := p.parseExpr()
				if err != nil {
					return nil, err
				}
				stmt.args = append(stmt.args, e)
				if !p.acceptOp(",") {
					break
				}
			}
			if len(stmt.args) == 0 {
				return nil, fmt.Errorf("awk: printf requires a format")
			}
			return stmt, nil
		case "if":
			p.next()
			if err := p.expectOp("("); err != nil {
				return nil, err
			}
			cond, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			if err := p.expectOp(")"); err != nil {
				return nil, err
			}
			then, err := p.parseStmt()
			if err != nil {
				return nil, err
			}
			stmt := &awkStmt{kind: "if", cond: cond, then: then}
			save := p.pos
			p.skipSemi()
			if nt := p.peek(); nt.typ == "id" && nt.s == "else" {
				p.next()
				els, err := p.parseStmt()
				if err != nil {
					return nil, err
				}
				stmt.els = els
			} else {
				p.pos = save
			}
			return stmt, nil
		case "while":
			p.next()
			if err := p.expectOp("("); err != nil {
				return nil, err
			}
			cond, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			if err := p.expectOp(")"); err != nil {
				return nil, err
			}
			body, err := p.parseStmt()
			if err != nil {
				return nil, err
			}
			return &awkStmt{kind: "while", cond: cond, body: body}, nil
		case "for":
			p.next()
			if err := p.expectOp("("); err != nil {
				return nil, err
			}
			// for (k in arr) form.
			if v := p.peek(); v.typ == "id" {
				save := p.pos
				name := p.next().s
				if nt := p.peek(); nt.typ == "id" && nt.s == "in" {
					p.next()
					arrTok := p.next()
					if arrTok.typ != "id" {
						return nil, fmt.Errorf("awk: expected array name after 'in'")
					}
					if err := p.expectOp(")"); err != nil {
						return nil, err
					}
					body, err := p.parseStmt()
					if err != nil {
						return nil, err
					}
					return &awkStmt{kind: "forin", varn: name, arr: arrTok.s, body: body}, nil
				}
				p.pos = save
			}
			var init *awkStmt
			if !p.isOp(";") {
				e, err := p.parseExpr()
				if err != nil {
					return nil, err
				}
				init = &awkStmt{kind: "expr", expr: e}
			}
			if err := p.expectOp(";"); err != nil {
				return nil, err
			}
			var cond *awkExpr
			if !p.isOp(";") {
				e, err := p.parseExpr()
				if err != nil {
					return nil, err
				}
				cond = e
			}
			if err := p.expectOp(";"); err != nil {
				return nil, err
			}
			var post *awkStmt
			if !p.isOp(")") {
				e, err := p.parseExpr()
				if err != nil {
					return nil, err
				}
				post = &awkStmt{kind: "expr", expr: e}
			}
			if err := p.expectOp(")"); err != nil {
				return nil, err
			}
			body, err := p.parseStmt()
			if err != nil {
				return nil, err
			}
			return &awkStmt{kind: "for", init: init, cond: cond, post: post, body: body}, nil
		case "next":
			p.next()
			return &awkStmt{kind: "next"}, nil
		case "exit":
			p.next()
			return &awkStmt{kind: "exit"}, nil
		case "break":
			p.next()
			return &awkStmt{kind: "break"}, nil
		case "continue":
			p.next()
			return &awkStmt{kind: "continue"}, nil
		case "delete", "getline", "system":
			return nil, fmt.Errorf("awk: %s is not supported in the portable subset", t.s)
		}
	}
	e, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	return &awkStmt{kind: "expr", expr: e}, nil
}

// Expression grammar (loosest to tightest): assignment, ternary, ||, &&,
// match/in, comparison, concatenation (adjacency), + -, * / %, unary,
// power, postfix, primary.
func (p *awkParser) parseExpr() (*awkExpr, error) { return p.parseAssign() }

func (p *awkParser) parseAssign() (*awkExpr, error) {
	left, err := p.parseTernary()
	if err != nil {
		return nil, err
	}
	t := p.peek()
	if t.typ == "op" && (t.s == "=" || t.s == "+=" || t.s == "-=" || t.s == "*=" || t.s == "/=" || t.s == "%=") {
		p.next()
		if left.kind != "var" && left.kind != "field" && left.kind != "idx" {
			return nil, fmt.Errorf("awk: assignment to a non-variable")
		}
		right, err := p.parseAssign()
		if err != nil {
			return nil, err
		}
		return &awkExpr{kind: "bin", s: t.s, a: left, b: right}, nil
	}
	return left, nil
}

func (p *awkParser) parseTernary() (*awkExpr, error) {
	cond, err := p.parseOr()
	if err != nil {
		return nil, err
	}
	if p.acceptOp("?") {
		yes, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		if err := p.expectOp(":"); err != nil {
			return nil, err
		}
		no, err := p.parseTernary()
		if err != nil {
			return nil, err
		}
		return &awkExpr{kind: "bin", s: "?:", a: cond, b: &awkExpr{kind: "pair", a: yes, b: no}}, nil
	}
	return cond, nil
}

func (p *awkParser) parseOr() (*awkExpr, error) {
	left, err := p.parseAnd()
	if err != nil {
		return nil, err
	}
	for p.isOp("||") {
		p.next()
		right, err := p.parseAnd()
		if err != nil {
			return nil, err
		}
		left = &awkExpr{kind: "bin", s: "||", a: left, b: right}
	}
	return left, nil
}

func (p *awkParser) parseAnd() (*awkExpr, error) {
	left, err := p.parseCompare()
	if err != nil {
		return nil, err
	}
	for p.isOp("&&") {
		p.next()
		right, err := p.parseCompare()
		if err != nil {
			return nil, err
		}
		left = &awkExpr{kind: "bin", s: "&&", a: left, b: right}
	}
	return left, nil
}

func (p *awkParser) parseCompare() (*awkExpr, error) {
	left, err := p.parseConcat()
	if err != nil {
		return nil, err
	}
	for {
		t := p.peek()
		if t.typ == "op" && (t.s == "==" || t.s == "!=" || t.s == "<" || t.s == ">" || t.s == "<=" || t.s == ">=" || t.s == "~" || t.s == "!~") {
			p.next()
			right, err := p.parseConcat()
			if err != nil {
				return nil, err
			}
			left = &awkExpr{kind: "bin", s: t.s, a: left, b: right}
			continue
		}
		if t.typ == "id" && t.s == "in" {
			p.next()
			arrTok := p.next()
			if arrTok.typ != "id" {
				return nil, fmt.Errorf("awk: expected array name after 'in'")
			}
			left = &awkExpr{kind: "bin", s: "in", a: left, b: &awkExpr{kind: "var", s: arrTok.s}}
			continue
		}
		return left, nil
	}
}

func awkStartsPrimary(t awkToken) bool {
	if t.typ == "num" || t.typ == "str" || t.typ == "re" {
		return true
	}
	if t.typ == "id" {
		return t.s != "in"
	}
	if t.typ == "op" {
		return t.s == "$" || t.s == "("
	}
	return false
}

func (p *awkParser) parseConcat() (*awkExpr, error) {
	left, err := p.parseAddSub()
	if err != nil {
		return nil, err
	}
	for awkStartsPrimary(p.peek()) {
		right, err := p.parseAddSub()
		if err != nil {
			return nil, err
		}
		left = &awkExpr{kind: "bin", s: "concat", a: left, b: right}
	}
	return left, nil
}

func (p *awkParser) parseAddSub() (*awkExpr, error) {
	left, err := p.parseMulDiv()
	if err != nil {
		return nil, err
	}
	for p.isOp("+") || p.isOp("-") {
		op := p.next().s
		right, err := p.parseMulDiv()
		if err != nil {
			return nil, err
		}
		left = &awkExpr{kind: "bin", s: op, a: left, b: right}
	}
	return left, nil
}

func (p *awkParser) parseMulDiv() (*awkExpr, error) {
	left, err := p.parseUnary()
	if err != nil {
		return nil, err
	}
	for p.isOp("*") || p.isOp("/") || p.isOp("%") {
		op := p.next().s
		right, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		left = &awkExpr{kind: "bin", s: op, a: left, b: right}
	}
	return left, nil
}

func (p *awkParser) parseUnary() (*awkExpr, error) {
	t := p.peek()
	if t.typ == "op" && (t.s == "-" || t.s == "+" || t.s == "!" || t.s == "++" || t.s == "--") {
		p.next()
		e, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return &awkExpr{kind: "un", s: t.s, a: e}, nil
	}
	return p.parsePower()
}

func (p *awkParser) parsePower() (*awkExpr, error) {
	base, err := p.parsePostfix()
	if err != nil {
		return nil, err
	}
	if p.isOp("^") || p.isOp("*") && false {
		p.next()
		exp, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return &awkExpr{kind: "bin", s: "^", a: base, b: exp}, nil
	}
	return base, nil
}

func (p *awkParser) parsePostfix() (*awkExpr, error) {
	e, err := p.parsePrimary()
	if err != nil {
		return nil, err
	}
	for p.isOp("++") || p.isOp("--") {
		op := p.next().s
		e = &awkExpr{kind: "post", s: op, a: e}
	}
	return e, nil
}

func (p *awkParser) parsePrimary() (*awkExpr, error) {
	t := p.next()
	switch t.typ {
	case "num":
		return &awkExpr{kind: "num", s: t.s, f: t.f}, nil
	case "str":
		return &awkExpr{kind: "str", s: t.s}, nil
	case "re":
		return &awkExpr{kind: "regex", s: t.s}, nil
	case "id":
		if p.isOp("(") {
			p.next()
			call := &awkExpr{kind: "call", s: t.s}
			if !p.isOp(")") {
				for {
					arg, err := p.parseExpr()
					if err != nil {
						return nil, err
					}
					call.args = append(call.args, arg)
					if !p.acceptOp(",") {
						break
					}
				}
			}
			if err := p.expectOp(")"); err != nil {
				return nil, err
			}
			return call, nil
		}
		if p.isOp("[") {
			p.next()
			idx, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			if err := p.expectOp("]"); err != nil {
				return nil, err
			}
			return &awkExpr{kind: "idx", s: t.s, a: idx}, nil
		}
		return &awkExpr{kind: "var", s: t.s}, nil
	case "op":
		if t.s == "$" {
			inner, err := p.parsePostfix()
			if err != nil {
				return nil, err
			}
			return &awkExpr{kind: "field", a: inner}, nil
		}
		if t.s == "(" {
			e, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			if err := p.expectOp(")"); err != nil {
				return nil, err
			}
			return e, nil
		}
	}
	return nil, fmt.Errorf("awk: unexpected token %q", t.s)
}

// ---------- values and interpreter ----------

type awkValue struct {
	s      string
	n      float64
	numStr bool // came from input/number literal: eligible for numeric compare
	isNum  bool
	set    bool
}

func awkStrVal(s string) awkValue { return awkValue{s: s, set: true} }
func awkNumVal(f float64) awkValue {
	return awkValue{s: awkFormatNumber(f), n: f, isNum: true, numStr: true, set: true}
}
func awkFieldVal(s string) awkValue {
	v := awkValue{s: s, set: true}
	if f, ok := awkParseNumericPrefix(s); ok && awkIsFullyNumeric(s) {
		v.n = f
		v.numStr = true
	}
	return v
}

func awkIsFullyNumeric(s string) bool {
	t := strings.TrimSpace(s)
	if t == "" {
		return false
	}
	_, err := strconv.ParseFloat(t, 64)
	return err == nil
}

func awkParseNumericPrefix(s string) (float64, bool) {
	t := strings.TrimLeft(s, " \t")
	if t == "" {
		return 0, false
	}
	i := 0
	if t[i] == '+' || t[i] == '-' {
		i++
	}
	start := i
	digits := false
	for i < len(t) && t[i] >= '0' && t[i] <= '9' {
		i++
		digits = true
	}
	if i < len(t) && t[i] == '.' {
		i++
		for i < len(t) && t[i] >= '0' && t[i] <= '9' {
			i++
			digits = true
		}
	}
	if !digits {
		return 0, false
	}
	if i < len(t) && (t[i] == 'e' || t[i] == 'E') {
		j := i + 1
		if j < len(t) && (t[j] == '+' || t[j] == '-') {
			j++
		}
		if j < len(t) && t[j] >= '0' && t[j] <= '9' {
			for j < len(t) && t[j] >= '0' && t[j] <= '9' {
				j++
			}
			i = j
		}
	}
	f, err := strconv.ParseFloat(t[:i], 64)
	if err != nil {
		return 0, false
	}
	_ = start
	return f, true
}

func (v awkValue) num() float64 {
	if v.isNum {
		return v.n
	}
	f, _ := awkParseNumericPrefix(v.s)
	return f
}

func (v awkValue) str() string {
	if v.isNum {
		return awkFormatNumber(v.n)
	}
	return v.s
}

func (v awkValue) truthy() bool {
	if v.numStr || v.isNum {
		return v.num() != 0
	}
	return v.s != ""
}

func awkFormatNumber(f float64) string {
	if f == math.Trunc(f) && math.Abs(f) < 1e15 {
		return strconv.FormatInt(int64(f), 10)
	}
	return strconv.FormatFloat(f, 'g', -1, 64)
}

type awkInterp struct {
	hc     portableHandlerContext
	vars   map[string]awkValue
	arrays map[string]map[string]awkValue
	fields []string
	record string
	nr     int
	fnr    int
	out    strings.Builder
	exit   bool
}

func (in *awkInterp) getVar(name string) awkValue {
	switch name {
	case "NR":
		return awkNumVal(float64(in.nr))
	case "FNR":
		return awkNumVal(float64(in.fnr))
	case "NF":
		return awkNumVal(float64(len(in.fields)))
	}
	if v, ok := in.vars[name]; ok {
		return v
	}
	return awkValue{set: true}
}

func (in *awkInterp) setVar(name string, v awkValue) {
	switch name {
	case "NR":
		in.nr = int(v.num())
		return
	case "FNR":
		in.fnr = int(v.num())
		return
	case "NF":
		n := int(v.num())
		for len(in.fields) < n {
			in.fields = append(in.fields, "")
		}
		in.fields = in.fields[:n]
		in.record = strings.Join(in.fields, in.getVar("OFS").str())
		return
	}
	in.vars[name] = v
}

func (in *awkInterp) fieldAt(idx int) string {
	if idx == 0 {
		return in.record
	}
	if idx >= 1 && idx <= len(in.fields) {
		return in.fields[idx-1]
	}
	return ""
}

func (in *awkInterp) setField(idx int, val string) {
	ofs := in.getVar("OFS").str()
	if idx == 0 {
		in.record = val
		in.splitRecord()
		return
	}
	for len(in.fields) < idx {
		in.fields = append(in.fields, "")
	}
	in.fields[idx-1] = val
	in.record = strings.Join(in.fields, ofs)
}

func (in *awkInterp) splitRecord() {
	fs := in.getVar("FS").str()
	in.fields = awkSplitFields(in.record, fs)
}

func awkSplitFields(record, fs string) []string {
	if fs == " " {
		return strings.Fields(record)
	}
	if len(fs) == 1 {
		if record == "" {
			return nil
		}
		return strings.Split(record, fs)
	}
	re, err := regexp.Compile(fs)
	if err != nil {
		return strings.Fields(record)
	}
	if record == "" {
		return nil
	}
	return re.Split(record, -1)
}

var awkControl = map[string]bool{"next": true, "exit": true, "break": true, "continue": true}

func (in *awkInterp) eval(e *awkExpr) (awkValue, error) {
	switch e.kind {
	case "num":
		return awkValue{s: e.s, n: e.f, isNum: true, numStr: true, set: true}, nil
	case "str":
		return awkStrVal(e.s), nil
	case "regex":
		// A bare regex is ($0 ~ /re/).
		re, err := regexp.Compile(e.s)
		if err != nil {
			return awkValue{}, fmt.Errorf("awk: bad regex %q: %v", e.s, err)
		}
		if re.MatchString(in.record) {
			return awkNumVal(1), nil
		}
		return awkNumVal(0), nil
	case "var":
		return in.getVar(e.s), nil
	case "field":
		iv, err := in.eval(e.a)
		if err != nil {
			return awkValue{}, err
		}
		return awkFieldVal(in.fieldAt(int(iv.num()))), nil
	case "idx":
		kv, err := in.eval(e.a)
		if err != nil {
			return awkValue{}, err
		}
		arr := in.arrays[e.s]
		if arr == nil {
			return awkValue{set: true}, nil
		}
		if v, ok := arr[kv.str()]; ok {
			return v, nil
		}
		return awkValue{set: true}, nil
	case "un":
		if e.s == "++" || e.s == "--" {
			cur, err := in.eval(e.a)
			if err != nil {
				return awkValue{}, err
			}
			delta := 1.0
			if e.s == "--" {
				delta = -1
			}
			nv := awkNumVal(cur.num() + delta)
			if err := in.assign(e.a, nv); err != nil {
				return awkValue{}, err
			}
			return nv, nil
		}
		v, err := in.eval(e.a)
		if err != nil {
			return awkValue{}, err
		}
		switch e.s {
		case "-":
			return awkNumVal(-v.num()), nil
		case "+":
			return awkNumVal(v.num()), nil
		case "!":
			if v.truthy() {
				return awkNumVal(0), nil
			}
			return awkNumVal(1), nil
		}
	case "post":
		cur, err := in.eval(e.a)
		if err != nil {
			return awkValue{}, err
		}
		delta := 1.0
		if e.s == "--" {
			delta = -1
		}
		if err := in.assign(e.a, awkNumVal(cur.num()+delta)); err != nil {
			return awkValue{}, err
		}
		return cur, nil
	case "call":
		return in.callBuiltin(e)
	case "bin":
		return in.evalBin(e)
	}
	return awkValue{}, fmt.Errorf("awk: unsupported expression kind %q", e.kind)
}

func (in *awkInterp) assign(target *awkExpr, v awkValue) error {
	switch target.kind {
	case "var":
		in.setVar(target.s, v)
		return nil
	case "field":
		iv, err := in.eval(target.a)
		if err != nil {
			return err
		}
		in.setField(int(iv.num()), v.str())
		return nil
	case "idx":
		kv, err := in.eval(target.a)
		if err != nil {
			return err
		}
		arr := in.arrays[target.s]
		if arr == nil {
			arr = map[string]awkValue{}
			in.arrays[target.s] = arr
		}
		arr[kv.str()] = v
		return nil
	}
	return fmt.Errorf("awk: assignment to a non-variable")
}

func (in *awkInterp) evalBin(e *awkExpr) (awkValue, error) {
	switch e.s {
	case "=", "+=", "-=", "*=", "/=", "%=":
		rv, err := in.eval(e.b)
		if err != nil {
			return awkValue{}, err
		}
		if e.s != "=" {
			cur, err := in.eval(e.a)
			if err != nil {
				return awkValue{}, err
			}
			switch e.s {
			case "+=":
				rv = awkNumVal(cur.num() + rv.num())
			case "-=":
				rv = awkNumVal(cur.num() - rv.num())
			case "*=":
				rv = awkNumVal(cur.num() * rv.num())
			case "/=":
				if rv.num() == 0 {
					return awkValue{}, fmt.Errorf("awk: division by zero")
				}
				rv = awkNumVal(cur.num() / rv.num())
			case "%=":
				if rv.num() == 0 {
					return awkValue{}, fmt.Errorf("awk: division by zero in %%")
				}
				rv = awkNumVal(math.Mod(cur.num(), rv.num()))
			}
		}
		if err := in.assign(e.a, rv); err != nil {
			return awkValue{}, err
		}
		return rv, nil
	case "&&":
		lv, err := in.eval(e.a)
		if err != nil {
			return awkValue{}, err
		}
		if !lv.truthy() {
			return awkNumVal(0), nil
		}
		rv, err := in.eval(e.b)
		if err != nil {
			return awkValue{}, err
		}
		if rv.truthy() {
			return awkNumVal(1), nil
		}
		return awkNumVal(0), nil
	case "||":
		lv, err := in.eval(e.a)
		if err != nil {
			return awkValue{}, err
		}
		if lv.truthy() {
			return awkNumVal(1), nil
		}
		rv, err := in.eval(e.b)
		if err != nil {
			return awkValue{}, err
		}
		if rv.truthy() {
			return awkNumVal(1), nil
		}
		return awkNumVal(0), nil
	case "?:":
		cv, err := in.eval(e.a)
		if err != nil {
			return awkValue{}, err
		}
		if cv.truthy() {
			return in.eval(e.b.a)
		}
		return in.eval(e.b.b)
	case "concat":
		lv, err := in.eval(e.a)
		if err != nil {
			return awkValue{}, err
		}
		rv, err := in.eval(e.b)
		if err != nil {
			return awkValue{}, err
		}
		return awkStrVal(lv.str() + rv.str()), nil
	case "in":
		kv, err := in.eval(e.a)
		if err != nil {
			return awkValue{}, err
		}
		arr := in.arrays[e.b.s]
		if arr != nil {
			if _, ok := arr[kv.str()]; ok {
				return awkNumVal(1), nil
			}
		}
		return awkNumVal(0), nil
	}
	lv, err := in.eval(e.a)
	if err != nil {
		return awkValue{}, err
	}
	rv, err := in.eval(e.b)
	if err != nil {
		return awkValue{}, err
	}
	switch e.s {
	case "+":
		return awkNumVal(lv.num() + rv.num()), nil
	case "-":
		return awkNumVal(lv.num() - rv.num()), nil
	case "*":
		return awkNumVal(lv.num() * rv.num()), nil
	case "/":
		if rv.num() == 0 {
			return awkValue{}, fmt.Errorf("awk: division by zero")
		}
		return awkNumVal(lv.num() / rv.num()), nil
	case "%":
		if rv.num() == 0 {
			return awkValue{}, fmt.Errorf("awk: division by zero in %%")
		}
		return awkNumVal(math.Mod(lv.num(), rv.num())), nil
	case "^":
		return awkNumVal(math.Pow(lv.num(), rv.num())), nil
	case "~", "!~":
		var re *regexp.Regexp
		if e.b.kind == "regex" {
			re, err = regexp.Compile(e.b.s)
		} else {
			re, err = regexp.Compile(rv.str())
		}
		if err != nil {
			return awkValue{}, fmt.Errorf("awk: bad regex: %v", err)
		}
		matched := re.MatchString(lv.str())
		if e.s == "!~" {
			matched = !matched
		}
		if matched {
			return awkNumVal(1), nil
		}
		return awkNumVal(0), nil
	case "==", "!=", "<", ">", "<=", ">=":
		cmp := 0
		if (lv.numStr || lv.isNum) && (rv.numStr || rv.isNum) {
			switch {
			case lv.num() < rv.num():
				cmp = -1
			case lv.num() > rv.num():
				cmp = 1
			}
		} else {
			cmp = strings.Compare(lv.str(), rv.str())
		}
		result := false
		switch e.s {
		case "==":
			result = cmp == 0
		case "!=":
			result = cmp != 0
		case "<":
			result = cmp < 0
		case ">":
			result = cmp > 0
		case "<=":
			result = cmp <= 0
		case ">=":
			result = cmp >= 0
		}
		if result {
			return awkNumVal(1), nil
		}
		return awkNumVal(0), nil
	}
	return awkValue{}, fmt.Errorf("awk: unsupported operator %q", e.s)
}

func awkSprintf(format string, args []awkValue) (string, error) {
	var out strings.Builder
	argi := 0
	for i := 0; i < len(format); i++ {
		if format[i] != '%' {
			out.WriteByte(format[i])
			continue
		}
		i++
		if i >= len(format) {
			out.WriteByte('%')
			break
		}
		if format[i] == '%' {
			out.WriteByte('%')
			continue
		}
		start := i
		for i < len(format) && strings.IndexByte("0123456789.+- #", format[i]) >= 0 {
			i++
		}
		if i >= len(format) {
			return "", fmt.Errorf("awk: truncated printf format")
		}
		spec := format[start:i]
		verb := format[i]
		if argi >= len(args) {
			return "", fmt.Errorf("awk: not enough arguments for printf format")
		}
		v := args[argi]
		argi++
		switch verb {
		case 'd', 'i':
			fmt.Fprintf(&out, "%"+spec+"d", int64(v.num()))
		case 'f', 'e', 'g', 'E', 'G':
			fmt.Fprintf(&out, "%"+spec+string(verb), v.num())
		case 's':
			fmt.Fprintf(&out, "%"+spec+"s", v.str())
		case 'c':
			if v.isNum || v.numStr {
				fmt.Fprintf(&out, "%"+spec+"c", rune(int64(v.num())))
			} else if v.s != "" {
				fmt.Fprintf(&out, "%"+spec+"c", rune(v.s[0]))
			}
		case 'x', 'X', 'o':
			fmt.Fprintf(&out, "%"+spec+string(verb), int64(v.num()))
		default:
			return "", fmt.Errorf("awk: unsupported printf verb %%%c in the portable subset", verb)
		}
	}
	return out.String(), nil
}

func (in *awkInterp) callBuiltin(e *awkExpr) (awkValue, error) {
	name := e.s
	switch name {
	case "length":
		if len(e.args) == 0 {
			return awkNumVal(float64(len([]rune(in.record)))), nil
		}
		v, err := in.eval(e.args[0])
		if err != nil {
			return awkValue{}, err
		}
		if e.args[0].kind == "var" {
			if arr, ok := in.arrays[e.args[0].s]; ok {
				return awkNumVal(float64(len(arr))), nil
			}
		}
		return awkNumVal(float64(len([]rune(v.str())))), nil
	case "substr":
		if len(e.args) < 2 {
			return awkValue{}, fmt.Errorf("awk: substr requires at least 2 arguments")
		}
		sv, err := in.eval(e.args[0])
		if err != nil {
			return awkValue{}, err
		}
		startV, err := in.eval(e.args[1])
		if err != nil {
			return awkValue{}, err
		}
		runes := []rune(sv.str())
		start := int(startV.num()) - 1
		if start < 0 {
			start = 0
		}
		if start > len(runes) {
			return awkStrVal(""), nil
		}
		end := len(runes)
		if len(e.args) >= 3 {
			lenV, err := in.eval(e.args[2])
			if err != nil {
				return awkValue{}, err
			}
			end = start + int(lenV.num())
			if end > len(runes) {
				end = len(runes)
			}
		}
		return awkStrVal(string(runes[start:end])), nil
	case "index":
		if len(e.args) != 2 {
			return awkValue{}, fmt.Errorf("awk: index requires 2 arguments")
		}
		a, err := in.eval(e.args[0])
		if err != nil {
			return awkValue{}, err
		}
		b, err := in.eval(e.args[1])
		if err != nil {
			return awkValue{}, err
		}
		idx := strings.Index(a.str(), b.str())
		if idx < 0 {
			return awkNumVal(0), nil
		}
		return awkNumVal(float64(len([]rune(a.str()[:idx])) + 1)), nil
	case "tolower":
		v, err := in.eval(e.args[0])
		if err != nil {
			return awkValue{}, err
		}
		return awkStrVal(strings.ToLower(v.str())), nil
	case "toupper":
		v, err := in.eval(e.args[0])
		if err != nil {
			return awkValue{}, err
		}
		return awkStrVal(strings.ToUpper(v.str())), nil
	case "sprintf":
		if len(e.args) == 0 {
			return awkValue{}, fmt.Errorf("awk: sprintf requires a format")
		}
		fv, err := in.eval(e.args[0])
		if err != nil {
			return awkValue{}, err
		}
		var vals []awkValue
		for _, a := range e.args[1:] {
			v, err := in.eval(a)
			if err != nil {
				return awkValue{}, err
			}
			vals = append(vals, v)
		}
		s, err := awkSprintf(fv.str(), vals)
		if err != nil {
			return awkValue{}, err
		}
		return awkStrVal(s), nil
	case "split":
		if len(e.args) < 2 || e.args[1].kind != "var" {
			return awkValue{}, fmt.Errorf("awk: split requires (string, array[, separator])")
		}
		sv, err := in.eval(e.args[0])
		if err != nil {
			return awkValue{}, err
		}
		sep := in.getVar("FS").str()
		if len(e.args) >= 3 {
			sepV, err := in.eval(e.args[2])
			if err != nil {
				return awkValue{}, err
			}
			sep = sepV.str()
		}
		parts := awkSplitFields(sv.str(), sep)
		arr := map[string]awkValue{}
		for i, part := range parts {
			arr[strconv.Itoa(i+1)] = awkFieldVal(part)
		}
		in.arrays[e.args[1].s] = arr
		return awkNumVal(float64(len(parts))), nil
	case "gsub", "sub":
		if len(e.args) < 2 {
			return awkValue{}, fmt.Errorf("awk: %s requires at least 2 arguments", name)
		}
		var pattern string
		if e.args[0].kind == "regex" {
			pattern = e.args[0].s
		} else {
			pv, err := in.eval(e.args[0])
			if err != nil {
				return awkValue{}, err
			}
			pattern = pv.str()
		}
		re, err := regexp.Compile(pattern)
		if err != nil {
			return awkValue{}, fmt.Errorf("awk: bad regex: %v", err)
		}
		replV, err := in.eval(e.args[1])
		if err != nil {
			return awkValue{}, err
		}
		repl := replV.str()
		target := &awkExpr{kind: "field", a: &awkExpr{kind: "num", f: 0}}
		if len(e.args) >= 3 {
			target = e.args[2]
		}
		curV, err := in.eval(target)
		if err != nil {
			return awkValue{}, err
		}
		cur := curV.str()
		count := 0
		var replaced string
		if name == "gsub" {
			locs := re.FindAllStringIndex(cur, -1)
			count = len(locs)
			replaced = re.ReplaceAllString(cur, repl)
		} else {
			loc := re.FindStringIndex(cur)
			if loc != nil {
				count = 1
				replaced = cur[:loc[0]] + repl + cur[loc[1]:]
			} else {
				replaced = cur
			}
		}
		if count > 0 {
			if err := in.assign(target, awkStrVal(replaced)); err != nil {
				return awkValue{}, err
			}
		}
		return awkNumVal(float64(count)), nil
	case "match":
		if len(e.args) != 2 {
			return awkValue{}, fmt.Errorf("awk: match requires 2 arguments")
		}
		sv, err := in.eval(e.args[0])
		if err != nil {
			return awkValue{}, err
		}
		var pattern string
		if e.args[1].kind == "regex" {
			pattern = e.args[1].s
		} else {
			pv, err := in.eval(e.args[1])
			if err != nil {
				return awkValue{}, err
			}
			pattern = pv.str()
		}
		re, err := regexp.Compile(pattern)
		if err != nil {
			return awkValue{}, fmt.Errorf("awk: bad regex: %v", err)
		}
		loc := re.FindStringIndex(sv.str())
		if loc == nil {
			in.vars["RSTART"] = awkNumVal(0)
			in.vars["RLENGTH"] = awkNumVal(-1)
			return awkNumVal(0), nil
		}
		in.vars["RSTART"] = awkNumVal(float64(len([]rune(sv.str()[:loc[0]])) + 1))
		in.vars["RLENGTH"] = awkNumVal(float64(len([]rune(sv.str()[loc[0]:loc[1]]))))
		return in.vars["RSTART"], nil
	case "int":
		v, err := in.eval(e.args[0])
		if err != nil {
			return awkValue{}, err
		}
		return awkNumVal(math.Trunc(v.num())), nil
	case "sqrt":
		v, err := in.eval(e.args[0])
		if err != nil {
			return awkValue{}, err
		}
		return awkNumVal(math.Sqrt(v.num())), nil
	}
	return awkValue{}, fmt.Errorf("awk: function %q is not supported in the portable subset", name)
}

// execStmt returns a control signal: "", "next", "exit", "break" or
// "continue".
func (in *awkInterp) execStmt(s *awkStmt) (string, error) {
	if in.exit {
		return "exit", nil
	}
	switch s.kind {
	case "block":
		for _, sub := range s.list {
			sig, err := in.execStmt(sub)
			if err != nil || sig != "" {
				return sig, err
			}
		}
		return "", nil
	case "empty":
		return "", nil
	case "expr":
		_, err := in.eval(s.expr)
		return "", err
	case "print":
		ofs := in.getVar("OFS").str()
		ors := in.getVar("ORS").str()
		if len(s.args) == 0 {
			in.out.WriteString(in.record + ors)
			return "", nil
		}
		parts := make([]string, 0, len(s.args))
		for _, a := range s.args {
			v, err := in.eval(a)
			if err != nil {
				return "", err
			}
			parts = append(parts, v.str())
		}
		in.out.WriteString(strings.Join(parts, ofs) + ors)
		return "", nil
	case "printf":
		fv, err := in.eval(s.args[0])
		if err != nil {
			return "", err
		}
		var vals []awkValue
		for _, a := range s.args[1:] {
			v, err := in.eval(a)
			if err != nil {
				return "", err
			}
			vals = append(vals, v)
		}
		text, err := awkSprintf(fv.str(), vals)
		if err != nil {
			return "", err
		}
		in.out.WriteString(text)
		return "", nil
	case "if":
		cv, err := in.eval(s.cond)
		if err != nil {
			return "", err
		}
		if cv.truthy() {
			return in.execStmt(s.then)
		}
		if s.els != nil {
			return in.execStmt(s.els)
		}
		return "", nil
	case "while":
		for {
			cv, err := in.eval(s.cond)
			if err != nil {
				return "", err
			}
			if !cv.truthy() {
				return "", nil
			}
			sig, err := in.execStmt(s.body)
			if err != nil {
				return "", err
			}
			if sig == "break" {
				return "", nil
			}
			if sig == "next" || sig == "exit" {
				return sig, nil
			}
		}
	case "for":
		if s.init != nil {
			if _, err := in.execStmt(s.init); err != nil {
				return "", err
			}
		}
		for {
			if s.cond != nil {
				cv, err := in.eval(s.cond)
				if err != nil {
					return "", err
				}
				if !cv.truthy() {
					return "", nil
				}
			}
			sig, err := in.execStmt(s.body)
			if err != nil {
				return "", err
			}
			if sig == "next" || sig == "exit" {
				return sig, nil
			}
			if sig == "break" {
				return "", nil
			}
			if s.post != nil {
				if _, err := in.execStmt(s.post); err != nil {
					return "", err
				}
			}
		}
	case "forin":
		keys := make([]string, 0, len(in.arrays[s.arr]))
		for k := range in.arrays[s.arr] {
			keys = append(keys, k)
		}
		sortStrings(keys)
		for _, k := range keys {
			in.setVar(s.varn, awkStrVal(k))
			sig, err := in.execStmt(s.body)
			if err != nil {
				return "", err
			}
			if sig == "next" || sig == "exit" {
				return sig, nil
			}
			if sig == "break" {
				return "", nil
			}
		}
		return "", nil
	case "next":
		return "next", nil
	case "exit":
		in.exit = true
		return "exit", nil
	case "break":
		return "break", nil
	case "continue":
		return "continue", nil
	}
	return "", fmt.Errorf("awk: unsupported statement %q", s.kind)
}

func sortStrings(items []string) {
	for i := 1; i < len(items); i++ {
		for j := i; j > 0 && items[j] < items[j-1]; j-- {
			items[j], items[j-1] = items[j-1], items[j]
		}
	}
}

func portableAwk(ctx context.Context, hc portableHandlerContext, args []string) error {
	fsSet := false
	var fsVal string
	var vars []string
	var program string
	haveProgram := false
	var files []string
	fromFile := ""
	for i := 0; i < len(args); i++ {
		a := args[i]
		if haveProgram {
			files = append(files, a)
			continue
		}
		switch {
		case a == "-F":
			i++
			if i >= len(args) {
				return portableUsage(hc, "awk", "-F requires an argument")
			}
			fsVal, fsSet = args[i], true
		case strings.HasPrefix(a, "-F") && len(a) > 2:
			fsVal, fsSet = a[2:], true
		case a == "-v":
			i++
			if i >= len(args) {
				return portableUsage(hc, "awk", "-v requires an argument")
			}
			vars = append(vars, args[i])
		case strings.HasPrefix(a, "-v") && len(a) > 2:
			vars = append(vars, a[2:])
		case a == "-f":
			i++
			if i >= len(args) {
				return portableUsage(hc, "awk", "-f requires an argument")
			}
			fromFile = args[i]
		case strings.HasPrefix(a, "-f") && len(a) > 2:
			fromFile = a[2:]
		case strings.HasPrefix(a, "-") && a != "-":
			return portableUsage(hc, "awk", "unsupported option: "+a+" (subset: -F, -v, -f)")
		default:
			if fromFile == "" {
				program = a
				haveProgram = true
			} else {
				files = append(files, a)
			}
		}
	}
	if fromFile != "" {
		data, err := portableReadFiles(ctx, hc, "awk", []string{fromFile})
		if err != nil {
			return err
		}
		program = string(data)
		haveProgram = true
	}
	if !haveProgram {
		return portableUsage(hc, "awk", "missing program text")
	}
	rules, err := awkParseProgram(program)
	if err != nil {
		return portableUsage(hc, "awk", err.Error())
	}
	in := &awkInterp{
		hc:     hc,
		vars:   map[string]awkValue{},
		arrays: map[string]map[string]awkValue{},
	}
	in.vars["FS"] = awkStrVal(" ")
	in.vars["OFS"] = awkStrVal(" ")
	in.vars["ORS"] = awkStrVal("\n")
	in.vars["SUBSEP"] = awkStrVal("\034")
	if fsSet {
		in.vars["FS"] = awkStrVal(fsVal)
	}
	for _, kv := range vars {
		name, val, ok := strings.Cut(kv, "=")
		if !ok || name == "" {
			return portableUsage(hc, "awk", "-v expects name=value, got: "+kv)
		}
		in.vars[name] = awkFieldVal(val)
	}
	flush := func() error {
		if in.out.Len() == 0 {
			return nil
		}
		_, err := hc.Stdout.Write([]byte(in.out.String()))
		in.out.Reset()
		return err
	}
	runRules := func(kind string) (string, error) {
		var sig string
		for _, rule := range rules {
			if rule.kind != kind {
				continue
			}
			s, err := in.execStmt(rule.body)
			if err != nil {
				return "", err
			}
			if s != "" {
				sig = s
			}
			if in.exit {
				break
			}
		}
		return sig, nil
	}
	if _, err := runRules("begin"); err != nil {
		return portableUsage(hc, "awk", err.Error())
	}
	if err := flush(); err != nil {
		return portableIOError(hc, "awk", err)
	}
	if !in.exit {
		if len(files) == 0 {
			files = []string{""}
		}
		for _, file := range files {
			var data []byte
			var err error
			if file == "" {
				data, err = readAllLimited(ctx, hc.Stdin, portableInputLimit)
				if err != nil {
					return portableIOError(hc, "awk", err)
				}
			} else {
				data, err = portableReadFiles(ctx, hc, "awk", []string{file})
				if err != nil {
					return err
				}
			}
			in.fnr = 0
			for _, line := range portableSplitLines(data) {
				in.nr++
				in.fnr++
				in.record = line
				in.splitRecord()
				for _, rule := range rules {
					if rule.kind != "main" {
						continue
					}
					matched := true
					if rule.pattern != nil {
						pv, err := in.eval(rule.pattern)
						if err != nil {
							return portableUsage(hc, "awk", err.Error())
						}
						matched = pv.truthy()
					}
					if !matched {
						continue
					}
					sig, err := in.execStmt(rule.body)
					if err != nil {
						return portableUsage(hc, "awk", err.Error())
					}
					if sig == "next" {
						break
					}
					if sig == "exit" || in.exit {
						break
					}
				}
				if err := flush(); err != nil {
					return portableIOError(hc, "awk", err)
				}
				if in.exit {
					break
				}
			}
			if in.exit {
				break
			}
		}
	}
	if _, err := runRules("end"); err != nil {
		return portableUsage(hc, "awk", err.Error())
	}
	if err := flush(); err != nil {
		return portableIOError(hc, "awk", err)
	}
	return nil
}
