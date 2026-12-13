package velocity

import (
	"fmt"
	"math"
	"math/big"
	"reflect"
	"regexp"
	"slices"
	"strings"
)

const (
	// maxRangeIterations caps the #foreach iterations over [a..b] ranges in
	// one Execute, and the size of any one range.
	maxRangeIterations = 100_000
	// maxIterations caps all #foreach iterations in one Execute, so nested
	// loops over a template-built list cannot run without end.
	maxIterations = 10_000_000
	// maxMacroDepth is Velocity 1.7's default velocimacro.max.depth.
	maxMacroDepth = 20
)

type state struct {
	t          *Template
	globals    map[string]any
	rangeIters int
	iters      int
	depth      int
	regexps    map[string]*regexp.Regexp
}

// frame holds a macro call's parameters. Velocity 1.7 passes macro
// arguments by name: each use of a parameter evaluates the argument
// expression again in the caller's frame.
type frame struct {
	params map[string]*binding
}

type binding struct {
	arg    expr
	caller *frame
	value  any
	local  bool
}

// breakSignal unwinds to the #foreach whose scope it names, or with no
// scope to the nearest #foreach, macro call or the template itself.
type breakSignal struct{ scope *foreachScope }

func (*breakSignal) Error() string { return "#break" }

func isControl(err error) bool {
	if err == errStop {
		return true
	}
	_, ok := err.(*breakSignal)
	return ok
}

func (s *state) wrap(off int, err error) error {
	if err == nil || isControl(err) {
		return err
	}
	if _, ok := err.(*Error); ok {
		return err
	}
	line, col := position(s.t.src, off)
	return &Error{Template: s.t.name, Line: line, Column: col, Err: err}
}

func (s *state) errorf(off int, format string, args ...any) error {
	return s.wrap(off, fmt.Errorf(format, args...))
}

func (s *state) render(nodes []node, f *frame, out *strings.Builder) error {
	for _, n := range nodes {
		var err error
		switch n := n.(type) {
		case *textNode:
			out.WriteString(n.text)
		case *refNode:
			err = s.renderRef(n, f, out)
		case *setNode:
			err = s.set(n, f)
		case *ifNode:
			err = s.renderIf(n, f, out)
		case *foreachNode:
			err = s.foreach(n, f, out)
		case *macroCall:
			err = s.callMacro(n, f, out)
		case *breakNode:
			err = s.breakAt(n, f)
		case *stopNode:
			err = errStop
		}
		if err != nil {
			return err
		}
		if out.Len() > maxOutput {
			return s.wrap(n.offset(), errOutputTooLarge)
		}
	}
	return nil
}

