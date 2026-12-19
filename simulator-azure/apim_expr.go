package main

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
)

// API Management policy expressions are C# 7 (apim-policy-expressions.md.gz):
// `@(expression)` holds one expression, `@{ statements }` a block that
// returns a value. The interpreter parses the subset apimExprSupported lists
// and refuses everything else when the policy is saved.

type exprTokKind int

const (
	tokEOF exprTokKind = iota
	tokIdent
	tokInt
	tokFloat
	tokString
	tokChar
	tokInterp
	tokOp
)

type exprTok struct {
	kind  exprTokKind
	text  string // the identifier, operator or decoded literal
	parts []interpPart
	pos   int
}

type interpPart struct {
	text string
	expr string
	hole bool
}

// exprError is a policy expression that does not parse, or that uses C#
// the interpreter does not run.
type exprError struct {
	pos int
	msg string
}

func (e *exprError) Error() string { return fmt.Sprintf("position %d: %s", e.pos, e.msg) }

var exprOps = []string{
	"??=", "<<=", ">>=",
	"?.", "?[", "??", "==", "!=", "<=", ">=", "&&", "||", "=>", "++", "--", "+=", "-=", "*=", "/=", "%=", "<<", ">>",
	"(", ")", "{", "}", "[", "]", ".", ",", ";", "?", ":", "=", "<", ">", "!", "+", "-", "*", "/", "%", "&", "|", "^", "~",
}

func lexExpr(src string) ([]exprTok, error) {
	var toks []exprTok
	i := 0
	for i < len(src) {
		c := src[i]
		switch {
		case c == ' ' || c == '\t' || c == '\r' || c == '\n':
			i++
			continue
		case c == '/' && i+1 < len(src) && src[i+1] == '/':
			for i < len(src) && src[i] != '\n' {
				i++
			}
			continue
		case c == '/' && i+1 < len(src) && src[i+1] == '*':
			end := strings.Index(src[i+2:], "*/")
			if end < 0 {
				return nil, &exprError{i, "unterminated comment"}
			}
			i += end + 4
			continue
		case c == '"':
			s, n, err := lexString(src, i+1, false)
			if err != nil {
				return nil, err
			}
			toks = append(toks, exprTok{kind: tokString, text: s, pos: i})
			i = n
			continue
		case c == '@' && i+1 < len(src) && src[i+1] == '"':
			s, n, err := lexString(src, i+2, true)
			if err != nil {
				return nil, err
			}
			toks = append(toks, exprTok{kind: tokString, text: s, pos: i})
			i = n
			continue
		case c == '$' && i+1 < len(src) && src[i+1] == '"':
			parts, n, err := lexInterpolated(src, i+2)
			if err != nil {
				return nil, err
			}
			toks = append(toks, exprTok{kind: tokInterp, parts: parts, pos: i})
			i = n
			continue
		case c == '\'':
			s, n, err := lexChar(src, i+1)
			if err != nil {
				return nil, err
			}
			toks = append(toks, exprTok{kind: tokChar, text: s, pos: i})
			i = n
			continue
		case c >= '0' && c <= '9':
			start := i
			isFloat := false
			for i < len(src) && (src[i] >= '0' && src[i] <= '9' || src[i] == '.' && i+1 < len(src) && src[i+1] >= '0' && src[i+1] <= '9') {
				if src[i] == '.' {
					isFloat = true
				}
				i++
			}
			text := src[start:i]
			if i < len(src) && strings.ContainsRune("dDfFmM", rune(src[i])) {
				isFloat = true
				i++
			} else if i < len(src) && strings.ContainsRune("lLuU", rune(src[i])) {
				i++
			}
			kind := tokInt
			if isFloat {
				kind = tokFloat
			}
			toks = append(toks, exprTok{kind: kind, text: text, pos: start})
			continue
		case c == '_' || c == '@' || unicode.IsLetter(rune(c)):
			start := i
			if c == '@' {
				i++
			}
			for i < len(src) && (src[i] == '_' || unicode.IsLetter(rune(src[i])) || unicode.IsDigit(rune(src[i]))) {
				i++
			}
			if i == start+1 && c == '@' {
				return nil, &exprError{start, "unexpected '@'"}
			}
			toks = append(toks, exprTok{kind: tokIdent, text: strings.TrimPrefix(src[start:i], "@"), pos: start})
			continue
		}
		matched := false
		for _, op := range exprOps {
			if strings.HasPrefix(src[i:], op) {
				toks = append(toks, exprTok{kind: tokOp, text: op, pos: i})
				i += len(op)
				matched = true
				break
			}
		}
		if !matched {
			return nil, &exprError{i, fmt.Sprintf("unexpected character %q", c)}
		}
	}
	return append(toks, exprTok{kind: tokEOF, pos: len(src)}), nil
}

