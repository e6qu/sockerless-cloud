// Package jsonpath evaluates Stefan Goessner's JSONPath over decoded JSON, as
// Amazon API Gateway's mapping templates and parameter mappings do: the
// root `$`, children by `.name` or `['name']`, array indexes (negative ones
// count from the end), slices `[start:end:step]`, unions `[a,b]`,
// wildcards `*`, recursive descent `..` and filters `[?(@.a == 1)]`.
//
// A tree's arrays are []any and its objects either map[string]any or an
// Object, which keeps the order a document gave its members.
package jsonpath

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

// Object is a JSON object that keeps its members' order.
type Object interface {
	Keys() []string
	Get(key string) (any, bool)
}

// Path is a compiled JSONPath expression.
type Path struct {
	source string
	steps  []step
}

type stepKind int

const (
	childStep stepKind = iota
	wildcardStep
	indexStep
	sliceStep
	unionStep
	filterStep
)

type step struct {
	kind      stepKind
	recursive bool
	names     []string // child or union members by name
	indexes   []int    // union members by index
	start     *int
	end       *int
	stride    int
	filter    *filterExpr
}

type filterExpr struct {
	path  []step // relative to @
	op    string // "" tests existence
	value any
}

// Compile parses expr, which starts with `$`.
func Compile(expr string) (*Path, error) {
	expr = strings.TrimSpace(expr)
	if !strings.HasPrefix(expr, "$") {
		return nil, fmt.Errorf("JSONPath %q does not start with $", expr)
	}
	steps, rest, err := parseSteps(expr[1:], false)
	if err != nil {
		return nil, fmt.Errorf("JSONPath %q: %w", expr, err)
	}
	if rest != "" {
		return nil, fmt.Errorf("JSONPath %q: unexpected %q", expr, rest)
	}
	return &Path{source: expr, steps: steps}, nil
}

func (p *Path) String() string { return p.source }

// Definite reports whether the path names at most one value: it has no
// wildcard, slice, union, filter or recursive descent.
func (p *Path) Definite() bool {
	for _, s := range p.steps {
		if s.recursive || (s.kind != childStep && s.kind != indexStep) {
			return false
		}
	}
	return true
}

// Find returns every value the path selects in document order.
func (p *Path) Find(root any) []any {
	return apply(p.steps, []any{root})
}

func parseSteps(s string, inFilter bool) ([]step, string, error) {
	var steps []step
	for s != "" {
		recursive := false
		switch {
		case strings.HasPrefix(s, ".."):
			recursive = true
			s = s[2:]
			if strings.HasPrefix(s, "[") {
				break
			}
			name, rest := readName(s)
			if name == "" {
				return nil, s, fmt.Errorf("recursive descent names nothing")
			}
			s = rest
			if name == "*" {
				steps = append(steps, step{kind: wildcardStep, recursive: true})
			} else {
				steps = append(steps, step{kind: childStep, recursive: true, names: []string{name}})
			}
			continue
		case strings.HasPrefix(s, "."):
			s = s[1:]
			name, rest := readName(s)
			if name == "" {
				return nil, s, fmt.Errorf("a dot names nothing")
			}
			s = rest
			if name == "*" {
				steps = append(steps, step{kind: wildcardStep})
			} else {
				steps = append(steps, step{kind: childStep, names: []string{name}})
			}
			continue
		}
		if !strings.HasPrefix(s, "[") {
			if inFilter {
				return steps, s, nil
			}
			return nil, s, fmt.Errorf("unexpected %q", s)
		}
		st, rest, err := parseBracket(s)
		if err != nil {
			return nil, s, err
		}
		st.recursive = recursive
		steps = append(steps, st)
		s = rest
	}
	return steps, "", nil
}

func readName(s string) (string, string) {
	if strings.HasPrefix(s, "*") {
		return "*", s[1:]
	}
	end := strings.IndexAny(s, ".[ )=!<>&|")
	if end < 0 {
		return s, ""
	}
	return s[:end], s[end:]
}