// renderRef renders a reference. A null renders as the reference's source
// text, or nothing when quiet. Backslashes before the $ halve when the
// reference has a value, and an odd count renders the source text in place
// of the value.
func (s *state) renderRef(n *refNode, f *frame, out *strings.Builder) error {
	v, err := s.refValue(n.ref, f)
	if err != nil {
		return err
	}
	k := n.escapes
	if v == nil {
		out.WriteString(strings.Repeat(`\`, k))
		if !n.ref.quiet || k%2 == 1 {
			out.WriteString(n.ref.literal)
		}
		return nil
	}
	out.WriteString(strings.Repeat(`\`, k/2))
	if k%2 == 1 {
		out.WriteString(n.ref.literal)
		return nil
	}
	str, err := javaString(v)
	if err != nil {
		return s.wrap(n.ref.off, err)
	}
	out.WriteString(str)
	return nil
}

func (s *state) refValue(r *reference, f *frame) (any, error) {
	v, err := s.lookup(r.name, f)
	if err != nil {
		return nil, err
	}
	return s.applyMods(v, r.mods, f)
}

func (s *state) applyMods(v any, mods []modifier, f *frame) (any, error) {
	for i := range mods {
		if v == nil {
			return nil, nil
		}
		m := &mods[i]
		var err error
		switch m.kind {
		case modProperty:
			v, err = s.property(v, m.name)
		case modMethod:
			var args []any
			if args, err = s.evalAll(m.args, f); err != nil {
				return nil, err
			}
			v, err = s.method(v, m.name, args)
		case modIndex:
			var idx any
			if idx, err = s.eval(m.args[0], f); err != nil {
				return nil, err
			}
			v, err = s.index(v, idx)
		}
		if err != nil {
			return nil, s.wrap(m.off, err)
		}
	}
	return v, nil
}

func (s *state) lookup(name string, f *frame) (any, error) {
	if f != nil {
		if b, ok := f.params[name]; ok {
			if b.local || b.arg == nil {
				return b.value, nil
			}
			return s.eval(b.arg, b.caller)
		}
	}
	return s.globals[name], nil
}

// assign sets a plain variable; nil removes it. A macro parameter bound to
// a reference writes through to that reference, as Velocity 1.7's macro
// context does; any other parameter takes the value locally.
func (s *state) assign(name string, v any, f *frame) error {
	if f != nil {
		if b, ok := f.params[name]; ok {
			if r, isRef := b.arg.(*refExpr); isRef {
				return s.setRef(r.ref, v, b.caller)
			}
			b.value, b.local = v, true
			return nil
		}
	}
	if v == nil {
		delete(s.globals, name)
	} else {
		s.globals[name] = v
	}
	return nil
}

func (s *state) setRef(r *reference, v any, f *frame) error {
	if len(r.mods) == 0 {
		return s.assign(r.name, v, f)
	}
	base, err := s.lookup(r.name, f)
	if err != nil {
		return err
	}
	last := r.mods[len(r.mods)-1]
	if base, err = s.applyMods(base, r.mods[:len(r.mods)-1], f); err != nil || base == nil {
		return err
	}
	switch last.kind {
	case modProperty:
		return s.wrap(last.off, s.setProperty(base, last.name, v))
	case modIndex:
		idx, err := s.eval(last.args[0], f)
		if err != nil {
			return err
		}
		return s.wrap(last.off, s.setIndex(base, idx, v))
	}
	return nil
}

// set leaves its target unchanged when the value is null, as Velocity 1.7
// does with directive.set.null.allowed at its default of false.
func (s *state) set(n *setNode, f *frame) error {
	v, err := s.eval(n.rhs, f)
	if err != nil || v == nil {
		return err
	}
	return s.setRef(n.lhs, v, f)
}

func (s *state) renderIf(n *ifNode, f *frame, out *strings.Builder) error {
	for i, c := range n.conds {
		v, err := s.eval(c, f)
		if err != nil {
			return err
		}
		if truthy(v) {
			return s.render(n.bodies[i], f, out)
		}
	}
	return s.render(n.els, f, out)
}

type iterator interface {
	hasNext() bool
	next() (any, error)
}

// listIter is ArrayList's iterator: hasNext compares the cursor with the
// size, and next fails once the list changed structurally.
type listIter struct {
	l           *List
	cursor, mod int
}

func (it *listIter) hasNext() bool { return it.cursor != len(it.l.items) }

func (it *listIter) next() (any, error) {
	if it.l.mod != it.mod || it.cursor >= len(it.l.items) {
		return nil, errConcurrentModification
	}
	it.cursor++
	return it.l.items[it.cursor-1], nil
}

type mapIter struct {
	m      *Map
	keys   []string
	i, mod int
}

func (it *mapIter) hasNext() bool { return it.i < len(it.keys) }

func (it *mapIter) next() (any, error) {
	if it.m.mod != it.mod {
		return nil, errConcurrentModification
	}
	it.i++
	return it.m.vals[it.keys[it.i-1]], nil
}

var loopNames = [...]string{"velocityCount", "velocityHasNext", "foreach"}

// foreach iterates a List, or a Map's values. Anything else, null included,
// renders nothing. The loop variable, $foreach, $velocityCount and
// $velocityHasNext get their earlier values back when the loop ends.
func (s *state) foreach(n *foreachNode, f *frame, out *strings.Builder) error {
	coll, err := s.eval(n.iter, f)
	if err != nil {
		return err
	}
	var it iterator
	fromRange := false
	switch c := coll.(type) {
	case *List:
		it, fromRange = &listIter{l: c, mod: c.mod}, c.fromRange
	case *Map:
		it = &mapIter{m: c, keys: slices.Clone(c.keys), mod: c.mod}
	default:
		return nil
	}
	names := []string{n.item, loopNames[0], loopNames[1], loopNames[2]}
	saved := make([]any, len(names))
	for i, name := range names {
		if saved[i], err = s.lookup(name, f); err != nil {
			return err
		}
	}
	parent, _ := saved[3].(*foreachScope)
	scope := &foreachScope{parent: parent, index: -1}
	err = s.loop(n, f, out, it, fromRange, scope)
	for i, name := range names {
		if rerr := s.assign(name, saved[i], f); err == nil {
			err = rerr
		}
	}
	return err
}

func (s *state) loop(n *foreachNode, f *frame, out *strings.Builder, it iterator, fromRange bool, scope *foreachScope) error {
	if err := s.assign("foreach", scope, f); err != nil {
		return err
	}
	for count := int64(1); it.hasNext(); count++ {
		if s.iters++; s.iters > maxIterations {
			return s.errorf(n.off, "#foreach ran more than %d iterations", maxIterations)
		}
		if fromRange {
			if s.rangeIters++; s.rangeIters > maxRangeIterations {
				return s.errorf(n.off, "#foreach ran more than %d iterations over ranges", maxRangeIterations)
			}
		}
		if err := s.assign("velocityCount", count, f); err != nil {
			return err
		}
		item, err := it.next()
		if err != nil {
			return s.wrap(n.off, err)
		}
		scope.index++
		scope.hasNext = it.hasNext()
		if err := s.assign("velocityHasNext", scope.hasNext, f); err != nil {
			return err
		}
		if err := s.assign(n.item, item, f); err != nil {
			return err
		}
		err = s.render(n.body, f, out)
		if b, ok := err.(*breakSignal); ok && (b.scope == nil || b.scope == scope) {
			return nil
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// foreachScope is $foreach, Velocity 1.7's ForeachScope.
type foreachScope struct {
	parent  *foreachScope
	index   int
	hasNext bool
}

func (fs *foreachScope) Method(name string, args []any) (any, bool, error) {
	if len(args) != 0 {
		return nil, false, nil
	}
	switch name {
	case "getIndex":
		return int64(fs.index), true, nil
	case "getCount":
		return int64(fs.index + 1), true, nil
	case "hasNext", "getHasNext":
		return fs.hasNext, true, nil
	case "isFirst", "getFirst":
		return fs.index < 1, true, nil
	case "isLast", "getLast":
		return !fs.hasNext, true, nil
	case "getParent":
		if fs.parent == nil {
			return nil, true, nil
		}
		return fs.parent, true, nil
	case "getTopmost":
		top := fs
		for top.parent != nil {
			top = top.parent
		}
		return top, true, nil
	}
	return nil, false, nil
}

func (s *state) callMacro(n *macroCall, f *frame, out *strings.Builder) error {
	def := s.t.macros[n.name]
	if def == nil {
		out.WriteString(n.literal)
		return nil
	}
	if s.depth >= maxMacroDepth {
		return s.errorf(n.off, "#%s exceeds the maximum macro call depth of %d", n.name, maxMacroDepth)
	}
	fr := &frame{params: make(map[string]*binding, len(def.params))}
	for i, name := range def.params {
		b := &binding{caller: f}
		if i < len(n.args) {
			b.arg = n.args[i]
		}
		fr.params[name] = b
	}
	s.depth++
	err := s.render(def.body, fr, out)
	s.depth--
	if b, ok := err.(*breakSignal); ok && b.scope == nil {
		return nil
	}
	return err
}

func (s *state) breakAt(n *breakNode, f *frame) error {
	if n.scope == nil {
		return &breakSignal{}
	}
	v, err := s.eval(n.scope, f)
	if err != nil {
		return err
	}
	fs, ok := v.(*foreachScope)
	if !ok {
		return s.errorf(n.off, "#break takes a $foreach scope")
	}
	return &breakSignal{scope: fs}
}

func (s *state) evalAll(es []expr, f *frame) ([]any, error) {
	vs := make([]any, len(es))
	for i, e := range es {
		v, err := s.eval(e, f)
		if err != nil {
			return nil, err
		}
		vs[i] = v
	}
	return vs, nil
}

func (s *state) eval(e expr, f *frame) (any, error) {
	switch e := e.(type) {
	case *constExpr:
		return e.v, nil
	case *interpExpr:
		var b strings.Builder
		if err := s.render(e.nodes, f, &b); err != nil {
			return nil, err
		}
		return b.String(), nil
	case *refExpr:
		return s.refValue(e.ref, f)
	case *listExpr:
		items, err := s.evalAll(e.elems, f)
		if err != nil {
			return nil, err
		}
		return &List{items: items}, nil
	case *mapExpr:
		m := NewMap()
		for i := range e.keys {
			k, err := s.eval(e.keys[i], f)
			if err != nil {
				return nil, err
			}
			v, err := s.eval(e.vals[i], f)
			if err != nil {
				return nil, err
			}
			ks, err := javaString(k)
			if err != nil {
				return nil, s.wrap(e.off, err)
			}
			m.Put(ks, v)
		}
		return m, nil
	case *rangeExpr:
		return s.rangeList(e, f)
	case *notExpr:
		v, err := s.eval(e.x, f)
		return !truthy(v), err
	case *binaryExpr:
		return s.binary(e, f)
	}
	panic(fmt.Sprintf("velocity: unknown expression %T", e))
}

// rangeList builds [lo..hi] from the operands' int values, counting down
// when hi < lo. A non-numeric operand yields null, as in Velocity 1.7.
func (s *state) rangeList(e *rangeExpr, f *frame) (any, error) {
	lo, err := s.eval(e.lo, f)
	if err != nil {
		return nil, err
	}
	hi, err := s.eval(e.hi, f)
	if err != nil {
		return nil, err
	}
	a, ok1 := javaIntValue(lo)
	b, ok2 := javaIntValue(hi)
	if !ok1 || !ok2 {
		return nil, nil
	}
	step := int64(1)
	if b < a {
		step = -1
	}
	size := (b-a)*step + 1
	if size > maxRangeIterations {
		return nil, s.errorf(e.off, "range [%d..%d] holds %d elements, more than %d", a, b, size, maxRangeIterations)
	}
	l := &List{items: make([]any, 0, size), fromRange: true}
	for v := a; ; v += step {
		l.items = append(l.items, v)
		if v == b {
			break
		}
	}
	return l, nil
}

func (s *state) binary(e *binaryExpr, f *frame) (any, error) {
	l, err := s.eval(e.l, f)
	if err != nil {
		return nil, err
	}
	switch e.op {
	case opOr:
		if truthy(l) {
			return true, nil
		}
		r, err := s.eval(e.r, f)
		return truthy(r), err
	case opAnd:
		if !truthy(l) {
			return false, nil
		}
		r, err := s.eval(e.r, f)
		return truthy(r), err
	}
	r, err := s.eval(e.r, f)
	if err != nil {
		return nil, err
	}
	switch e.op {
	case opEq, opNe:
		eq, err := velocityEquals(l, r)
		if err != nil {
			return nil, s.wrap(e.off, err)
		}
		return eq == (e.op == opEq), nil
	case opLt, opLe, opGt, opGe:
		if !isNumber(l) || !isNumber(r) {
			return false, nil
		}
		c := compareNumbers(l, r)
		switch e.op {
		case opLt:
			return c < 0, nil
		case opLe:
			return c <= 0, nil
		case opGt:
			return c > 0, nil
		}
		return c >= 0, nil
	case opAdd:
		_, ls := l.(string)
		_, rs := r.(string)
		if ls || rs {
			return s.concat(e, l, r)
		}
	}
	return arith(e.op, l, r), nil
}

// concat is Velocity 1.7's + with a String operand; a null operand
// contributes its source text.
func (s *state) concat(e *binaryExpr, l, r any) (any, error) {
	if l == nil {
		l = s.sourceText(e.l)
	}
	if r == nil {
		r = s.sourceText(e.r)
	}
	ls, err := javaString(l)
	if err != nil {
		return nil, s.wrap(e.off, err)
	}
	rs, err := javaString(r)
	if err != nil {
		return nil, s.wrap(e.off, err)
	}
	if len(ls)+len(rs) > maxOutput {
		return nil, s.wrap(e.off, errOutputTooLarge)
	}
	return ls + rs, nil
}

func (s *state) sourceText(e expr) string {
	if r, ok := e.(*refExpr); ok {
		return r.ref.literal
	}
	sp := e.source()
	return s.t.src[sp.off:sp.end]
}

// velocityEquals is Velocity 1.7's ==: numbers compare by value, values of
// one class by equals(), anything else by toString().
func velocityEquals(l, r any) (bool, error) {
	if isNumber(l) && isNumber(r) {
		return compareNumbers(l, r) == 0, nil
	}
	if l == nil || r == nil {
		return l == nil && r == nil, nil
	}
	if sameClass(l, r) {
		return javaEquals(l, r)
	}
	ls, err := javaString(l)
	if err != nil {
		return false, err
	}
	rs, err := javaString(r)
	return ls == rs, err
}

func sameClass(a, b any) bool {
	return reflect.TypeOf(a) == reflect.TypeOf(b)
}

// compareNumbers is Velocity's MathUtils.compare: in double when either
// operand is a Double, where NaN compares equal to everything, else exactly.
func compareNumbers(a, b any) int {
	_, af := a.(float64)
	_, bf := b.(float64)
	if af || bf {
		x, y := toFloat(a), toFloat(b)
		switch {
		case x < y:
			return -1
		case x > y:
			return 1
		}
		return 0
	}
	return toBig(a).Cmp(toBig(b))
}

func toFloat(v any) float64 {
	switch v := v.(type) {
	case int64:
		return float64(v)
	case float64:
		return v
	case *big.Int:
		f, _ := new(big.Float).SetInt(v).Float64()
		return f
	}
	return 0
}

func toBig(v any) *big.Int {
	switch v := v.(type) {
	case int64:
		return big.NewInt(v)
	case *big.Int:
		return v
	}
	return new(big.Int)
}

// arith is Velocity's MathUtils arithmetic: integers stay exact and widen
// past Long's range, a Double operand makes a Double result, a zero divisor
// or a non-numeric operand yields null.
func arith(op opKind, l, r any) any {
	if !isNumber(l) || !isNumber(r) {
		return nil
	}
	_, lf := l.(float64)
	_, rf := r.(float64)
	if lf || rf {
		x, y := toFloat(l), toFloat(r)
		switch op {
		case opAdd:
			return x + y
		case opSub:
			return x - y
		case opMul:
			return x * y
		case opDiv:
			if y == 0 {
				return nil
			}
			return x / y
		case opMod:
			if y == 0 {
				return nil
			}
			return math.Mod(x, y)
		}
		return nil
	}
	x, y := toBig(l), toBig(r)
	z := new(big.Int)
	switch op {
	case opAdd:
		z.Add(x, y)
	case opSub:
		z.Sub(x, y)
	case opMul:
		z.Mul(x, y)
	case opDiv:
		if y.Sign() == 0 {
			return nil
		}
		z.Quo(x, y)
	case opMod:
		if y.Sign() == 0 {
			return nil
		}
		z.Rem(x, y)
	default:
		return nil
	}
	if z.IsInt64() {
		return z.Int64()
	}
	return z
}

// javaIntValue is Number.intValue(): a Long keeps its low 32 bits, a Double
// truncates toward zero and saturates.
func javaIntValue(v any) (int64, bool) {
	switch v := v.(type) {
	case int64:
		return int64(int32(v)), true
	case *big.Int:
		low := new(big.Int).And(v, big.NewInt(math.MaxUint32))
		return int64(int32(uint32(low.Uint64()))), true
	case float64:
		switch {
		case math.IsNaN(v):
			return 0, true
		case v >= math.MaxInt32:
			return math.MaxInt32, true
		case v <= math.MinInt32:
			return math.MinInt32, true
		}
		return int64(v), true
	}
	return 0, false
}
