package main

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
)

// xray-console-filters defines the filter expression language GetTraceSummaries
// and groups take: keywords compared with values, joined by AND, OR or by
// juxtaposition, negated by "!", grouped by parentheses, and the complex
// keywords service(), edge(), annotation and group that scope a filter to
// segments, connections or another group's expression.

type xrayFilter interface {
	eval(c xrayFilterContext) bool
}

// xrayFilterContext is what a filter reads: a whole trace, or one segment of
// it inside service() or edge().
type xrayFilterContext struct {
	trace   *xrayTraceView
	segment *xraySegmentView
}

type (
	xrayFilterAnd  struct{ left, right xrayFilter }
	xrayFilterOr   struct{ left, right xrayFilter }
	xrayFilterNot  struct{ inner xrayFilter }
	xrayFilterBool struct {
		keyword string
		want    bool
	}
	xrayFilterNumber struct {
		keyword string
		op      string
		value   float64
	}
	xrayFilterString struct {
		keyword string
		op      string
		value   string
	}
	xrayFilterAnnotation struct {
		key   string
		op    string
		value xrayAnnotationValue
		set   bool
	}
	xrayFilterService struct {
		match xrayServiceMatch
		inner xrayFilter
	}
	xrayFilterEdge struct {
		source, destination xrayServiceMatch
		inner               xrayFilter
	}
)

// xrayServiceMatch names a service by name, by id(name, type), or any
// service when both are empty.
type xrayServiceMatch struct{ name, typ string }

func (m xrayServiceMatch) matches(s *xraySegmentView) bool {
	return (m.name == "" || s.name == m.name) && (m.typ == "" || s.origin == m.typ)
}

var (
	xrayBoolKeywords   = map[string]bool{"ok": true, "error": true, "throttle": true, "fault": true, "partial": true, "inferred": true, "root": true}
	xrayNumberKeywords = map[string]bool{"responsetime": true, "duration": true, "http.status": true}
	xrayStringKeywords = map[string]bool{
		"http.url": true, "http.method": true, "http.useragent": true, "http.clientip": true, "user": true,
		"name": true, "type": true, "availabilityzone": true, "instance.id": true, "resource.arn": true,
	}
	// The root cause keywords read X-Ray's root cause analysis, which no
	// vendored page defines.
	xrayRootCauseKeywords = map[string]bool{"first": true, "last": true, "remote": true, "index": true, "coverage": true, "message": true, "json": true}
)

type xrayFilterParser struct {
	tokens []string
	pos    int
	// groups resolves group.name and group.arn to the group's expression.
	groups func(nameOrARN string) (string, bool)
	depth  int
}

func xrayParseFilter(expr string, groups func(string) (string, bool)) (xrayFilter, error) {
	tokens, err := xrayFilterTokens(expr)
	if err != nil {
		return nil, err
	}
	if len(tokens) == 0 {
		return nil, nil
	}
	p := &xrayFilterParser{tokens: tokens, groups: groups}
	f, err := p.or()
	if err != nil {
		return nil, err
	}
	if p.pos != len(p.tokens) {
		return nil, fmt.Errorf("unexpected %q", p.tokens[p.pos])
	}
	return f, nil
}

func xrayFilterTokens(s string) ([]string, error) {
	var tokens []string
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		case c == '"':
			j := i + 1
			var b strings.Builder
			for ; j < len(s) && s[j] != '"'; j++ {
				if s[j] == '\\' && j+1 < len(s) {
					j++
				}
				b.WriteByte(s[j])
			}
			if j >= len(s) {
				return nil, fmt.Errorf("unterminated string")
			}
			tokens = append(tokens, "\""+b.String())
			i = j + 1
		case strings.ContainsRune("(){}[],:", rune(c)):
			tokens = append(tokens, string(c))
			i++
		case c == '!' || c == '<' || c == '>' || c == '=':
			if i+1 < len(s) && s[i+1] == '=' {
				tokens = append(tokens, s[i:i+2])
				i += 2
			} else {
				tokens = append(tokens, string(c))
				i++
			}
		default:
			j := i
			for j < len(s) && !strings.ContainsRune(" \t\r\n\"(){}[],:!<>=", rune(s[j])) {
				j++
			}
			tokens = append(tokens, s[i:j])
			i = j
		}
	}
	return tokens, nil
}