func lexString(src string, i int, verbatim bool) (string, int, error) {
	var b strings.Builder
	start := i
	for i < len(src) {
		c := src[i]
		if c == '"' {
			if verbatim && i+1 < len(src) && src[i+1] == '"' {
				b.WriteByte('"')
				i += 2
				continue
			}
			return b.String(), i + 1, nil
		}
		if c == '\\' && !verbatim {
			r, n, err := lexEscape(src, i)
			if err != nil {
				return "", 0, err
			}
			b.WriteString(r)
			i = n
			continue
		}
		if c == '\n' && !verbatim {
			return "", 0, &exprError{i, "newline in string literal"}
		}
		b.WriteByte(c)
		i++
	}
	return "", 0, &exprError{start, "unterminated string literal"}
}

func lexEscape(src string, i int) (string, int, error) {
	if i+1 >= len(src) {
		return "", 0, &exprError{i, "unterminated escape sequence"}
	}
	switch src[i+1] {
	case 'n':
		return "\n", i + 2, nil
	case 'r':
		return "\r", i + 2, nil
	case 't':
		return "\t", i + 2, nil
	case '0':
		return "\x00", i + 2, nil
	case '\\', '"', '\'':
		return string(src[i+1]), i + 2, nil
	case 'u':
		if i+6 <= len(src) {
			if v, err := strconv.ParseUint(src[i+2:i+6], 16, 32); err == nil {
				return string(rune(v)), i + 6, nil
			}
		}
	}
	return "", 0, &exprError{i, fmt.Sprintf("unrecognized escape sequence \\%c", src[i+1])}
}

func lexChar(src string, i int) (string, int, error) {
	if i < len(src) && src[i] == '\\' {
		s, n, err := lexEscape(src, i)
		if err != nil {
			return "", 0, err
		}
		if n >= len(src) || src[n] != '\'' {
			return "", 0, &exprError{i, "unterminated character literal"}
		}
		return s, n + 1, nil
	}
	for j := i; j < len(src); j++ {
		if src[j] == '\'' {
			if j == i {
				return "", 0, &exprError{i, "empty character literal"}
			}
			return src[i:j], j + 1, nil
		}
	}
	return "", 0, &exprError{i, "unterminated character literal"}
}

// lexInterpolated reads a $"..." literal into its text runs and holes; a
// hole's source is parsed as its own expression.
func lexInterpolated(src string, i int) ([]interpPart, int, error) {
	var parts []interpPart
	var b strings.Builder
	start := i
	for i < len(src) {
		c := src[i]
		switch {
		case c == '"':
			if b.Len() > 0 {
				parts = append(parts, interpPart{text: b.String()})
			}
			return parts, i + 1, nil
		case c == '{' && i+1 < len(src) && src[i+1] == '{':
			b.WriteByte('{')
			i += 2
		case c == '}' && i+1 < len(src) && src[i+1] == '}':
			b.WriteByte('}')
			i += 2
		case c == '{':
			if b.Len() > 0 {
				parts = append(parts, interpPart{text: b.String()})
				b.Reset()
			}
			end, err := scanBalanced(src, i+1, '}')
			if err != nil {
				return nil, 0, err
			}
			hole := src[i+1 : end]
			if strings.ContainsAny(hole, ":") && !strings.ContainsAny(hole, "?\"") {
				return nil, 0, &exprError{i, "format specifiers in interpolated strings are not supported"}
			}
			parts = append(parts, interpPart{expr: hole, hole: true})
			i = end + 1
		case c == '\\':
			r, n, err := lexEscape(src, i)
			if err != nil {
				return nil, 0, err
			}
			b.WriteString(r)
			i = n
		default:
			b.WriteByte(c)
			i++
		}
	}
	return nil, 0, &exprError{start, "unterminated interpolated string"}
}

