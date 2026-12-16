// Package velocity runs Apache Velocity Template Language (VTL) templates
// with the semantics of Velocity 1.7, the engine Amazon API Gateway runs
// mapping templates on. The package knows no cloud: a caller supplies
// variables such as $input, $util and $context as host values that
// implement Object.
//
// A template sees these values: nil (Java null), bool, int64 (Integer and
// Long), float64 (Double), *big.Int (an integer result past Long's range),
// string, *List (ArrayList), *Map (LinkedHashMap with string keys) and
// Object. Execute accepts other Go numbers, slices and maps with string keys
// in its variables and in what host objects return, and converts them: a
// slice becomes a *List and a Go map a *Map whose keys run in lexical order.
// The template mutates the converted copy, never the caller's Go value.
//
// Whitespace follows Velocity 1.7's lexer. The closing parenthesis of #if,
// #elseif, #foreach, #set, #macro, #break and a macro call, and an unbraced
// #else or #end, consume the spaces, tabs and one line break that directly
// follow them. A #set also consumes the spaces and tabs before it when
// they start a line or follow a directive, reference or comment. A ##
// comment consumes its line break. Indentation before any other directive
// renders.
package velocity

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"strings"
)

// Object is a host value with Java-style members, as Velocity's
// introspection sees them.
type Object interface {
	// Method calls name(args...). ok=false means the object has no such
	// method, and Velocity renders the reference as written. A method that
	// Java declares void returns "" with ok=true, as Velocity renders a void
	// call as nothing.
	Method(name string, args []any) (result any, ok bool, err error)
}

// Getter resolves $obj.name before Velocity's getName(), get("name") and
// isName() lookups do. ok=false hands the lookup on to them.
type Getter interface {
	Get(name string) (value any, ok bool)
}

// Error reports a template's parse or runtime failure at a position in its
// source.
type Error struct {
	Template string
	Line     int
	Column   int
	Err      error
}

func (e *Error) Error() string {
	return fmt.Sprintf("%s:%d:%d: %v", e.Template, e.Line, e.Column, e.Err)
}

func (e *Error) Unwrap() error { return e.Err }

// Template is a parsed template, safe for concurrent Execute calls.
type Template struct {
	name   string
	src    string
	nodes  []node
	macros map[string]*macroDef
}

// Parse compiles a template. A parse error is an *Error carrying the line
// and column of the offending construct.
func Parse(name, src string) (*Template, error) {
	known := map[string]bool{}
	for {
		p := &parser{name: name, src: src, end: len(src), macros: map[string]*macroDef{}, known: maps.Clone(known)}
		nodes, err := p.parseTemplate()
		grew := false
		for n := range p.macros {
			if !known[n] {
				known[n] = true
				grew = true
			}
		}
		// A macro may be called above its #macro line; a parse that met new
		// definitions runs again so those earlier calls parse as calls.
		if grew {
			continue
		}
		if err != nil {
			return nil, err
		}
		return &Template{name: name, src: src, nodes: nodes, macros: p.macros}, nil
	}
}

// Execute renders the template with vars as its top-level variables
// ($name -> value) and writes the output to w. On an error Execute writes
// nothing; the error is an *Error naming the template and position, and it
// wraps any error a host Object returned. #stop ends rendering without an
// error.
func (t *Template) Execute(w io.Writer, vars map[string]any) error {
	s := &state{t: t, globals: make(map[string]any, len(vars))}
	for k, v := range vars {
		if v = normalize(v); v != nil {
			s.globals[k] = v
		}
	}
	var out strings.Builder
	if err := s.render(t.nodes, nil, &out); err != nil && !isControl(err) {
		return err
	}
	_, err := io.WriteString(w, out.String())
	return err
}

func position(src string, off int) (line, col int) {
	off = min(off, len(src))
	before := src[:off]
	line = strings.Count(before, "\n") + 1
	start := strings.LastIndexByte(before, '\n') + 1
	return line, len([]rune(before[start:])) + 1
}

var (
	errStop                   = errors.New("#stop")
	errNullPointer            = errors.New("java.lang.NullPointerException")
	errConcurrentModification = errors.New("java.util.ConcurrentModificationException")
)