func (p *xrayFilterParser) peek() string {
	if p.pos < len(p.tokens) {
		return p.tokens[p.pos]
	}
	return ""
}

func (p *xrayFilterParser) next() string {
	t := p.peek()
	p.pos++
	return t
}

func (p *xrayFilterParser) expect(t string) error {
	if got := p.next(); got != t {
		return fmt.Errorf("expected %q, found %q", t, got)
	}
	return nil
}

func (p *xrayFilterParser) or() (xrayFilter, error) {
	left, err := p.and()
	if err != nil {
		return nil, err
	}
	for strings.EqualFold(p.peek(), "OR") {
		p.next()
		right, err := p.and()
		if err != nil {
			return nil, err
		}
		left = xrayFilterOr{left, right}
	}
	return left, nil
}

func (p *xrayFilterParser) and() (xrayFilter, error) {
	left, err := p.unary()
	if err != nil {
		return nil, err
	}
	for {
		t := p.peek()
		if t == "" || t == ")" || t == "}" || strings.EqualFold(t, "OR") {
			return left, nil
		}
		if strings.EqualFold(t, "AND") {
			p.next()
		}
		right, err := p.unary()
		if err != nil {
			return nil, err
		}
		left = xrayFilterAnd{left, right}
	}
}

func (p *xrayFilterParser) unary() (xrayFilter, error) {
	switch p.peek() {
	case "!":
		p.next()
		inner, err := p.unary()
		if err != nil {
			return nil, err
		}
		return xrayFilterNot{inner}, nil
	case "(":
		p.next()
		inner, err := p.or()
		if err != nil {
			return nil, err
		}
		return inner, p.expect(")")
	}
	return p.primary()
}

func (p *xrayFilterParser) primary() (xrayFilter, error) {
	raw := p.next()
	keyword := strings.ToLower(raw)
	switch {
	case raw == "":
		return nil, fmt.Errorf("unexpected end of expression")
	case keyword == "service":
		return p.service()
	case keyword == "edge":
		return p.edge()
	case keyword == "annotation" || strings.HasPrefix(keyword, "annotation."):
		return p.annotation(raw)
	case keyword == "group.name" || keyword == "group.arn":
		return p.group()
	case strings.HasPrefix(keyword, "rootcause.") || xrayRootCauseKeywords[keyword]:
		return nil, fmt.Errorf("the keyword %q is not supported", raw)
	case xrayBoolKeywords[keyword]:
		f := xrayFilterBool{keyword: keyword, want: true}
		if op := p.peek(); op == "=" || op == "!=" {
			p.next()
			v, err := strconv.ParseBool(strings.ToLower(p.next()))
			if err != nil {
				return nil, fmt.Errorf("%s compares with true or false", raw)
			}
			f.want = v == (op == "=")
		}
		return f, nil
	case xrayNumberKeywords[keyword]:
		op := p.next()
		switch op {
		case "=", "!=", "<", "<=", ">", ">=":
		default:
			return nil, fmt.Errorf("%s takes a number operator, not %q", raw, op)
		}
		v, err := strconv.ParseFloat(p.next(), 64)
		if err != nil {
			return nil, fmt.Errorf("%s compares with a number", raw)
		}
		return xrayFilterNumber{keyword: keyword, op: op, value: v}, nil
	case xrayStringKeywords[keyword]:
		op, err := p.stringOp(raw)
		if err != nil {
			return nil, err
		}
		v, ok := p.stringValue()
		if !ok {
			return nil, fmt.Errorf("%s compares with a string", raw)
		}
		return xrayFilterString{keyword: keyword, op: op, value: v}, nil
	}
	return nil, fmt.Errorf("unknown keyword %q", raw)
}