// scanBalanced finds the close that ends the run starting at i, skipping
// nested brackets and C# string and character literals.
func scanBalanced(src string, i int, close byte) (int, error) {
	var stack []byte
	start := i
	for i < len(src) {
		c := src[i]
		switch {
		case c == '"' || c == '@' && i+1 < len(src) && src[i+1] == '"' || c == '$' && i+1 < len(src) && src[i+1] == '"':
			var err error
			switch c {
			case '@':
				_, i, err = lexString(src, i+2, true)
			case '$':
				_, i, err = lexInterpolated(src, i+2)
			default:
				_, i, err = lexString(src, i+1, false)
			}
			if err != nil {
				return 0, err
			}
			continue
		case c == '\'':
			_, n, err := lexChar(src, i+1)
			if err != nil {
				return 0, err
			}
			i = n
			continue
		case c == '(' || c == '[' || c == '{':
			stack = append(stack, map[byte]byte{'(': ')', '[': ']', '{': '}'}[c])
		case c == ')' || c == ']' || c == '}':
			if len(stack) == 0 {
				if c == close {
					return i, nil
				}
				return 0, &exprError{i, fmt.Sprintf("unbalanced %q", c)}
			}
			if stack[len(stack)-1] != c {
				return 0, &exprError{i, fmt.Sprintf("unbalanced %q", c)}
			}
			stack = stack[:len(stack)-1]
		}
		i++
	}
	return 0, &exprError{start, fmt.Sprintf("missing %q", close)}
}

type exprNode interface{}

type (
	litNode    struct{ v any }
	identNode  struct{ name string }
	memberNode struct {
		x        exprNode
		name     string
		nullCond bool
	}
	callNode struct {
		x        exprNode // a memberNode or identNode naming the method
		typeArgs []string
		args     []argNode
	}
	argNode struct {
		name    string
		x       exprNode
		out     bool
		outDecl bool
	}
	indexNode struct {
		x        exprNode
		key      exprNode
		nullCond bool
	}
	unaryNode struct {
		op string
		x  exprNode
	}
	binaryNode struct {
		op   string
		l, r exprNode
	}
	condNode struct{ c, a, b exprNode }
	castNode struct {
		typ string
		x   exprNode
	}
	isNode struct {
		x   exprNode
		typ string
	}
	interpNode struct{ parts []interpEval }
	interpEval struct {
		text string
		x    exprNode
	}
)

type (
	declStmt struct {
		name string
		x    exprNode
	}
	assignStmt struct {
		name string
		op   string
		x    exprNode
	}
	ifStmt struct {
		c          exprNode
		then, els_ []exprStmt
	}
	foreachStmt struct {
		name string
		x    exprNode
		body []exprStmt
	}
	returnStmt struct{ x exprNode }
	exprStmtX  struct{ x exprNode }
)

type exprStmt interface{}

// apimExpr is one compiled policy expression.
type apimExpr struct {
	source string
	single exprNode   // @(…)
	block  []exprStmt // @{…}
}

// The C# keyword types a cast, a generic argument or a declaration may name.
var exprKeywordTypes = map[string]string{
	"string": "string", "String": "string", "System.String": "string",
	"int": "int", "Int32": "int", "System.Int32": "int", "long": "int", "Int64": "int", "System.Int64": "int", "short": "int", "byte": "int",
	"bool": "bool", "Boolean": "bool", "System.Boolean": "bool",
	"double": "double", "Double": "double", "float": "double", "Single": "double", "decimal": "double", "Decimal": "double",
	"object": "object", "Object": "object", "char": "char", "Char": "char",
	"string[]": "string[]", "byte[]": "byte[]", "var": "var",
	"DateTime": "DateTime", "TimeSpan": "TimeSpan", "Guid": "Guid",
}