func parseBracket(s string) (step, string, error) {
	body, rest, err := bracketBody(s)
	if err != nil {
		return step{}, s, err
	}
	body = strings.TrimSpace(body)
	switch {
	case body == "*":
		return step{kind: wildcardStep}, rest, nil
	case strings.HasPrefix(body, "?(") && strings.HasSuffix(body, ")"):
		f, err := parseFilter(strings.TrimSpace(body[2 : len(body)-1]))
		if err != nil {
			return step{}, s, err
		}
		return step{kind: filterStep, filter: f}, rest, nil
	case strings.Contains(body, ":") && !strings.HasPrefix(body, "'") && !strings.HasPrefix(body, `"`):
		st, err := parseSlice(body)
		return st, rest, err
	}
	var names []string
	var indexes []int
	for _, part := range splitUnion(body) {
		part = strings.TrimSpace(part)
		if q, ok := unquote(part); ok {
			names = append(names, q)
			continue
		}
		n, err := strconv.Atoi(part)
		if err != nil {
			return step{}, s, fmt.Errorf("bracket member %q is neither a quoted name nor an index", part)
		}
		indexes = append(indexes, n)
	}
	switch {
	case len(names) == 1 && len(indexes) == 0:
		return step{kind: childStep, names: names}, rest, nil
	case len(indexes) == 1 && len(names) == 0:
		return step{kind: indexStep, indexes: indexes}, rest, nil
	}
	return step{kind: unionStep, names: names, indexes: indexes}, rest, nil
}

// bracketBody returns what lies between s's opening bracket and its match,
// skipping brackets inside quotes.
func bracketBody(s string) (string, string, error) {
	depth := 0
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case quote != 0:
			if c == '\\' {
				i++
			} else if c == quote {
				quote = 0
			}
		case c == '\'' || c == '"':
			quote = c
		case c == '[':
			depth++
		case c == ']':
			depth--
			if depth == 0 {
				return s[1:i], s[i+1:], nil
			}
		}
	}
	return "", s, fmt.Errorf("unclosed bracket in %q", s)
}

func splitUnion(body string) []string {
	var parts []string
	var quote byte
	start := 0
	for i := 0; i < len(body); i++ {
		c := body[i]
		switch {
		case quote != 0:
			if c == '\\' {
				i++
			} else if c == quote {
				quote = 0
			}
		case c == '\'' || c == '"':
			quote = c
		case c == ',':
			parts = append(parts, body[start:i])
			start = i + 1
		}
	}
	return append(parts, body[start:])
}

func unquote(s string) (string, bool) {
	if len(s) < 2 || (s[0] != '\'' && s[0] != '"') || s[len(s)-1] != s[0] {
		return "", false
	}
	var b strings.Builder
	for i := 1; i < len(s)-1; i++ {
		if s[i] == '\\' && i+1 < len(s)-1 {
			i++
		}
		b.WriteByte(s[i])
	}
	return b.String(), true
}

func parseSlice(body string) (step, error) {
	parts := strings.Split(body, ":")
	if len(parts) > 3 {
		return step{}, fmt.Errorf("slice %q has too many parts", body)
	}
	st := step{kind: sliceStep, stride: 1}
	bound := func(raw string) (*int, error) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return nil, nil
		}
		n, err := strconv.Atoi(raw)
		if err != nil {
			return nil, fmt.Errorf("slice bound %q is not an integer", raw)
		}
		return &n, nil
	}
	var err error
	if st.start, err = bound(parts[0]); err != nil {
		return st, err
	}
	if st.end, err = bound(parts[1]); err != nil {
		return st, err
	}
	if len(parts) == 3 {
		stride, err := bound(parts[2])
		if err != nil {
			return st, err
		}
		if stride != nil {
			if *stride == 0 {
				return st, fmt.Errorf("slice %q has a zero step", body)
			}
			st.stride = *stride
		}
	}
	return st, nil
}

func parseFilter(expr string) (*filterExpr, error) {
	if !strings.HasPrefix(expr, "@") {
		return nil, fmt.Errorf("filter %q does not start with @", expr)
	}
	steps, rest, err := parseSteps(expr[1:], true)
	if err != nil {
		return nil, err
	}
	rest = strings.TrimSpace(rest)
	if rest == "" {
		return &filterExpr{path: steps}, nil
	}
	for _, op := range []string{"==", "!=", "<=", ">=", "<", ">"} {
		if strings.HasPrefix(rest, op) {
			value, err := parseLiteral(strings.TrimSpace(rest[len(op):]))
			if err != nil {
				return nil, err
			}
			return &filterExpr{path: steps, op: op, value: value}, nil
		}
	}
	return nil, fmt.Errorf("filter %q has an operator this evaluator does not support", expr)
}