func (p *xrayFilterParser) stringOp(keyword string) (string, error) {
	op := p.next()
	switch upper := strings.ToUpper(op); upper {
	case "=", "!=":
		return op, nil
	case "CONTAINS", "BEGINSWITH", "ENDSWITH":
		return upper, nil
	}
	return "", fmt.Errorf("%s takes a string operator, not %q", keyword, op)
}

// stringValue reads a quoted string or, as the rootcause examples write a
// service name, a bare word.
func (p *xrayFilterParser) stringValue() (string, bool) {
	t := p.next()
	if s, ok := strings.CutPrefix(t, "\""); ok {
		return s, true
	}
	if t == "" || strings.ContainsAny(t, "(){}[],:!<>=") {
		return "", false
	}
	return t, true
}

func (p *xrayFilterParser) scope() (xrayFilter, error) {
	if p.peek() != "{" {
		return nil, nil
	}
	p.next()
	if p.peek() == "}" {
		p.next()
		return nil, nil
	}
	inner, err := p.or()
	if err != nil {
		return nil, err
	}
	return inner, p.expect("}")
}

// serviceMatch reads a quoted service name or id(name: "...", type: "...").
func (p *xrayFilterParser) serviceMatch() (xrayServiceMatch, error) {
	if strings.EqualFold(p.peek(), "id") {
		p.next()
		if err := p.expect("("); err != nil {
			return xrayServiceMatch{}, err
		}
		var m xrayServiceMatch
		for p.peek() != ")" {
			field := strings.ToLower(p.next())
			if err := p.expect(":"); err != nil {
				return m, err
			}
			v, ok := p.stringValue()
			if !ok {
				return m, fmt.Errorf("id() takes string fields")
			}
			switch field {
			case "name":
				m.name = v
			case "type":
				m.typ = v
			default:
				return m, fmt.Errorf("id() takes name and type, not %q", field)
			}
			if p.peek() == "," {
				p.next()
			}
		}
		p.next()
		return m, nil
	}
	v, ok := p.stringValue()
	if !ok {
		return xrayServiceMatch{}, fmt.Errorf("a service is named by a string or id()")
	}
	return xrayServiceMatch{name: v}, nil
}

func (p *xrayFilterParser) service() (xrayFilter, error) {
	if err := p.expect("("); err != nil {
		return nil, err
	}
	var m xrayServiceMatch
	if p.peek() != ")" {
		var err error
		if m, err = p.serviceMatch(); err != nil {
			return nil, err
		}
	}
	if err := p.expect(")"); err != nil {
		return nil, err
	}
	inner, err := p.scope()
	if err != nil {
		return nil, err
	}
	return xrayFilterService{match: m, inner: inner}, nil
}

func (p *xrayFilterParser) edge() (xrayFilter, error) {
	if err := p.expect("("); err != nil {
		return nil, err
	}
	source, err := p.serviceMatch()
	if err != nil {
		return nil, err
	}
	if err := p.expect(","); err != nil {
		return nil, err
	}
	destination, err := p.serviceMatch()
	if err != nil {
		return nil, err
	}
	if err := p.expect(")"); err != nil {
		return nil, err
	}
	inner, err := p.scope()
	if err != nil {
		return nil, err
	}
	return xrayFilterEdge{source: source, destination: destination, inner: inner}, nil
}

