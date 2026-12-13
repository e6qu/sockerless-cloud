package velocity

import (
	"errors"
	"fmt"
	"math/big"
	"strconv"
	"strings"
)

// maxNesting bounds block, expression and string-literal nesting so a
// hostile template cannot exhaust the goroutine stack.
const maxNesting = 1000

var directives = map[string]bool{
	"if": true, "elseif": true, "else": true, "end": true, "foreach": true, "set": true,
	"macro": true, "break": true, "stop": true,
	"define": true, "evaluate": true, "parse": true, "include": true, "literal": true,
}

type parser struct {
	name  string
	src   string
	pos   int
	start int
	end   int
	// inStr marks the body of an interpolated double-quoted literal, where
	// "" stands for one quote.
	inStr  bool
	depth  int
	macros map[string]*macroDef
	known  map[string]bool
}

type parseError struct{ err *Error }

// terminator is the #end, #else or #elseif that closed a node list; an empty
// word means the source ran out.
type terminator struct {
	word string
	off  int
}

func (p *parser) failf(off int, format string, args ...any) {
	line, col := position(p.src, off)
	panic(parseError{&Error{Template: p.name, Line: line, Column: col, Err: fmt.Errorf(format, args...)}})
}

func (p *parser) parseTemplate() (nodes []node, err error) {
	defer func() {
		if r := recover(); r != nil {
			pe, ok := r.(parseError)
			if !ok {
				panic(r)
			}
			err = pe.err
		}
	}()
	nodes, t := p.parseNodes()
	if t.word != "" {
		p.failf(t.off, "#%s has no open #if, #foreach or #macro", t.word)
	}
	return nodes, nil
}

// try runs fn and reports whether it parsed; on failure it rewinds.
func (p *parser) try(fn func()) (ok bool) {
	pos, depth := p.pos, p.depth
	defer func() {
		if r := recover(); r != nil {
			if _, isParse := r.(parseError); !isParse {
				panic(r)
			}
			p.pos, p.depth = pos, depth
			ok = false
		}
	}()
	fn()
	return true
}

func (p *parser) enter(off int) {
	p.depth++
	if p.depth > maxNesting {
		p.failf(off, "template nests deeper than %d levels", maxNesting)
	}
}

func (p *parser) leave() { p.depth-- }

type textBuilder struct {
	nodes   []node
	text    []byte
	textOff int
	// nodeEnd is the source offset just past the last construct that was
	// not plain text.
	nodeEnd int
}

func (b *textBuilder) appendText(off int, s string) {
	if len(b.text) == 0 {
		b.textOff = off
	}
	b.text = append(b.text, s...)
}

func (b *textBuilder) flush() {
	if len(b.text) > 0 {
		b.nodes = append(b.nodes, &textNode{off: b.textOff, text: string(b.text)})
		b.text = nil
	}
}

func (b *textBuilder) add(n node, end int) {
	b.flush()
	if n != nil {
		b.nodes = append(b.nodes, n)
	}
	b.nodeEnd = end
}

func (p *parser) parseNodes() ([]node, terminator) {
	b := textBuilder{nodeEnd: p.pos}
	for p.pos < p.end {
		switch p.src[p.pos] {
		case '$':
			if ref := p.reference(true); ref != nil {
				b.add(&refNode{ref: ref}, p.pos)
				continue
			}
			b.appendText(p.pos, "$")
			p.pos++
		case '\\':
			p.backslashes(&b)
		case '#':
			if t, done := p.hash(&b); done {
				b.flush()
				return b.nodes, t
			}
		case '"':
			b.appendText(p.pos, `"`)
			p.pos++
			if p.inStr && p.pos < p.end && p.src[p.pos] == '"' {
				p.pos++
			}
		default:
			n := strings.IndexAny(p.src[p.pos:p.end], `$#\"`)
			if n < 0 {
				n = p.end - p.pos
			}
			b.appendText(p.pos, p.src[p.pos:p.pos+n])
			p.pos += n
		}
	}
	b.flush()
	return b.nodes, terminator{}
}