type exprParser struct {
	toks   []exprTok
	i      int
	scopes []map[string]bool
}

func (p *exprParser) peek() exprTok { return p.toks[p.i] }
func (p *exprParser) peekAt(n int) exprTok {
	if p.i+n < len(p.toks) {
		return p.toks[p.i+n]
	}
	return p.toks[len(p.toks)-1]
}
func (p *exprParser) next() exprTok {
	t := p.toks[p.i]
	if t.kind != tokEOF {
		p.i++
	}
	return t
}
func (p *exprParser) isOp(text string) bool { t := p.peek(); return t.kind == tokOp && t.text == text }
func (p *exprParser) isIdent(text string) bool {
	t := p.peek()
	return t.kind == tokIdent && t.text == text
}
func (p *exprParser) expectOp(text string) error {
	if !p.isOp(text) {
		return p.errf("expected %q", text)
	}
	p.next()
	return nil
}
func (p *exprParser) errf(format string, args ...any) error {
	return &exprError{p.peek().pos, fmt.Sprintf(format, args...)}
}

func (p *exprParser) declare(name string) { p.scopes[len(p.scopes)-1][name] = true }
func (p *exprParser) declared(name string) bool {
	for i := len(p.scopes) - 1; i >= 0; i-- {
		if p.scopes[i][name] {
			return true
		}
	}
	return false
}

// compileApimExpr compiles the source inside @( ) when block is false and
// inside @{ } when it is true.
func compileApimExpr(source string, block bool) (*apimExpr, error) {
	toks, err := lexExpr(source)
	if err != nil {
		return nil, err
	}
	p := &exprParser{toks: toks, scopes: []map[string]bool{{}}}
	e := &apimExpr{source: source}
	if block {
		for p.peek().kind != tokEOF {
			s, err := p.statement()
			if err != nil {
				return nil, err
			}
			e.block = append(e.block, s)
		}
		if !blockReturns(e.block) {
			return nil, &exprError{len(source), "not all code paths return a value"}
		}
		return e, nil
	}
	x, err := p.expr()
	if err != nil {
		return nil, err
	}
	if p.peek().kind != tokEOF {
		return nil, p.errf("unexpected %q", p.peek().text)
	}
	e.single = x
	return e, nil
}

func blockReturns(stmts []exprStmt) bool {
	for _, s := range stmts {
		switch s := s.(type) {
		case returnStmt:
			return true
		case ifStmt:
			if s.els_ != nil && blockReturns(s.then) && blockReturns(s.els_) {
				return true
			}
		}
	}
	return false
}