func parseLiteral(s string) (any, error) {
	if q, ok := unquote(s); ok {
		return q, nil
	}
	switch s {
	case "true":
		return true, nil
	case "false":
		return false, nil
	case "null":
		return nil, nil
	}
	n, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return nil, fmt.Errorf("filter literal %q is not a string, number, boolean or null", s)
	}
	return n, nil
}

func apply(steps []step, nodes []any) []any {
	for _, st := range steps {
		var next []any
		for _, node := range nodes {
			if st.recursive {
				for _, n := range descendants(node) {
					next = append(next, selectStep(st, n)...)
				}
				continue
			}
			next = append(next, selectStep(st, node)...)
		}
		nodes = next
	}
	return nodes
}

// descendants returns node and everything below it, in document order.
func descendants(node any) []any {
	out := []any{node}
	for _, child := range children(node) {
		out = append(out, descendants(child)...)
	}
	return out
}

func children(node any) []any {
	switch v := node.(type) {
	case []any:
		return v
	case Object:
		var out []any
		for _, k := range v.Keys() {
			value, _ := v.Get(k)
			out = append(out, value)
		}
		return out
	case map[string]any:
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		out := make([]any, 0, len(keys))
		for _, k := range keys {
			out = append(out, v[k])
		}
		return out
	}
	return nil
}

func member(node any, name string) (any, bool) {
	switch v := node.(type) {
	case Object:
		return v.Get(name)
	case map[string]any:
		value, ok := v[name]
		return value, ok
	}
	return nil, false
}

func element(node any, i int) (any, bool) {
	list, ok := node.([]any)
	if !ok {
		return nil, false
	}
	if i < 0 {
		i += len(list)
	}
	if i < 0 || i >= len(list) {
		return nil, false
	}
	return list[i], true
}

func selectStep(st step, node any) []any {
	switch st.kind {
	case childStep:
		if v, ok := member(node, st.names[0]); ok {
			return []any{v}
		}
	case wildcardStep:
		return children(node)
	case indexStep:
		if v, ok := element(node, st.indexes[0]); ok {
			return []any{v}
		}
	case unionStep:
		var out []any
		for _, name := range st.names {
			if v, ok := member(node, name); ok {
				out = append(out, v)
			}
		}
		for _, i := range st.indexes {
			if v, ok := element(node, i); ok {
				out = append(out, v)
			}
		}
		return out
	case sliceStep:
		list, ok := node.([]any)
		if !ok {
			return nil
		}
		return slice(list, st)
	case filterStep:
		var out []any
		for _, child := range children(node) {
			if st.filter.holds(child) {
				out = append(out, child)
			}
		}
		return out
	}
	return nil
}

func slice(list []any, st step) []any {
	n := len(list)
	norm := func(p *int, def int) int {
		if p == nil {
			return def
		}
		i := *p
		if i < 0 {
			i += n
		}
		return max(min(i, n), -1)
	}
	var out []any
	if st.stride > 0 {
		for i := max(norm(st.start, 0), 0); i < norm(st.end, n); i += st.stride {
			out = append(out, list[i])
		}
		return out
	}
	for i := min(norm(st.start, n-1), n-1); i > norm(st.end, -1); i += st.stride {
		out = append(out, list[i])
	}
	return out
}

func (f *filterExpr) holds(node any) bool {
	found := apply(f.path, []any{node})
	if f.op == "" {
		return len(found) > 0
	}
	for _, v := range found {
		if compare(v, f.op, f.value) {
			return true
		}
	}
	return false
}

func compare(a any, op string, b any) bool {
	if af, ok := number(a); ok {
		if bf, ok := number(b); ok {
			switch op {
			case "==":
				return af == bf
			case "!=":
				return af != bf
			case "<":
				return af < bf
			case "<=":
				return af <= bf
			case ">":
				return af > bf
			case ">=":
				return af >= bf
			}
		}
	}
	as, aok := a.(string)
	bs, bok := b.(string)
	if aok && bok {
		switch op {
		case "==":
			return as == bs
		case "!=":
			return as != bs
		case "<":
			return as < bs
		case "<=":
			return as <= bs
		case ">":
			return as > bs
		case ">=":
			return as >= bs
		}
	}
	switch op {
	case "==":
		return a == b
	case "!=":
		return a != b
	}
	return false
}

func number(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, !math.IsNaN(n)
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case interface{ Float64() (float64, error) }:
		f, err := n.Float64()
		return f, err == nil
	}
	return 0, false
}