// backslashes handles a run of backslashes. Before a reference or a
// directive Velocity halves the run, and an odd run escapes what follows.
func (p *parser) backslashes(b *textBuilder) {
	start := p.pos
	for p.pos < p.end && p.src[p.pos] == '\\' {
		p.pos++
	}
	k := p.pos - start
	if p.pos < p.end {
		switch p.src[p.pos] {
		case '$':
			if ref := p.reference(true); ref != nil {
				b.add(&refNode{ref: ref, escapes: k}, p.pos)
				return
			}
		case '#':
			if word, _, next := p.directiveWord(p.pos); word != "" && (directives[word] || p.known[word]) {
				b.appendText(start, strings.Repeat(`\`, k/2))
				if k%2 == 1 {
					b.appendText(p.pos, p.src[p.pos:next])
					p.pos = next
				}
				return
			}
		}
	}
	b.appendText(start, p.src[start:p.pos])
}

// directiveWord reads the name after the # at off, braced as #{name} or
// not; next is the offset after it.
func (p *parser) directiveWord(off int) (word string, braced bool, next int) {
	i := off + 1
	if i < p.end && p.src[i] == '{' {
		braced = true
		i++
	}
	j := i
	if j < p.end && isLetter(p.src[j]) {
		for j < p.end && (isLetter(p.src[j]) || isDigit(p.src[j]) || p.src[j] == '_') {
			j++
		}
	}
	if j == i {
		return "", false, off
	}
	word = p.src[i:j]
	if braced {
		if j >= p.end || p.src[j] != '}' {
			return "", false, off
		}
		j++
	}
	return word, braced, j
}

// hash handles a # in text: a comment, an unparsed block, a directive, a
// macro call, or a literal #. done reports a block terminator.
func (p *parser) hash(b *textBuilder) (t terminator, done bool) {
	off := p.pos
	rest := p.src[off:p.end]
	switch {
	case strings.HasPrefix(rest, "##"):
		p.pos = p.end
		if n := strings.IndexAny(rest, "\r\n"); n >= 0 {
			p.pos = off + n + 1
			if rest[n] == '\r' && p.pos < p.end && p.src[p.pos] == '\n' {
				p.pos++
			}
		}
		b.add(nil, p.pos)
		return t, false
	case strings.HasPrefix(rest, "#*"):
		n := strings.Index(rest[2:], "*#")
		if n < 0 {
			p.failf(off, "#* comment has no closing *#")
		}
		p.pos = off + 2 + n + 2
		b.add(nil, p.pos)
		return t, false
	case strings.HasPrefix(rest, "#[["):
		n := strings.Index(rest[3:], "]]#")
		if n < 0 {
			p.failf(off, "#[[ block has no closing ]]#")
		}
		b.appendText(off+3, rest[3:3+n])
		p.pos = off + 3 + n + 3
		b.add(nil, p.pos)
		return t, false
	}
	word, braced, next := p.directiveWord(off)
	switch word {
	case "":
	case "if":
		p.pos = next
		b.add(p.parseIf(off), p.pos)
		return t, false
	case "elseif", "else", "end":
		p.pos = next
		if !braced && word != "elseif" {
			p.gobbleNewline()
		}
		return terminator{word: word, off: off}, true
	case "foreach":
		p.pos = next
		b.add(p.parseForeach(off), p.pos)
		return t, false
	case "set":
		p.trimIndent(b, off)
		p.pos = next
		b.add(p.parseSet(off), p.pos)
		return t, false
	case "macro":
		p.pos = next
		p.parseMacro(off)
		b.add(nil, p.pos)
		return t, false
	case "break":
		p.pos = next
		n := &breakNode{off: off}
		if p.pos < p.end && p.src[p.pos] == '(' {
			p.pos++
			n.scope = p.expr()
			p.closeParen("#break")
		}
		b.add(n, p.pos)
		return t, false
	case "stop":
		p.pos = next
		b.add(&stopNode{off: off}, p.pos)
		return t, false
	case "define", "evaluate", "parse", "include", "literal":
		p.failf(off, "#%s is not supported", word)
	default:
		if p.known[word] && p.parenFollows(next) {
			p.pos = next
			b.add(p.parseCall(off, word), p.pos)
			return t, false
		}
	}
	b.appendText(off, "#")
	p.pos = off + 1
	return t, false
}

// trimIndent drops the spaces and tabs before a #set when they start a line
// or follow a directive or reference, as Velocity 1.7's #set token does.
func (p *parser) trimIndent(b *textBuilder, off int) {
	i := off
	for i > p.start && (p.src[i-1] == ' ' || p.src[i-1] == '\t') {
		i--
	}
	if i == off {
		return
	}
	if i == p.start || i == b.nodeEnd || p.src[i-1] == '\n' || p.src[i-1] == '\r' {
		if n := off - i; n <= len(b.text) {
			b.text = b.text[:len(b.text)-n]
		}
	}
}

func (p *parser) gobbleNewline() {
	i := p.pos
	for i < p.end && (p.src[i] == ' ' || p.src[i] == '\t') {
		i++
	}
	if i >= p.end {
		return
	}
	switch p.src[i] {
	case '\n':
		p.pos = i + 1
	case '\r':
		p.pos = i + 1
		if p.pos < p.end && p.src[p.pos] == '\n' {
			p.pos++
		}
	}
}

func (p *parser) parenFollows(i int) bool {
	for i < p.end && (p.src[i] == ' ' || p.src[i] == '\t') {
		i++
	}
	return i < p.end && p.src[i] == '('
}

func (p *parser) openParen(what string) {
	for p.pos < p.end && (p.src[p.pos] == ' ' || p.src[p.pos] == '\t') {
		p.pos++
	}
	p.expect('(', what)
}

func (p *parser) closeParen(what string) {
	p.skipSpace()
	p.expect(')', what)
	p.gobbleNewline()
}

func (p *parser) expect(c byte, what string) {
	if p.pos >= p.end || p.src[p.pos] != c {
		p.failf(p.pos, "expected %q in %s", c, what)
	}
	p.pos++
}

func (p *parser) parenExpr(what string) expr {
	p.openParen(what)
	e := p.expr()
	p.closeParen(what)
	return e
}

func (p *parser) parseIf(off int) node {
	p.enter(off)
	defer p.leave()
	n := &ifNode{off: off}
	cond := p.parenExpr("#if")
	for {
		body, t := p.parseNodes()
		n.conds = append(n.conds, cond)
		n.bodies = append(n.bodies, body)
		switch t.word {
		case "elseif":
			cond = p.parenExpr("#elseif")
		case "else":
			els, t2 := p.parseNodes()
			switch t2.word {
			case "end":
				n.els = els
				return n
			case "":
				p.failf(off, "#if has no matching #end")
			default:
				p.failf(t2.off, "#%s follows #else", t2.word)
			}
		case "end":
			return n
		default:
			p.failf(off, "#if has no matching #end")
		}
	}
}

func (p *parser) parseForeach(off int) node {
	p.enter(off)
	defer p.leave()
	p.openParen("#foreach")
	p.skipSpace()
	item := p.simpleReference("#foreach")
	p.skipSpace()
	if !p.keyword("in") {
		p.failf(p.pos, "expected in after the #foreach variable")
	}
	iter := p.expr()
	p.closeParen("#foreach")
	body, t := p.parseNodes()
	if t.word != "end" {
		if t.word == "" {
			p.failf(off, "#foreach has no matching #end")
		}
		p.failf(t.off, "#%s inside #foreach has no #if", t.word)
	}
	return &foreachNode{off: off, item: item, iter: iter, body: body}
}

func (p *parser) simpleReference(what string) string {
	if p.pos >= p.end || p.src[p.pos] != '$' {
		p.failf(p.pos, "expected a $reference in %s", what)
	}
	ref := p.reference(false)
	if len(ref.mods) > 0 {
		p.failf(ref.off, "%s takes a plain $name, not %s", what, ref.literal)
	}
	return ref.name
}

func (p *parser) parseSet(off int) node {
	p.openParen("#set")
	p.skipSpace()
	if p.pos >= p.end || p.src[p.pos] != '$' {
		p.failf(p.pos, "#set needs a $reference before =")
	}
	lhs := p.reference(false)
	if n := len(lhs.mods); n > 0 && lhs.mods[n-1].kind == modMethod {
		p.failf(lhs.off, "#set cannot assign to the method call %s", lhs.literal)
	}
	p.skipSpace()
	p.expect('=', "#set")
	rhs := p.expr()
	p.closeParen("#set")
	return &setNode{off: off, lhs: lhs, rhs: rhs}
}

func (p *parser) parseMacro(off int) {
	p.openParen("#macro")
	p.skipSpace()
	name := p.word()
	if name == "" {
		p.failf(p.pos, "#macro needs a name")
	}
	if directives[name] {
		p.failf(off, "#macro cannot redefine the directive #%s", name)
	}
	def := &macroDef{}
	for {
		p.skipSpace()
		if p.pos < p.end && p.src[p.pos] == ',' {
			p.pos++
			continue
		}
		if p.pos < p.end && p.src[p.pos] == ')' {
			break
		}
		def.params = append(def.params, p.simpleReference("#macro"))
	}
	p.closeParen("#macro")
	p.macros[name] = def
	p.known[name] = true
	p.enter(off)
	body, t := p.parseNodes()
	p.leave()
	if t.word != "end" {
		if t.word == "" {
			p.failf(off, "#macro %s has no matching #end", name)
		}
		p.failf(t.off, "#%s inside #macro %s has no #if", t.word, name)
	}
	def.body = body
}

func (p *parser) parseCall(off int, name string) node {
	p.openParen("#" + name)
	var args []expr
	for {
		p.skipSpace()
		if p.pos < p.end && p.src[p.pos] == ',' {
			p.pos++
			continue
		}
		if p.pos < p.end && p.src[p.pos] == ')' {
			break
		}
		args = append(args, p.primary())
	}
	p.pos++
	call := &macroCall{off: off, name: name, args: args, literal: p.src[off:p.pos]}
	p.gobbleNewline()
	return call
}

// reference parses $name, $!name, ${name}, $!{name} and their modifiers. In
// text a $ that starts no reference returns nil and stays text; in an
// expression it is an error.
func (p *parser) reference(text bool) *reference {
	off := p.pos
	i := off + 1
	quiet := i < p.end && p.src[i] == '!'
	if quiet {
		i++
	}
	braced := i < p.end && p.src[i] == '{'
	if braced {
		i++
	}
	if i >= p.end || !identStart(p.src[i]) {
		if text {
			return nil
		}
		p.failf(off, "expected a name after $")
	}
	j := i
	for j < p.end && identPart(p.src[j]) {
		j++
	}
	ref := &reference{off: off, quiet: quiet, name: p.src[i:j]}
	p.pos = j
	p.modifiers(ref, text)
	if braced {
		if p.pos >= p.end || p.src[p.pos] != '}' {
			if text {
				p.pos = off
				return nil
			}
			p.failf(p.pos, "expected } to close ${")
		}
		p.pos++
	}
	ref.literal = p.src[off:p.pos]
	return ref
}

func (p *parser) modifiers(ref *reference, text bool) {
	for p.pos < p.end {
		off := p.pos
		switch c := p.src[p.pos]; {
		case c == '.' && p.pos+1 < p.end && identStart(p.src[p.pos+1]):
			j := p.pos + 1
			for j < p.end && identPart(p.src[j]) {
				j++
			}
			name := p.src[p.pos+1 : j]
			p.pos = j
			if p.pos < p.end && p.src[p.pos] == '(' {
				p.pos++
				ref.mods = append(ref.mods, modifier{kind: modMethod, off: off, name: name, args: p.arguments(off)})
			} else {
				ref.mods = append(ref.mods, modifier{kind: modProperty, off: off, name: name})
			}
		case c == '[':
			var idx expr
			parse := func() {
				p.pos++
				p.enter(off)
				idx = p.expr()
				p.skipSpace()
				p.expect(']', "an index")
				p.leave()
			}
			if text {
				if !p.try(parse) {
					return
				}
			} else {
				parse()
			}
			ref.mods = append(ref.mods, modifier{kind: modIndex, off: off, args: []expr{idx}})
		default:
			return
		}
	}
}

func (p *parser) arguments(off int) []expr {
	p.enter(off)
	defer p.leave()
	p.skipSpace()
	if p.pos < p.end && p.src[p.pos] == ')' {
		p.pos++
		return nil
	}
	var args []expr
	for {
		args = append(args, p.expr())
		p.skipSpace()
		if p.pos < p.end && p.src[p.pos] == ')' {
			p.pos++
			return args
		}
		p.expect(',', "a method call's arguments")
	}
}

func (p *parser) skipSpace() {
	for p.pos < p.end {
		switch p.src[p.pos] {
		case ' ', '\t', '\n', '\r':
			p.pos++
		default:
			return
		}
	}
}

func (p *parser) word() string {
	j := p.pos
	if j < p.end && identStart(p.src[j]) {
		for j < p.end && identPart(p.src[j]) {
			j++
		}
	}
	w := p.src[p.pos:j]
	p.pos = j
	return w
}

// keyword consumes w when it stands as a whole word at the cursor.
func (p *parser) keyword(w string) bool {
	if !strings.HasPrefix(p.src[p.pos:p.end], w) {
		return false
	}
	if n := p.pos + len(w); n < p.end && identPart(p.src[n]) {
		return false
	}
	p.pos += len(w)
	return true
}

func (p *parser) expr() expr {
	p.skipSpace()
	return p.binary(0)
}

type opSpec struct {
	sym, word string
	op        opKind
}

// precedence lists operator levels from loosest to tightest binding, as
// Velocity 1.7's grammar nests them.
var precedence = [][]opSpec{
	{{"||", "or", opOr}},
	{{"&&", "and", opAnd}},
	{{"==", "eq", opEq}, {"!=", "ne", opNe}},
	{{"<=", "le", opLe}, {">=", "ge", opGe}, {"<", "lt", opLt}, {">", "gt", opGt}},
	{{"+", "", opAdd}, {"-", "", opSub}},
	{{"*", "", opMul}, {"/", "", opDiv}, {"%", "", opMod}},
}

func (p *parser) binary(level int) expr {
	if level == len(precedence) {
		return p.unary()
	}
	l := p.binary(level + 1)
	for {
		p.skipSpace()
		op, ok := p.operator(precedence[level])
		if !ok {
			return l
		}
		p.enter(l.source().off)
		r := p.binary(level + 1)
		p.leave()
		l = &binaryExpr{span: span{l.source().off, r.source().end}, op: op, l: l, r: r}
	}
}

func (p *parser) operator(ops []opSpec) (opKind, bool) {
	rest := p.src[p.pos:p.end]
	for _, o := range ops {
		if strings.HasPrefix(rest, o.sym) {
			p.pos += len(o.sym)
			return o.op, true
		}
		if o.word != "" && p.keyword(o.word) {
			return o.op, true
		}
	}
	return 0, false
}

func (p *parser) unary() expr {
	p.skipSpace()
	off := p.pos
	isNot := p.pos < p.end && p.src[p.pos] == '!' && (p.pos+1 >= p.end || p.src[p.pos+1] != '=')
	if isNot {
		p.pos++
	}
	if isNot || p.keyword("not") {
		p.enter(off)
		x := p.unary()
		p.leave()
		return &notExpr{span: span{off, p.pos}, x: x}
	}
	return p.primary()
}

func (p *parser) primary() expr {
	p.skipSpace()
	if p.pos >= p.end {
		p.failf(p.pos, "expression ends early")
	}
	off := p.pos
	switch c := p.src[p.pos]; {
	case c == '$':
		ref := p.reference(false)
		return &refExpr{span: span{off, p.pos}, ref: ref}
	case c == '"':
		return p.doubleQuoted()
	case c == '\'':
		return p.singleQuoted()
	case c == '[':
		return p.listOrRange()
	case c == '{':
		return p.mapLiteral()
	case c == '(':
		p.pos++
		p.enter(off)
		e := p.expr()
		p.skipSpace()
		p.expect(')', "a parenthesized expression")
		p.leave()
		return e
	case c == '-' || isDigit(c):
		return p.number()
	case identStart(c):
		switch w := p.word(); w {
		case "true":
			return &constExpr{span: span{off, p.pos}, v: true}
		case "false":
			return &constExpr{span: span{off, p.pos}, v: false}
		default:
			p.failf(off, "unexpected %q in an expression", w)
		}
	}
	p.failf(off, "unexpected %q in an expression", p.src[off])
	return nil
}

func (p *parser) number() expr {
	off := p.pos
	i := off
	if p.src[i] == '-' {
		i++
	}
	if i >= p.end || !isDigit(p.src[i]) {
		p.failf(off, "expected a number")
	}
	for i < p.end && isDigit(p.src[i]) {
		i++
	}
	float := false
	if i+1 < p.end && p.src[i] == '.' && isDigit(p.src[i+1]) {
		float = true
		i++
		for i < p.end && isDigit(p.src[i]) {
			i++
		}
	}
	if i < p.end && (p.src[i] == 'e' || p.src[i] == 'E') {
		j := i + 1
		if j < p.end && (p.src[j] == '+' || p.src[j] == '-') {
			j++
		}
		if j < p.end && isDigit(p.src[j]) {
			float = true
			for i = j; i < p.end && isDigit(p.src[i]); i++ {
			}
		}
	}
	text := p.src[off:i]
	p.pos = i
	sp := span{off, i}
	if float {
		f, err := strconv.ParseFloat(text, 64)
		if err != nil && !errors.Is(err, strconv.ErrRange) {
			p.failf(off, "invalid number %s", text)
		}
		return &constExpr{span: sp, v: f}
	}
	if n, err := strconv.ParseInt(text, 10, 64); err == nil {
		return &constExpr{span: sp, v: n}
	}
	n, ok := new(big.Int).SetString(text, 10)
	if !ok {
		p.failf(off, "invalid number %s", text)
	}
	return &constExpr{span: sp, v: n}
}

// quoted scans a literal opened by q at the cursor. A backslash keeps the
// next character inside the literal, and a doubled quote stands for one.
func (p *parser) quoted(q byte) (content string, off, end int) {
	off = p.pos
	i := off + 1
	for {
		if i >= p.end {
			p.failf(off, "string literal has no closing %c", q)
		}
		c := p.src[i]
		if c == '\\' {
			i += 2
			continue
		}
		if c == q {
			if i+1 < p.end && p.src[i+1] == q {
				i += 2
				continue
			}
			break
		}
		i++
	}
	p.pos = i + 1
	return p.src[off+1 : i], off, p.pos
}

func (p *parser) doubleQuoted() expr {
	content, off, end := p.quoted('"')
	if !strings.ContainsAny(content, "$#") {
		return &constExpr{span: span{off, end}, v: strings.ReplaceAll(content, `""`, `"`)}
	}
	sub := &parser{
		name: p.name, src: p.src, pos: off + 1, start: off + 1, end: end - 1,
		inStr: true, depth: p.depth, macros: p.macros, known: p.known,
	}
	sub.enter(off)
	nodes, t := sub.parseNodes()
	if t.word != "" {
		sub.failf(t.off, "#%s has no open #if, #foreach or #macro", t.word)
	}
	return &interpExpr{span: span{off, end}, nodes: nodes}
}

func (p *parser) singleQuoted() expr {
	content, off, end := p.quoted('\'')
	return &constExpr{span: span{off, end}, v: strings.ReplaceAll(content, "''", "'")}
}

func (p *parser) listOrRange() expr {
	off := p.pos
	p.pos++
	p.enter(off)
	defer p.leave()
	p.skipSpace()
	if p.pos < p.end && p.src[p.pos] == ']' {
		p.pos++
		return &listExpr{span: span{off, p.pos}}
	}
	first := p.expr()
	p.skipSpace()
	if strings.HasPrefix(p.src[p.pos:p.end], "..") {
		p.pos += 2
		hi := p.expr()
		p.skipSpace()
		p.expect(']', "a range")
		return &rangeExpr{span: span{off, p.pos}, lo: first, hi: hi}
	}
	elems := []expr{first}
	for {
		p.skipSpace()
		if p.pos < p.end && p.src[p.pos] == ']' {
			p.pos++
			return &listExpr{span: span{off, p.pos}, elems: elems}
		}
		p.expect(',', "a list")
		elems = append(elems, p.expr())
	}
}

func (p *parser) mapLiteral() expr {
	off := p.pos
	p.pos++
	p.enter(off)
	defer p.leave()
	m := &mapExpr{}
	p.skipSpace()
	if p.pos < p.end && p.src[p.pos] == '}' {
		p.pos++
		m.span = span{off, p.pos}
		return m
	}
	for {
		m.keys = append(m.keys, p.expr())
		p.skipSpace()
		p.expect(':', "a map")
		m.vals = append(m.vals, p.expr())
		p.skipSpace()
		if p.pos < p.end && p.src[p.pos] == '}' {
			p.pos++
			m.span = span{off, p.pos}
			return m
		}
		p.expect(',', "a map")
	}
}

func isLetter(c byte) bool { return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' }
func isDigit(c byte) bool  { return '0' <= c && c <= '9' }
func identStart(c byte) bool {
	return isLetter(c) || c == '_'
}

// identPart admits the hyphen, as Velocity 1.7 identifiers do: $a-b is one
// reference.
func identPart(c byte) bool {
	return isLetter(c) || isDigit(c) || c == '_' || c == '-'
}
