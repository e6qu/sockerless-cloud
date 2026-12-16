package velocity

type node interface{ offset() int }

type textNode struct {
	off  int
	text string
}

// refNode renders a reference; escapes counts the backslashes written
// directly before its $.
type refNode struct {
	ref     *reference
	escapes int
}

type reference struct {
	off     int
	quiet   bool
	name    string
	mods    []modifier
	literal string
}

type modKind uint8

const (
	modProperty modKind = iota
	modMethod
	modIndex
)

// modifier is one .name, .name(args) or [index] step of a reference; an
// index keeps its expression in args[0].
type modifier struct {
	kind modKind
	off  int
	name string
	args []expr
}

type setNode struct {
	off int
	lhs *reference
	rhs expr
}

// ifNode holds #if and each #elseif as parallel conds and bodies.
type ifNode struct {
	off    int
	conds  []expr
	bodies [][]node
	els    []node
}

type foreachNode struct {
	off  int
	item string
	iter expr
	body []node
}

type macroDef struct {
	params []string
	body   []node
}

type macroCall struct {
	off     int
	name    string
	args    []expr
	literal string
}

type breakNode struct {
	off   int
	scope expr
}

type stopNode struct{ off int }

func (n *textNode) offset() int    { return n.off }
func (n *refNode) offset() int     { return n.ref.off }
func (n *setNode) offset() int     { return n.off }
func (n *ifNode) offset() int      { return n.off }
func (n *foreachNode) offset() int { return n.off }
func (n *macroCall) offset() int   { return n.off }
func (n *breakNode) offset() int   { return n.off }
func (n *stopNode) offset() int    { return n.off }

type expr interface{ source() span }

// span is an expression's source range; Velocity renders a null operand
// of string concatenation as this source text.
type span struct{ off, end int }

func (s span) source() span { return s }

type constExpr struct {
	span
	v any
}

// interpExpr is a double-quoted string literal holding references or
// directives, rendered afresh at each evaluation.
type interpExpr struct {
	span
	nodes []node
}

type refExpr struct {
	span
	ref *reference
}

type listExpr struct {
	span
	elems []expr
}

type mapExpr struct {
	span
	keys, vals []expr
}

type rangeExpr struct {
	span
	lo, hi expr
}

type notExpr struct {
	span
	x expr
}

type opKind uint8

const (
	opOr opKind = iota
	opAnd
	opEq
	opNe
	opLt
	opLe
	opGt
	opGe
	opAdd
	opSub
	opMul
	opDiv
	opMod
)

type binaryExpr struct {
	span
	op   opKind
	l, r expr
}