func (p *exprParser) block() ([]exprStmt, error) {
	p.scopes = append(p.scopes, map[string]bool{})
	defer func() { p.scopes = p.scopes[:len(p.scopes)-1] }()
	if !p.isOp("{") {
		s, err := p.statement()
		if err != nil {
			return nil, err
		}
		return []exprStmt{s}, nil
	}
	p.next()
	var out []exprStmt
	for !p.isOp("}") {
		if p.peek().kind == tokEOF {
			return nil, p.errf("expected \"}\"")
		}
		s, err := p.statement()
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	p.next()
	return out, nil
}

func (p *exprParser) statement() (exprStmt, error) {
	t := p.peek()
	if t.kind == tokIdent {
		switch t.text {
		case "return":
			p.next()
			x, err := p.expr()
			if err != nil {
				return nil, err
			}
			return returnStmt{x}, p.expectOp(";")
		case "if":
			p.next()
			if err := p.expectOp("("); err != nil {
				return nil, err
			}
			c, err := p.expr()
			if err != nil {
				return nil, err
			}
			if err := p.expectOp(")"); err != nil {
				return nil, err
			}
			then, err := p.block()
			if err != nil {
				return nil, err
			}
			s := ifStmt{c: c, then: then}
			if p.isIdent("else") {
				p.next()
				els, err := p.block()
				if err != nil {
					return nil, err
				}
				s.els_ = els
			}
			return s, nil
		case "foreach":
			p.next()
			if err := p.expectOp("("); err != nil {
				return nil, err
			}
			if _, ok := p.typeName(); !ok {
				return nil, p.errf("expected the loop variable's type")
			}
			name := p.next()
			if name.kind != tokIdent || !p.isIdent("in") {
				return nil, p.errf("expected \"in\"")
			}
			p.next()
			x, err := p.expr()
			if err != nil {
				return nil, err
			}
			if err := p.expectOp(")"); err != nil {
				return nil, err
			}
			p.scopes = append(p.scopes, map[string]bool{name.text: true})
			body, err := p.block()
			p.scopes = p.scopes[:len(p.scopes)-1]
			if err != nil {
				return nil, err
			}
			return foreachStmt{name: name.text, x: x, body: body}, nil
		case "while", "for", "do", "switch", "try", "throw", "using", "goto", "break", "continue":
			return nil, p.errf("the %q statement is not supported", t.text)
		}
		// A declaration is a type followed by a new name and "=".
		save := p.i
		if _, ok := p.typeName(); ok && p.peek().kind == tokIdent && p.peekAt(1).kind == tokOp && p.peekAt(1).text == "=" {
			name := p.next().text
			p.next()
			x, err := p.expr()
			if err != nil {
				return nil, err
			}
			p.declare(name)
			return declStmt{name: name, x: x}, p.expectOp(";")
		}
		p.i = save
		if typ, ok := p.typeName(); ok && p.peek().kind == tokIdent && p.peekAt(1).kind == tokOp && p.peekAt(1).text == ";" {
			if typ == "var" {
				return nil, p.errf("implicitly-typed variables must be initialized")
			}
			name := p.next().text
			p.next()
			p.declare(name)
			return declStmt{name: name, x: litNode{nil}}, nil
		}
		p.i = save
		if p.peekAt(1).kind == tokOp {
			switch op := p.peekAt(1).text; op {
			case "=", "+=", "-=", "*=", "/=", "%=", "??=":
				if !p.declared(t.text) {
					return nil, p.errf("the name %q does not exist in the current context", t.text)
				}
				p.next()
				p.next()
				x, err := p.expr()
				if err != nil {
					return nil, err
				}
				return assignStmt{name: t.text, op: op, x: x}, p.expectOp(";")
			case "++", "--":
				if !p.declared(t.text) {
					return nil, p.errf("the name %q does not exist in the current context", t.text)
				}
				p.next()
				p.next()
				return assignStmt{name: t.text, op: op[:1] + "=", x: litNode{int64(1)}}, p.expectOp(";")
			}
		}
	}
	if p.isOp("{") {
		body, err := p.block()
		if err != nil {
			return nil, err
		}
		return ifStmt{c: litNode{true}, then: body, els_: []exprStmt{}}, nil
	}
	x, err := p.expr()
	if err != nil {
		return nil, err
	}
	if _, ok := x.(callNode); !ok {
		return nil, p.errf("only assignment, call, increment, decrement and new object expressions can be used as a statement")
	}
	return exprStmtX{x}, p.expectOp(";")
}

// typeName reads a type at the cursor: a keyword type or a dotted name, with
// an array or nullable suffix.
func (p *exprParser) typeName() (string, bool) {
	save := p.i
	t := p.peek()
	if t.kind != tokIdent {
		return "", false
	}
	name := p.next().text
	for p.isOp(".") && p.peekAt(1).kind == tokIdent {
		p.next()
		name += "." + p.next().text
	}
	if p.isOp("<") {
		// Generic types such as Dictionary<string, string> are not supported.
		p.i = save
		return "", false
	}
	if p.isOp("[") && p.peekAt(1).kind == tokOp && p.peekAt(1).text == "]" {
		p.next()
		p.next()
		name += "[]"
	}
	if p.isOp("?") && (p.peekAt(1).kind == tokIdent || p.peekAt(1).kind == tokOp && p.peekAt(1).text == ")") {
		p.next()
	}
	return name, true
}

func (p *exprParser) expr() (exprNode, error) { return p.conditional() }

func (p *exprParser) conditional() (exprNode, error) {
	c, err := p.coalesce()
	if err != nil {
		return nil, err
	}
	if !p.isOp("?") {
		return c, nil
	}
	p.next()
	a, err := p.expr()
	if err != nil {
		return nil, err
	}
	if err := p.expectOp(":"); err != nil {
		return nil, err
	}
	b, err := p.expr()
	if err != nil {
		return nil, err
	}
	return condNode{c, a, b}, nil
}

func (p *exprParser) coalesce() (exprNode, error) {
	l, err := p.binary(0)
	if err != nil {
		return nil, err
	}
	if p.isOp("??") {
		p.next()
		r, err := p.coalesce()
		if err != nil {
			return nil, err
		}
		return binaryNode{"??", l, r}, nil
	}
	return l, nil
}

var exprBinaryLevels = [][]string{
	{"||"}, {"&&"}, {"|"}, {"^"}, {"&"}, {"==", "!="}, {"<", ">", "<=", ">="}, {"<<", ">>"}, {"+", "-"}, {"*", "/", "%"},
}

func (p *exprParser) binary(level int) (exprNode, error) {
	if level == len(exprBinaryLevels) {
		return p.unary()
	}
	l, err := p.binary(level + 1)
	if err != nil {
		return nil, err
	}
	for {
		t := p.peek()
		if level == 6 && t.kind == tokIdent && (t.text == "is" || t.text == "as") {
			p.next()
			typ, ok := p.typeName()
			if !ok {
				return nil, p.errf("expected a type")
			}
			kt, known := exprKeywordTypes[typ]
			if !known || kt == "var" {
				return nil, p.errf("the type %q is not supported", typ)
			}
			if t.text == "is" {
				l = isNode{l, kt}
			} else {
				l = condNode{isNode{l, kt}, castNode{kt, l}, litNode{nil}}
			}
			continue
		}
		matched := ""
		if t.kind == tokOp {
			for _, op := range exprBinaryLevels[level] {
				if t.text == op {
					matched = op
				}
			}
		}
		if matched == "" {
			return l, nil
		}
		p.next()
		r, err := p.binary(level + 1)
		if err != nil {
			return nil, err
		}
		l = binaryNode{matched, l, r}
	}
}

func (p *exprParser) unary() (exprNode, error) {
	t := p.peek()
	if t.kind == tokOp {
		switch t.text {
		case "!", "-", "+", "~":
			p.next()
			x, err := p.unary()
			if err != nil {
				return nil, err
			}
			return unaryNode{t.text, x}, nil
		case "(":
			if typ, ok := p.castAhead(); ok {
				x, err := p.unary()
				if err != nil {
					return nil, err
				}
				return castNode{typ, x}, nil
			}
		case "++", "--":
			return nil, p.errf("increment and decrement are supported only as statements")
		}
	}
	return p.postfix()
}

// castAhead reads "(type)" when it begins a cast.
func (p *exprParser) castAhead() (string, bool) {
	save := p.i
	p.next()
	typ, ok := p.typeName()
	if !ok || !p.isOp(")") {
		p.i = save
		return "", false
	}
	p.next()
	kt, known := exprKeywordTypes[typ]
	nt := p.peek()
	startsOperand := nt.kind == tokIdent || nt.kind == tokInt || nt.kind == tokFloat || nt.kind == tokString || nt.kind == tokChar || nt.kind == tokInterp ||
		nt.kind == tokOp && (nt.text == "(" || nt.text == "!" || nt.text == "~")
	if !known || kt == "var" || !startsOperand {
		// A parenthesized expression, or an interface or Newtonsoft cast such
		// as (IResponse) or (JObject), which parses as one and fails there.
		p.i = save
		return "", false
	}
	return kt, true
}

func (p *exprParser) postfix() (exprNode, error) {
	x, err := p.primary()
	if err != nil {
		return nil, err
	}
	for {
		t := p.peek()
		if t.kind != tokOp {
			return x, nil
		}
		switch t.text {
		case ".", "?.":
			p.next()
			name := p.next()
			if name.kind != tokIdent {
				return nil, p.errf("expected a member name")
			}
			x = memberNode{x: x, name: name.text, nullCond: t.text == "?."}
		case "(":
			args, err := p.arguments()
			if err != nil {
				return nil, err
			}
			x = callNode{x: x, args: args}
		case "<":
			if _, ok := x.(memberNode); !ok {
				return x, nil
			}
			save := p.i
			typeArgs, ok := p.typeArguments()
			if !ok || !p.isOp("(") {
				p.i = save
				return x, nil
			}
			args, err := p.arguments()
			if err != nil {
				return nil, err
			}
			x = callNode{x: x, typeArgs: typeArgs, args: args}
		case "[", "?[":
			p.next()
			key, err := p.expr()
			if err != nil {
				return nil, err
			}
			if err := p.expectOp("]"); err != nil {
				return nil, err
			}
			x = indexNode{x: x, key: key, nullCond: t.text == "?["}
		case "=>":
			return nil, p.errf("lambda expressions are not supported")
		default:
			return x, nil
		}
	}
}

func (p *exprParser) typeArguments() ([]string, bool) {
	p.next()
	var out []string
	for {
		typ, ok := p.typeName()
		if !ok {
			return nil, false
		}
		out = append(out, typ)
		if p.isOp(",") {
			p.next()
			continue
		}
		if p.isOp(">") {
			p.next()
			return out, true
		}
		return nil, false
	}
}

func (p *exprParser) arguments() ([]argNode, error) {
	p.next()
	var args []argNode
	for !p.isOp(")") {
		var a argNode
		if p.peek().kind == tokIdent && p.peekAt(1).kind == tokOp && p.peekAt(1).text == ":" {
			a.name = p.next().text
			p.next()
		}
		if p.isIdent("out") {
			p.next()
			a.out = true
			if p.peek().kind == tokIdent && p.peekAt(1).kind == tokIdent {
				if _, ok := p.typeName(); !ok {
					return nil, p.errf("expected a type")
				}
				a.outDecl = true
			}
			name := p.next()
			if name.kind != tokIdent {
				return nil, p.errf("expected an out variable")
			}
			if a.outDecl {
				p.declare(name.text)
			} else if !p.declared(name.text) {
				return nil, &exprError{name.pos, fmt.Sprintf("the name %q does not exist in the current context", name.text)}
			}
			a.x = identNode{name.text}
		} else {
			x, err := p.expr()
			if err != nil {
				return nil, err
			}
			a.x = x
		}
		args = append(args, a)
		if p.isOp(",") {
			p.next()
			continue
		}
		if !p.isOp(")") {
			return nil, p.errf("expected \",\" or \")\"")
		}
	}
	p.next()
	return args, nil
}

// The static types and namespaces an expression may name.
var exprStaticTypes = map[string]bool{
	"string": true, "String": true, "int": true, "Int32": true, "long": true, "Int64": true, "double": true, "Double": true,
	"bool": true, "Boolean": true, "char": true, "Char": true, "Convert": true, "Math": true, "DateTime": true, "TimeSpan": true,
	"Guid": true, "Encoding": true, "Uri": true, "WebUtility": true, "StringComparison": true, "StringSplitOptions": true,
	"System": true, "Text": true, "Net": true, "DateTimeKind": true,
}

func (p *exprParser) primary() (exprNode, error) {
	t := p.next()
	switch t.kind {
	case tokInt:
		v, err := strconv.ParseInt(t.text, 10, 64)
		if err != nil {
			return nil, &exprError{t.pos, "integral constant is too large"}
		}
		return litNode{v}, nil
	case tokFloat:
		v, err := strconv.ParseFloat(t.text, 64)
		if err != nil {
			return nil, &exprError{t.pos, "invalid real literal"}
		}
		return litNode{v}, nil
	case tokString:
		return litNode{t.text}, nil
	case tokChar:
		r := []rune(t.text)
		if len(r) != 1 {
			return nil, &exprError{t.pos, "too many characters in character literal"}
		}
		return litNode{csChar(r[0])}, nil
	case tokInterp:
		n := interpNode{}
		for _, part := range t.parts {
			if !part.hole {
				n.parts = append(n.parts, interpEval{text: part.text})
				continue
			}
			toks, err := lexExpr(part.expr)
			if err != nil {
				return nil, err
			}
			sub := &exprParser{toks: toks, scopes: p.scopes}
			x, err := sub.expr()
			if err != nil {
				return nil, err
			}
			if sub.peek().kind != tokEOF {
				return nil, &exprError{t.pos, "unexpected token in interpolation"}
			}
			n.parts = append(n.parts, interpEval{x: x})
		}
		return n, nil
	case tokIdent:
		switch t.text {
		case "true":
			return litNode{true}, nil
		case "false":
			return litNode{false}, nil
		case "null":
			return litNode{nil}, nil
		case "new":
			return nil, &exprError{t.pos, "object creation expressions are not supported"}
		case "typeof", "nameof", "default", "checked", "unchecked", "await", "this", "base", "throw":
			return nil, &exprError{t.pos, fmt.Sprintf("the %q expression is not supported", t.text)}
		}
		if t.text == "context" || p.declared(t.text) || exprStaticTypes[t.text] {
			return identNode{t.text}, nil
		}
		return nil, &exprError{t.pos, fmt.Sprintf("the name %q does not exist in the current context", t.text)}
	case tokOp:
		if t.text == "(" {
			x, err := p.expr()
			if err != nil {
				return nil, err
			}
			return x, p.expectOp(")")
		}
	}
	if t.kind == tokEOF {
		return nil, &exprError{t.pos, "unexpected end of expression"}
	}
	return nil, &exprError{t.pos, fmt.Sprintf("unexpected %q", t.text)}
}

// checkApimExpr refuses, when a policy is saved, the calls whose type
// argument the interpreter cannot produce.
func checkApimExpr(e *apimExpr) error {
	var walk func(n any) error
	walk = func(n any) error {
		switch n := n.(type) {
		case callNode:
			for _, typ := range n.typeArgs {
				if kt, ok := exprKeywordTypes[typ]; !ok || kt == "var" {
					return &exprError{0, fmt.Sprintf("the type argument %q is not supported", typ)}
				}
			}
			if err := walk(n.x); err != nil {
				return err
			}
			for _, a := range n.args {
				if err := walk(a.x); err != nil {
					return err
				}
			}
		case memberNode:
			return walk(n.x)
		case indexNode:
			if err := walk(n.x); err != nil {
				return err
			}
			return walk(n.key)
		case unaryNode:
			return walk(n.x)
		case binaryNode:
			if err := walk(n.l); err != nil {
				return err
			}
			return walk(n.r)
		case condNode:
			for _, x := range []exprNode{n.c, n.a, n.b} {
				if err := walk(x); err != nil {
					return err
				}
			}
		case castNode:
			return walk(n.x)
		case isNode:
			return walk(n.x)
		case interpNode:
			for _, part := range n.parts {
				if part.x != nil {
					if err := walk(part.x); err != nil {
						return err
					}
				}
			}
		case declStmt:
			return walk(n.x)
		case assignStmt:
			return walk(n.x)
		case returnStmt:
			return walk(n.x)
		case exprStmtX:
			return walk(n.x)
		case ifStmt:
			if err := walk(n.c); err != nil {
				return err
			}
			for _, s := range append(append([]exprStmt{}, n.then...), n.els_...) {
				if err := walk(s); err != nil {
					return err
				}
			}
		case foreachStmt:
			if err := walk(n.x); err != nil {
				return err
			}
			for _, s := range n.body {
				if err := walk(s); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if e.single != nil {
		return walk(e.single)
	}
	for _, s := range e.block {
		if err := walk(s); err != nil {
			return err
		}
	}
	return nil
}