// annotation reads annotation.key or annotation[key], then an optional
// comparison: a bare annotation is true when set, or its value when boolean.
func (p *xrayFilterParser) annotation(raw string) (xrayFilter, error) {
	var key string
	if len(raw) > len("annotation.") && strings.EqualFold(raw[:len("annotation.")], "annotation.") {
		key = raw[len("annotation."):]
	} else {
		if err := p.expect("["); err != nil {
			return nil, err
		}
		var b strings.Builder
		for p.peek() != "]" && p.peek() != "" {
			b.WriteString(strings.TrimPrefix(p.next(), "\""))
		}
		if err := p.expect("]"); err != nil {
			return nil, err
		}
		key = b.String()
	}
	f := xrayFilterAnnotation{key: key}
	op := strings.ToUpper(p.peek())
	switch op {
	case "=", "!=", "<", "<=", ">", ">=", "CONTAINS", "BEGINSWITH", "ENDSWITH":
		p.next()
	default:
		return f, nil
	}
	f.op, f.set = op, true
	t := p.next()
	if s, ok := strings.CutPrefix(t, "\""); ok {
		f.value = xrayAnnotationValue{String: &s}
	} else if n, err := strconv.ParseFloat(t, 64); err == nil {
		f.value = xrayAnnotationValue{Number: &n}
	} else if b, err := strconv.ParseBool(strings.ToLower(t)); err == nil {
		f.value = xrayAnnotationValue{Bool: &b}
	} else {
		return nil, fmt.Errorf("annotation[%s] compares with a string, number or boolean", key)
	}
	return f, nil
}

func (p *xrayFilterParser) group() (xrayFilter, error) {
	if err := p.expect("="); err != nil {
		return nil, err
	}
	ref, ok := p.stringValue()
	if !ok {
		return nil, fmt.Errorf("a group is named by a string")
	}
	if p.groups == nil {
		return nil, fmt.Errorf("group %q does not exist", ref)
	}
	expr, ok := p.groups(ref)
	if !ok {
		return nil, fmt.Errorf("group %q does not exist", ref)
	}
	if p.depth > 8 {
		return nil, fmt.Errorf("group %q refers to itself", ref)
	}
	tokens, err := xrayFilterTokens(expr)
	if err != nil {
		return nil, err
	}
	if len(tokens) == 0 {
		return nil, nil
	}
	sub := &xrayFilterParser{tokens: tokens, groups: p.groups, depth: p.depth + 1}
	f, err := sub.or()
	if err != nil {
		return nil, err
	}
	if sub.pos != len(sub.tokens) {
		return nil, fmt.Errorf("group %q: unexpected %q", ref, sub.tokens[sub.pos])
	}
	return f, nil
}

func (f xrayFilterAnd) eval(c xrayFilterContext) bool {
	return xrayEval(f.left, c) && xrayEval(f.right, c)
}
func (f xrayFilterOr) eval(c xrayFilterContext) bool {
	return xrayEval(f.left, c) || xrayEval(f.right, c)
}
func (f xrayFilterNot) eval(c xrayFilterContext) bool { return !xrayEval(f.inner, c) }

// xrayEval treats an absent filter, as an empty group expression or service
// braces leave, as matching everything.
func xrayEval(f xrayFilter, c xrayFilterContext) bool {
	if f == nil {
		return true
	}
	return f.eval(c)
}

// The segments a trace-level keyword reads: the root segment for its
// request's disposition, every segment for the fields any segment can carry.
func (c xrayFilterContext) subject() *xraySegmentView {
	if c.segment != nil {
		return c.segment
	}
	return c.trace.root
}

func (c xrayFilterContext) every() []*xraySegmentView {
	if c.segment != nil {
		return []*xraySegmentView{c.segment}
	}
	return c.trace.segments
}

func (f xrayFilterBool) eval(c xrayFilterContext) bool {
	var v bool
	s := c.subject()
	switch f.keyword {
	case "ok":
		v = s != nil && s.status >= 200 && s.status < 300 && !s.fault && !s.error
	case "error":
		v = s != nil && s.error
	case "throttle":
		if c.segment != nil {
			v = s.throttle
		} else {
			v = c.trace.hasThrottle
		}
	case "fault":
		v = s != nil && s.fault
	case "partial":
		if c.segment != nil {
			v = s.inProgress
		} else {
			v = c.trace.partial
		}
	case "inferred":
		for _, seg := range c.every() {
			v = v || seg.inferred
		}
	case "root":
		v = s != nil && s == c.trace.root
	}
	return v == f.want
}

func (f xrayFilterNumber) eval(c xrayFilterContext) bool {
	s := c.subject()
	var v float64
	switch f.keyword {
	case "responsetime":
		if s == nil {
			return false
		}
		v = s.end - s.start
	case "duration":
		if c.segment != nil {
			v = s.end - s.start
		} else {
			v = c.trace.duration
		}
	case "http.status":
		if s == nil || s.status == 0 {
			return false
		}
		v = float64(s.status)
	}
	return xrayCompareNumber(v, f.op, f.value)
}

func xrayCompareNumber(v float64, op string, want float64) bool {
	switch op {
	case "=":
		return v == want
	case "!=":
		return v != want
	case "<":
		return v < want
	case "<=":
		return v <= want
	case ">":
		return v > want
	case ">=":
		return v >= want
	}
	return false
}

func xrayCompareString(v, op, want string) bool {
	switch op {
	case "=":
		return v == want
	case "!=":
		return v != want
	case "CONTAINS":
		return strings.Contains(v, want)
	case "BEGINSWITH":
		return strings.HasPrefix(v, want)
	case "ENDSWITH":
		return strings.HasSuffix(v, want)
	}
	return false
}

func (f xrayFilterString) eval(c xrayFilterContext) bool {
	var values []string
	switch f.keyword {
	case "http.url", "http.method", "http.useragent", "http.clientip":
		if s := c.subject(); s != nil {
			values = []string{map[string]string{
				"http.url": s.url, "http.method": s.method, "http.useragent": s.userAgent, "http.clientip": s.clientIP,
			}[f.keyword]}
		}
	default:
		for _, s := range c.every() {
			switch f.keyword {
			case "user":
				values = append(values, s.user)
			case "name":
				values = append(values, s.name)
			case "type":
				values = append(values, s.origin)
			case "availabilityzone":
				values = append(values, s.availabilityZone)
			case "instance.id":
				values = append(values, s.instanceID)
			case "resource.arn":
				values = append(values, s.resourceARN)
			}
		}
	}
	for _, v := range values {
		if v == "" {
			continue
		}
		if xrayCompareString(v, f.op, f.value) {
			return true
		}
	}
	return false
}

func (f xrayFilterAnnotation) eval(c xrayFilterContext) bool {
	for _, s := range c.every() {
		v, ok := s.annotations[f.key]
		if !ok {
			continue
		}
		if !f.set {
			if v.Bool != nil {
				return *v.Bool
			}
			return true
		}
		switch {
		case v.String != nil && f.value.String != nil:
			if xrayCompareString(*v.String, f.op, *f.value.String) {
				return true
			}
		case v.Number != nil && f.value.Number != nil:
			if xrayCompareNumber(*v.Number, f.op, *f.value.Number) {
				return true
			}
		case v.Bool != nil && f.value.Bool != nil:
			if (f.op == "=") == (*v.Bool == *f.value.Bool) && (f.op == "=" || f.op == "!=") {
				return true
			}
		}
	}
	return false
}

func (f xrayFilterService) eval(c xrayFilterContext) bool {
	for _, s := range c.trace.segments {
		if f.match.matches(s) && xrayEval(f.inner, xrayFilterContext{trace: c.trace, segment: s}) {
			return true
		}
	}
	return false
}

// edge(source, destination) holds where a segment of destination answered a
// call a segment of source made, and its filter reads the destination's view.
func (f xrayFilterEdge) eval(c xrayFilterContext) bool {
	for _, s := range c.trace.segments {
		if !f.destination.matches(s) || s.caller == nil || !f.source.matches(s.caller) {
			continue
		}
		if xrayEval(f.inner, xrayFilterContext{trace: c.trace, segment: s}) {
			return true
		}
	}
	return false
}

// xrayValidFilterExpression reports why an expression does not parse.
func xrayValidFilterExpression(expr string) error {
	if strings.TrimFunc(expr, unicode.IsSpace) == "" {
		return nil
	}
	_, err := xrayParseFilter(expr, xrayGroupExpression)
	return err
}
