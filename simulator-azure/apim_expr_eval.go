package main

import (
	"encoding/base64"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
)

type (
	csChar      rune
	csGuid      string
	csNamespace string
	csType      string
	csEncoding  string
	csEnum      struct{ typ, name string }
)

// csObject is a value with properties; csCaller adds methods and csIndexer
// an indexer, as the context's dictionaries have.
type csObject interface {
	csTypeName() string
	csGet(name string) (any, error)
}

type csCaller interface {
	csCall(name string, typeArgs []string, args []csArg) (any, error)
}

type csIndexer interface {
	csIndex(key any) (any, error)
}

type csArg struct {
	name   string
	v      any
	out    bool
	setOut func(any)
}

// csException is a .NET exception an expression raised while it ran.
type csException struct {
	typ string
	msg string
}

func (e *csException) Error() string { return e.msg }

func csThrow(typ, format string, args ...any) error {
	return &csException{typ: typ, msg: fmt.Sprintf(format, args...)}
}

var errNullReference = &csException{"NullReferenceException", "Object reference not set to an instance of an object."}

type exprEnv struct {
	root   any
	scopes []map[string]any
}

func (e *exprEnv) lookup(name string) (any, bool) {
	for i := len(e.scopes) - 1; i >= 0; i-- {
		if v, ok := e.scopes[i][name]; ok {
			return v, true
		}
	}
	return nil, false
}

func (e *exprEnv) assign(name string, v any) {
	for i := len(e.scopes) - 1; i >= 0; i-- {
		if _, ok := e.scopes[i][name]; ok {
			e.scopes[i][name] = v
			return
		}
	}
	e.scopes[len(e.scopes)-1][name] = v
}

// eval runs the expression against the context object root.
func (x *apimExpr) eval(root any) (any, error) {
	env := &exprEnv{root: root, scopes: []map[string]any{{}}}
	if x.single != nil {
		return env.eval(x.single)
	}
	v, returned, err := env.exec(x.block)
	if err != nil {
		return nil, err
	}
	if !returned {
		return nil, csThrow("InvalidOperationException", "The expression did not return a value.")
	}
	return v, nil
}

func (e *exprEnv) exec(stmts []exprStmt) (any, bool, error) {
	e.scopes = append(e.scopes, map[string]any{})
	defer func() { e.scopes = e.scopes[:len(e.scopes)-1] }()
	for _, s := range stmts {
		switch s := s.(type) {
		case declStmt:
			v, err := e.eval(s.x)
			if err != nil {
				return nil, false, err
			}
			e.scopes[len(e.scopes)-1][s.name] = v
		case assignStmt:
			v, err := e.eval(s.x)
			if err != nil {
				return nil, false, err
			}
			if s.op != "=" {
				cur, _ := e.lookup(s.name)
				if s.op == "??=" {
					if cur != nil {
						v = cur
					}
				} else if v, err = csBinary(s.op[:1], cur, v); err != nil {
					return nil, false, err
				}
			}
			e.assign(s.name, v)
		case ifStmt:
			c, err := e.eval(s.c)
			if err != nil {
				return nil, false, err
			}
			b, ok := c.(bool)
			if !ok {
				return nil, false, csThrow("InvalidCastException", "Cannot implicitly convert type '%s' to 'bool'.", csTypeOf(c))
			}
			branch := s.then
			if !b {
				branch = s.els_
			}
			if v, returned, err := e.exec(branch); err != nil || returned {
				return v, returned, err
			}
		case foreachStmt:
			coll, err := e.eval(s.x)
			if err != nil {
				return nil, false, err
			}
			items, err := csEnumerate(coll)
			if err != nil {
				return nil, false, err
			}
			for _, item := range items {
				e.scopes = append(e.scopes, map[string]any{s.name: item})
				v, returned, err := e.exec(s.body)
				e.scopes = e.scopes[:len(e.scopes)-1]
				if err != nil || returned {
					return v, returned, err
				}
			}
		case returnStmt:
			v, err := e.eval(s.x)
			return v, err == nil, err
		case exprStmtX:
			if _, err := e.eval(s.x); err != nil {
				return nil, false, err
			}
		}
	}
	return nil, false, nil
}

func csEnumerate(v any) ([]any, error) {
	switch v := v.(type) {
	case nil:
		return nil, errNullReference
	case []string:
		out := make([]any, len(v))
		for i, s := range v {
			out[i] = s
		}
		return out, nil
	case []byte:
		out := make([]any, len(v))
		for i, b := range v {
			out[i] = int64(b)
		}
		return out, nil
	case string:
		var out []any
		for _, r := range v {
			out = append(out, csChar(r))
		}
		return out, nil
	case csDictionary:
		var out []any
		for _, k := range v.keys() {
			out = append(out, k)
		}
		return out, nil
	}
	return nil, csThrow("InvalidOperationException", "foreach cannot operate on a value of type '%s'.", csTypeOf(v))
}

func (e *exprEnv) eval(n exprNode) (any, error) {
	switch n := n.(type) {
	case litNode:
		return n.v, nil
	case identNode:
		if v, ok := e.lookup(n.name); ok {
			return v, nil
		}
		if n.name == "context" {
			return e.root, nil
		}
		if n.name == "System" || n.name == "Text" || n.name == "Net" {
			return csNamespace(n.name), nil
		}
		return csStaticType(n.name), nil
	case memberNode:
		x, err := e.eval(n.x)
		if err != nil {
			return nil, err
		}
		if x == nil {
			if n.nullCond {
				return nil, nil
			}
			return nil, errNullReference
		}
		return csGetMember(x, n.name)
	case indexNode:
		x, err := e.eval(n.x)
		if err != nil {
			return nil, err
		}
		if x == nil {
			if n.nullCond {
				return nil, nil
			}
			return nil, errNullReference
		}
		key, err := e.eval(n.key)
		if err != nil {
			return nil, err
		}
		return csIndex(x, key)
	case callNode:
		return e.call(n)
	case unaryNode:
		x, err := e.eval(n.x)
		if err != nil {
			return nil, err
		}
		return csUnary(n.op, x)
	case binaryNode:
		l, err := e.eval(n.l)
		if err != nil {
			return nil, err
		}
		switch n.op {
		case "??":
			if l != nil {
				return l, nil
			}
			return e.eval(n.r)
		case "&&", "||":
			lb, ok := l.(bool)
			if !ok {
				return nil, csThrow("InvalidCastException", "Operator '%s' cannot be applied to an operand of type '%s'.", n.op, csTypeOf(l))
			}
			if n.op == "&&" && !lb || n.op == "||" && lb {
				return lb, nil
			}
			r, err := e.eval(n.r)
			if err != nil {
				return nil, err
			}
			rb, ok := r.(bool)
			if !ok {
				return nil, csThrow("InvalidCastException", "Operator '%s' cannot be applied to an operand of type '%s'.", n.op, csTypeOf(r))
			}
			return rb, nil
		}
		r, err := e.eval(n.r)
		if err != nil {
			return nil, err
		}
		return csBinary(n.op, l, r)
	case condNode:
		c, err := e.eval(n.c)
		if err != nil {
			return nil, err
		}
		b, ok := c.(bool)
		if !ok {
			return nil, csThrow("InvalidCastException", "Cannot implicitly convert type '%s' to 'bool'.", csTypeOf(c))
		}
		if b {
			return e.eval(n.a)
		}
		return e.eval(n.b)
	case castNode:
		x, err := e.eval(n.x)
		if err != nil {
			return nil, err
		}
		return csCast(n.typ, x, true)
	case isNode:
		x, err := e.eval(n.x)
		if err != nil {
			return nil, err
		}
		return csIs(n.typ, x), nil
	case interpNode:
		var b strings.Builder
		for _, part := range n.parts {
			if part.x == nil {
				b.WriteString(part.text)
				continue
			}
			v, err := e.eval(part.x)
			if err != nil {
				return nil, err
			}
			b.WriteString(csString(v))
		}
		return b.String(), nil
	}
	return nil, csThrow("InvalidOperationException", "unsupported expression node %T", n)
}

func (e *exprEnv) call(n callNode) (any, error) {
	var recv any
	var name string
	var nullCond bool
	switch target := n.x.(type) {
	case memberNode:
		x, err := e.eval(target.x)
		if err != nil {
			return nil, err
		}
		recv, name, nullCond = x, target.name, target.nullCond
	default:
		return nil, csThrow("InvalidOperationException", "the expression is not a method")
	}
	if recv == nil {
		if nullCond {
			return nil, nil
		}
		return nil, errNullReference
	}
	args := make([]csArg, len(n.args))
	for i, a := range n.args {
		args[i] = csArg{name: a.name, out: a.out}
		if a.out {
			ident, ok := a.x.(identNode)
			if !ok {
				return nil, csThrow("InvalidOperationException", "an out argument must be a variable")
			}
			outName := ident.name
			outDecl := a.outDecl
			args[i].setOut = func(v any) {
				if outDecl {
					e.scopes[len(e.scopes)-1][outName] = v
					return
				}
				e.assign(outName, v)
			}
			continue
		}
		v, err := e.eval(a.x)
		if err != nil {
			return nil, err
		}
		args[i].v = v
	}
	return csCallMethod(recv, name, n.typeArgs, args)
}

func csStaticType(name string) csType {
	switch name {
	case "string", "String":
		return "String"
	case "int", "Int32", "long", "Int64":
		return "Int32"
	case "double", "Double":
		return "Double"
	case "bool", "Boolean":
		return "Boolean"
	case "char", "Char":
		return "Char"
	}
	return csType(name)
}

func csTypeOf(v any) string {
	switch v := v.(type) {
	case nil:
		return "null"
	case string:
		return "System.String"
	case int64:
		return "System.Int32"
	case float64:
		return "System.Double"
	case bool:
		return "System.Boolean"
	case csChar:
		return "System.Char"
	case []string:
		return "System.String[]"
	case []byte:
		return "System.Byte[]"
	case time.Time:
		return "System.DateTime"
	case time.Duration:
		return "System.TimeSpan"
	case csGuid:
		return "System.Guid"
	case csEnum:
		return "System." + v.typ
	case csObject:
		return v.csTypeName()
	}
	return fmt.Sprintf("%T", v)
}

// csString is the value's ToString(), and null's empty string in a
// concatenation.
func csString(v any) string {
	switch v := v.(type) {
	case nil:
		return ""
	case string:
		return v
	case int64:
		return strconv.FormatInt(v, 10)
	case float64:
		if math.IsInf(v, 1) {
			return "∞"
		}
		if math.IsInf(v, -1) {
			return "-∞"
		}
		if math.IsNaN(v) {
			return "NaN"
		}
		return strconv.FormatFloat(v, 'G', -1, 64)
	case bool:
		if v {
			return "True"
		}
		return "False"
	case csChar:
		return string(rune(v))
	case time.Time:
		return v.Format("1/2/2006 3:04:05 PM")
	case time.Duration:
		return csTimeSpanString(v)
	case csGuid:
		return string(v)
	case csEnum:
		return v.name
	case fmt.Stringer:
		return v.String()
	}
	return csTypeOf(v)
}

func csTimeSpanString(d time.Duration) string {
	sign := ""
	if d < 0 {
		sign, d = "-", -d
	}
	days := d / (24 * time.Hour)
	d -= days * 24 * time.Hour
	h, m, s := d/time.Hour, (d%time.Hour)/time.Minute, (d%time.Minute)/time.Second
	ticks := (d % time.Second) / 100
	out := sign
	if days > 0 {
		out += fmt.Sprintf("%d.", days)
	}
	out += fmt.Sprintf("%02d:%02d:%02d", h, m, s)
	if ticks > 0 {
		out += fmt.Sprintf(".%07d", ticks)
	}
	return out
}

func csEquals(a, b any) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	if fa, ok := csNumber(a); ok {
		if fb, ok := csNumber(b); ok {
			return fa == fb
		}
		return false
	}
	switch av := a.(type) {
	case time.Time:
		bv, ok := b.(time.Time)
		return ok && av.Equal(bv)
	case []string, []byte:
		return false
	}
	return a == b
}

// csNumber widens int, double and char operands.
func csNumber(v any) (float64, bool) {
	switch v := v.(type) {
	case int64:
		return float64(v), true
	case float64:
		return v, true
	case csChar:
		return float64(v), true
	}
	return 0, false
}

func csUnary(op string, x any) (any, error) {
	switch op {
	case "!":
		if b, ok := x.(bool); ok {
			return !b, nil
		}
	case "-":
		switch v := x.(type) {
		case int64:
			return -v, nil
		case float64:
			return -v, nil
		}
	case "+":
		switch x.(type) {
		case int64, float64:
			return x, nil
		}
	case "~":
		if v, ok := x.(int64); ok {
			return ^v, nil
		}
	}
	return nil, csThrow("InvalidOperationException", "Operator '%s' cannot be applied to operand of type '%s'.", op, csTypeOf(x))
}

func csBinary(op string, l, r any) (any, error) {
	switch op {
	case "==":
		return csEquals(l, r), nil
	case "!=":
		return !csEquals(l, r), nil
	case "+":
		_, ls := l.(string)
		_, rs := r.(string)
		if ls || rs {
			return csString(l) + csString(r), nil
		}
	}
	if lt, ok := l.(time.Time); ok {
		switch rv := r.(type) {
		case time.Duration:
			switch op {
			case "+":
				return lt.Add(rv), nil
			case "-":
				return lt.Add(-rv), nil
			}
		case time.Time:
			switch op {
			case "-":
				return lt.Sub(rv), nil
			case "<":
				return lt.Before(rv), nil
			case ">":
				return lt.After(rv), nil
			case "<=":
				return !lt.After(rv), nil
			case ">=":
				return !lt.Before(rv), nil
			}
		}
	}
	if ld, ok := l.(time.Duration); ok {
		if rd, ok := r.(time.Duration); ok {
			switch op {
			case "+":
				return ld + rd, nil
			case "-":
				return ld - rd, nil
			case "<":
				return ld < rd, nil
			case ">":
				return ld > rd, nil
			case "<=":
				return ld <= rd, nil
			case ">=":
				return ld >= rd, nil
			}
		}
	}
	if lb, ok := l.(bool); ok {
		if rb, ok := r.(bool); ok {
			switch op {
			case "&":
				return lb && rb, nil
			case "|":
				return lb || rb, nil
			case "^":
				return lb != rb, nil
			}
		}
	}
	li, lInt := csInteger(l)
	ri, rInt := csInteger(r)
	if lInt && rInt {
		switch op {
		case "+":
			return li + ri, nil
		case "-":
			return li - ri, nil
		case "*":
			return li * ri, nil
		case "/", "%":
			if ri == 0 {
				return nil, csThrow("DivideByZeroException", "Attempted to divide by zero.")
			}
			if op == "/" {
				return li / ri, nil
			}
			return li % ri, nil
		case "<":
			return li < ri, nil
		case ">":
			return li > ri, nil
		case "<=":
			return li <= ri, nil
		case ">=":
			return li >= ri, nil
		case "&":
			return li & ri, nil
		case "|":
			return li | ri, nil
		case "^":
			return li ^ ri, nil
		case "<<":
			return li << uint(ri&63), nil
		case ">>":
			return li >> uint(ri&63), nil
		}
	}
	lf, lNum := csNumber(l)
	rf, rNum := csNumber(r)
	if lNum && rNum {
		switch op {
		case "+":
			return lf + rf, nil
		case "-":
			return lf - rf, nil
		case "*":
			return lf * rf, nil
		case "/":
			return lf / rf, nil
		case "%":
			return math.Mod(lf, rf), nil
		case "<":
			return lf < rf, nil
		case ">":
			return lf > rf, nil
		case "<=":
			return lf <= rf, nil
		case ">=":
			return lf >= rf, nil
		}
	}
	if l == nil || r == nil {
		switch op {
		case "<", ">", "<=", ">=":
			return false, nil
		case "+", "-", "*", "/", "%":
			return nil, nil
		}
	}
	return nil, csThrow("InvalidOperationException", "Operator '%s' cannot be applied to operands of type '%s' and '%s'.", op, csTypeOf(l), csTypeOf(r))
}

func csInteger(v any) (int64, bool) {
	switch v := v.(type) {
	case int64:
		return v, true
	case csChar:
		return int64(v), true
	}
	return 0, false
}

func csIs(typ string, v any) bool {
	switch typ {
	case "object":
		return v != nil
	case "string":
		_, ok := v.(string)
		return ok
	case "int":
		_, ok := v.(int64)
		return ok
	case "double":
		_, ok := v.(float64)
		return ok
	case "bool":
		_, ok := v.(bool)
		return ok
	case "char":
		_, ok := v.(csChar)
		return ok
	case "string[]":
		_, ok := v.([]string)
		return ok
	case "byte[]":
		_, ok := v.([]byte)
		return ok
	case "DateTime":
		_, ok := v.(time.Time)
		return ok
	case "TimeSpan":
		_, ok := v.(time.Duration)
		return ok
	case "Guid":
		_, ok := v.(csGuid)
		return ok
	}
	return false
}

var csTypeNames = map[string]string{
	"string": "System.String", "int": "System.Int32", "double": "System.Double", "bool": "System.Boolean", "char": "System.Char",
	"object": "System.Object", "string[]": "System.String[]", "byte[]": "System.Byte[]", "DateTime": "System.DateTime",
	"TimeSpan": "System.TimeSpan", "Guid": "System.Guid",
}

// csCast converts v to typ; numeric is an explicit cast, which converts
// between numeric types where unboxing does not.
func csCast(typ string, v any, numeric bool) (any, error) {
	if typ == "object" || csIs(typ, v) {
		return v, nil
	}
	if v == nil {
		switch typ {
		case "string", "string[]", "byte[]":
			return nil, nil
		}
		return nil, errNullReference
	}
	if numeric {
		switch typ {
		case "int":
			switch x := v.(type) {
			case float64:
				return int64(x), nil
			case csChar:
				return int64(x), nil
			}
		case "double":
			if x, ok := csNumber(v); ok {
				return x, nil
			}
		case "char":
			if x, ok := v.(int64); ok {
				return csChar(rune(x)), nil
			}
		}
	}
	return nil, csThrow("InvalidCastException", "Unable to cast object of type '%s' to type '%s'.", csTypeOf(v), csTypeNames[typ])
}

func csArgValues(args []csArg) []any {
	out := make([]any, len(args))
	for i, a := range args {
		out[i] = a.v
	}
	return out
}

func csNoMethod(recv any, name string) error {
	return csThrow("MissingMethodException", "'%s' does not contain a definition for '%s'.", csTypeOf(recv), name)
}

func csIndex(x, key any) (any, error) {
	switch v := x.(type) {
	case csIndexer:
		return v.csIndex(key)
	case string:
		i, ok := key.(int64)
		if !ok {
			break
		}
		r := []rune(v)
		if i < 0 || i >= int64(len(r)) {
			return nil, csThrow("IndexOutOfRangeException", "Index was outside the bounds of the array.")
		}
		return csChar(r[i]), nil
	case []string:
		i, ok := key.(int64)
		if !ok {
			break
		}
		if i < 0 || i >= int64(len(v)) {
			return nil, csThrow("IndexOutOfRangeException", "Index was outside the bounds of the array.")
		}
		return v[i], nil
	case []byte:
		i, ok := key.(int64)
		if !ok {
			break
		}
		if i < 0 || i >= int64(len(v)) {
			return nil, csThrow("IndexOutOfRangeException", "Index was outside the bounds of the array.")
		}
		return int64(v[i]), nil
	}
	return nil, csThrow("InvalidOperationException", "Cannot apply indexing to an expression of type '%s'.", csTypeOf(x))
}

func csGetMember(x any, name string) (any, error) {
	switch v := x.(type) {
	case csObject:
		return v.csGet(name)
	case csNamespace:
		switch string(v) + "." + name {
		case "System.Text", "System.Net", "Text.RegularExpressions":
			return csNamespace(string(v) + "." + name), nil
		}
		return csStaticType(name), nil
	case csType:
		return csStaticMember(v, name)
	case csEncoding:
		break
	case string:
		if name == "Length" {
			return int64(len([]rune(v))), nil
		}
	case []string:
		if name == "Length" {
			return int64(len(v)), nil
		}
	case []byte:
		if name == "Length" {
			return int64(len(v)), nil
		}
	case time.Time:
		switch name {
		case "Year":
			return int64(v.Year()), nil
		case "Month":
			return int64(v.Month()), nil
		case "Day":
			return int64(v.Day()), nil
		case "Hour":
			return int64(v.Hour()), nil
		case "Minute":
			return int64(v.Minute()), nil
		case "Second":
			return int64(v.Second()), nil
		case "Millisecond":
			return int64(v.Nanosecond() / int(time.Millisecond)), nil
		case "DayOfYear":
			return int64(v.YearDay()), nil
		case "DayOfWeek":
			return csEnum{"DayOfWeek", v.Weekday().String()}, nil
		case "Date":
			y, m, d := v.Date()
			return time.Date(y, m, d, 0, 0, 0, 0, v.Location()), nil
		case "TimeOfDay":
			y, m, d := v.Date()
			return v.Sub(time.Date(y, m, d, 0, 0, 0, 0, v.Location())), nil
		case "Ticks":
			return csTicks(v), nil
		}
	case time.Duration:
		switch name {
		case "TotalMilliseconds":
			return float64(v) / float64(time.Millisecond), nil
		case "TotalSeconds":
			return v.Seconds(), nil
		case "TotalMinutes":
			return v.Minutes(), nil
		case "TotalHours":
			return v.Hours(), nil
		case "TotalDays":
			return v.Hours() / 24, nil
		case "Milliseconds":
			return int64((v % time.Second) / time.Millisecond), nil
		case "Seconds":
			return int64((v % time.Minute) / time.Second), nil
		case "Minutes":
			return int64((v % time.Hour) / time.Minute), nil
		case "Hours":
			return int64((v % (24 * time.Hour)) / time.Hour), nil
		case "Days":
			return int64(v / (24 * time.Hour)), nil
		case "Ticks":
			return int64(v / 100), nil
		}
	}
	return nil, csThrow("MissingMemberException", "'%s' does not contain a definition for '%s'.", csTypeOf(x), name)
}

// csTicks counts the 100-nanosecond intervals since 0001-01-01.
func csTicks(t time.Time) int64 {
	const unixEpochTicks = 621355968000000000
	return unixEpochTicks + t.UTC().UnixNano()/100
}

func csStaticMember(t csType, name string) (any, error) {
	switch string(t) + "." + name {
	case "String.Empty":
		return "", nil
	case "DateTime.UtcNow":
		return time.Now().UTC(), nil
	case "DateTime.Now":
		return time.Now().UTC(), nil
	case "DateTime.Today":
		y, m, d := time.Now().UTC().Date()
		return time.Date(y, m, d, 0, 0, 0, 0, time.UTC), nil
	case "DateTime.MinValue":
		return time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC), nil
	case "DateTime.MaxValue":
		return time.Date(9999, 12, 31, 23, 59, 59, 999999900, time.UTC), nil
	case "TimeSpan.Zero":
		return time.Duration(0), nil
	case "Guid.Empty":
		return csGuid("00000000-0000-0000-0000-000000000000"), nil
	case "Int32.MaxValue":
		return int64(math.MaxInt32), nil
	case "Int32.MinValue":
		return int64(math.MinInt32), nil
	case "Encoding.UTF8", "Encoding.ASCII", "Encoding.Unicode", "Encoding.Default":
		return csEncoding(name), nil
	case "Math.PI":
		return math.Pi, nil
	}
	switch t {
	case "StringComparison", "StringSplitOptions", "DateTimeKind":
		return csEnum{string(t), name}, nil
	}
	return nil, csThrow("MissingMemberException", "'%s' does not contain a definition for '%s'.", t, name)
}

func csArgString(args []csArg, i int) (string, bool) {
	if i >= len(args) {
		return "", false
	}
	s, ok := args[i].v.(string)
	return s, ok || args[i].v == nil
}

func csArgInt(args []csArg, i int) (int64, bool) {
	if i >= len(args) {
		return 0, false
	}
	n, ok := args[i].v.(int64)
	return n, ok
}

func csIgnoreCase(args []csArg, i int) bool {
	if i >= len(args) {
		return false
	}
	e, ok := args[i].v.(csEnum)
	return ok && strings.HasSuffix(e.name, "IgnoreCase")
}

func csCallMethod(recv any, name string, typeArgs []string, args []csArg) (any, error) {
	if name == "ToString" && len(args) == 0 {
		if _, ok := recv.(csCaller); !ok {
			return csString(recv), nil
		}
	}
	if name == "Equals" && len(args) == 1 {
		if _, ok := recv.(string); !ok {
			return csEquals(recv, args[0].v), nil
		}
	}
	switch v := recv.(type) {
	case csCaller:
		return v.csCall(name, typeArgs, args)
	case csType:
		return csStaticCall(v, name, args)
	case csEncoding:
		switch name {
		case "GetBytes":
			if s, ok := csArgString(args, 0); ok && len(args) == 1 {
				if s == "" && args[0].v == nil {
					return nil, csThrow("ArgumentNullException", "Value cannot be null.")
				}
				return []byte(s), nil
			}
		case "GetString":
			if len(args) == 1 {
				if b, ok := args[0].v.([]byte); ok {
					return string(b), nil
				}
			}
		}
	case string:
		return csStringMethod(v, name, args)
	case []string:
		return csSequenceMethod(v, name, args)
	case time.Time:
		return csDateTimeMethod(v, name, args)
	case csGuid:
		if name == "ToString" && len(args) == 1 {
			switch args[0].v {
			case "N", "n":
				return strings.ReplaceAll(string(v), "-", ""), nil
			case "D", "d":
				return string(v), nil
			case "B", "b":
				return "{" + string(v) + "}", nil
			}
		}
	case int64, float64:
		if name == "ToString" && len(args) == 1 {
			if f, ok := args[0].v.(string); ok {
				return csFormatNumber(v, f)
			}
		}
		if name == "CompareTo" && len(args) == 1 {
			lf, _ := csNumber(v)
			rf, ok := csNumber(args[0].v)
			if ok {
				switch {
				case lf < rf:
					return int64(-1), nil
				case lf > rf:
					return int64(1), nil
				}
				return int64(0), nil
			}
		}
	}
	return nil, csNoMethod(recv, name)
}

func csFormatNumber(v any, format string) (any, error) {
	f, _ := csNumber(v)
	if len(format) >= 1 {
		digits := -1
		if len(format) > 1 {
			n, err := strconv.Atoi(format[1:])
			if err != nil {
				return nil, csThrow("FormatException", "Format specifier was invalid.")
			}
			digits = n
		}
		switch format[0] {
		case 'D', 'd':
			i, ok := v.(int64)
			if !ok {
				return nil, csThrow("FormatException", "Format specifier was invalid.")
			}
			s := strconv.FormatInt(absInt(i), 10)
			for len(s) < digits {
				s = "0" + s
			}
			if i < 0 {
				s = "-" + s
			}
			return s, nil
		case 'F', 'f', 'N', 'n':
			if digits < 0 {
				digits = 2
			}
			return strconv.FormatFloat(f, 'f', digits, 64), nil
		case 'X', 'x':
			i, ok := v.(int64)
			if !ok {
				return nil, csThrow("FormatException", "Format specifier was invalid.")
			}
			s := strconv.FormatInt(i, 16)
			if format[0] == 'X' {
				s = strings.ToUpper(s)
			}
			for len(s) < digits {
				s = "0" + s
			}
			return s, nil
		}
	}
	return nil, csThrow("FormatException", "The format %q is not supported.", format)
}

func absInt(i int64) int64 {
	if i < 0 {
		return -i
	}
	return i
}

func csStaticCall(t csType, name string, args []csArg) (any, error) {
	vals := csArgValues(args)
	switch string(t) + "." + name {
	case "String.IsNullOrEmpty":
		if len(args) == 1 {
			s, _ := vals[0].(string)
			return s == "", nil
		}
	case "String.IsNullOrWhiteSpace":
		if len(args) == 1 {
			s, _ := vals[0].(string)
			return strings.TrimSpace(s) == "", nil
		}
	case "String.Join":
		if len(args) >= 2 {
			sep := csString(vals[0])
			if arr, ok := vals[1].([]string); ok && len(args) == 2 {
				return strings.Join(arr, sep), nil
			}
			parts := make([]string, 0, len(vals)-1)
			for _, v := range vals[1:] {
				parts = append(parts, csString(v))
			}
			return strings.Join(parts, sep), nil
		}
	case "String.Concat":
		var b strings.Builder
		for _, v := range vals {
			b.WriteString(csString(v))
		}
		return b.String(), nil
	case "String.Format":
		if len(args) >= 1 {
			if f, ok := vals[0].(string); ok {
				return csStringFormat(f, vals[1:])
			}
		}
	case "String.Equals":
		if len(args) >= 2 {
			a, aok := vals[0].(string)
			b, bok := vals[1].(string)
			if vals[0] == nil || vals[1] == nil {
				return vals[0] == nil && vals[1] == nil, nil
			}
			if aok && bok {
				if csIgnoreCase(args, 2) {
					return strings.EqualFold(a, b), nil
				}
				return a == b, nil
			}
		}
	case "String.Compare":
		if len(args) >= 2 {
			a, _ := vals[0].(string)
			b, _ := vals[1].(string)
			if csIgnoreCase(args, 2) || len(args) == 3 && vals[2] == true {
				a, b = strings.ToLower(a), strings.ToLower(b)
			}
			return int64(strings.Compare(a, b)), nil
		}
	case "Int32.Parse", "Double.Parse", "Boolean.Parse":
		if len(args) == 1 {
			s, ok := vals[0].(string)
			if !ok {
				return nil, csThrow("ArgumentNullException", "Value cannot be null.")
			}
			v, ok := csParse(t, s)
			if !ok {
				return nil, csThrow("FormatException", "The input string '%s' was not in a correct format.", s)
			}
			return v, nil
		}
	case "Int32.TryParse", "Double.TryParse", "Boolean.TryParse":
		if len(args) == 2 && args[1].out {
			s, _ := vals[0].(string)
			v, ok := csParse(t, s)
			if !ok {
				v, _ = csParse(t, map[csType]string{"Boolean": "false"}[t])
				if v == nil {
					v = map[csType]any{"Int32": int64(0), "Double": float64(0)}[t]
				}
			}
			args[1].setOut(v)
			return ok, nil
		}
	case "Convert.ToBase64String":
		if len(args) == 1 {
			if b, ok := vals[0].([]byte); ok {
				return base64.StdEncoding.EncodeToString(b), nil
			}
		}
	case "Convert.FromBase64String":
		if len(args) == 1 {
			if s, ok := vals[0].(string); ok {
				b, err := base64.StdEncoding.DecodeString(s)
				if err != nil {
					return nil, csThrow("FormatException", "The input is not a valid Base-64 string as it contains a non-base 64 character, more than two padding characters, or an illegal character among the padding characters.")
				}
				return b, nil
			}
		}
	case "Convert.ToInt32", "Convert.ToInt64":
		if len(args) == 1 {
			switch x := vals[0].(type) {
			case nil:
				return int64(0), nil
			case string:
				if v, ok := csParse("Int32", x); ok {
					return v, nil
				}
				return nil, csThrow("FormatException", "The input string '%s' was not in a correct format.", x)
			case float64:
				return int64(math.RoundToEven(x)), nil
			case bool:
				if x {
					return int64(1), nil
				}
				return int64(0), nil
			case int64:
				return x, nil
			}
		}
	case "Convert.ToDouble":
		if len(args) == 1 {
			if x, ok := csNumber(vals[0]); ok {
				return x, nil
			}
			if s, ok := vals[0].(string); ok {
				if v, ok := csParse("Double", s); ok {
					return v, nil
				}
			}
		}
	case "Convert.ToBoolean":
		if len(args) == 1 {
			switch x := vals[0].(type) {
			case bool:
				return x, nil
			case string:
				if v, ok := csParse("Boolean", x); ok {
					return v, nil
				}
			case int64:
				return x != 0, nil
			}
		}
	case "Convert.ToString":
		if len(args) == 1 {
			return csString(vals[0]), nil
		}
	case "Math.Max", "Math.Min":
		if len(args) == 2 {
			li, lok := vals[0].(int64)
			ri, rok := vals[1].(int64)
			if lok && rok {
				if (name == "Max") == (li > ri) {
					return li, nil
				}
				return ri, nil
			}
			lf, lok := csNumber(vals[0])
			rf, rok := csNumber(vals[1])
			if lok && rok {
				if name == "Max" {
					return math.Max(lf, rf), nil
				}
				return math.Min(lf, rf), nil
			}
		}
	case "Math.Abs":
		if len(args) == 1 {
			switch x := vals[0].(type) {
			case int64:
				return absInt(x), nil
			case float64:
				return math.Abs(x), nil
			}
		}
	case "Math.Floor", "Math.Ceiling", "Math.Round", "Math.Sqrt", "Math.Pow":
		f := map[string]func(float64) float64{"Floor": math.Floor, "Ceiling": math.Ceil, "Round": math.RoundToEven, "Sqrt": math.Sqrt}[name]
		if name == "Pow" && len(args) == 2 {
			a, aok := csNumber(vals[0])
			b, bok := csNumber(vals[1])
			if aok && bok {
				return math.Pow(a, b), nil
			}
		}
		if f != nil && len(args) == 1 {
			if x, ok := csNumber(vals[0]); ok {
				return f(x), nil
			}
		}
	case "Guid.NewGuid":
		if len(args) == 0 {
			return csGuid(uuid.NewString()), nil
		}
	case "Guid.Parse":
		if len(args) == 1 {
			if s, ok := vals[0].(string); ok {
				g, err := uuid.Parse(s)
				if err != nil {
					return nil, csThrow("FormatException", "Unrecognized Guid format.")
				}
				return csGuid(g.String()), nil
			}
		}
	case "DateTime.Parse":
		if len(args) == 1 {
			if s, ok := vals[0].(string); ok {
				for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02", time.RFC1123, "1/2/2006 3:04:05 PM", "1/2/2006"} {
					if t, err := time.Parse(layout, s); err == nil {
						return t.UTC(), nil
					}
				}
				return nil, csThrow("FormatException", "String '%s' was not recognized as a valid DateTime.", s)
			}
		}
	case "TimeSpan.FromSeconds", "TimeSpan.FromMinutes", "TimeSpan.FromHours", "TimeSpan.FromDays", "TimeSpan.FromMilliseconds":
		unit := map[string]time.Duration{"FromSeconds": time.Second, "FromMinutes": time.Minute, "FromHours": time.Hour, "FromDays": 24 * time.Hour, "FromMilliseconds": time.Millisecond}[name]
		if len(args) == 1 {
			if x, ok := csNumber(vals[0]); ok {
				return time.Duration(x * float64(unit)), nil
			}
		}
	case "Uri.EscapeDataString":
		if s, ok := csArgString(args, 0); ok && len(args) == 1 {
			return strings.ReplaceAll(url.QueryEscape(s), "+", "%20"), nil
		}
	case "Uri.UnescapeDataString", "WebUtility.UrlDecode":
		if s, ok := csArgString(args, 0); ok && len(args) == 1 {
			if name == "UrlDecode" {
				s = strings.ReplaceAll(s, "+", " ")
			}
			out, err := url.PathUnescape(s)
			if err != nil {
				return s, nil
			}
			return out, nil
		}
	case "WebUtility.UrlEncode":
		if s, ok := csArgString(args, 0); ok && len(args) == 1 {
			return url.QueryEscape(s), nil
		}
	case "WebUtility.HtmlEncode":
		if s, ok := csArgString(args, 0); ok && len(args) == 1 {
			return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&#39;").Replace(s), nil
		}
	case "Char.IsDigit", "Char.IsLetter", "Char.IsWhiteSpace", "Char.IsLetterOrDigit", "Char.IsUpper", "Char.IsLower":
		if len(args) == 1 {
			if c, ok := vals[0].(csChar); ok {
				test := map[string]func(rune) bool{"IsDigit": unicode.IsDigit, "IsLetter": unicode.IsLetter, "IsWhiteSpace": unicode.IsSpace,
					"IsLetterOrDigit": func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }, "IsUpper": unicode.IsUpper, "IsLower": unicode.IsLower}[name]
				return test(rune(c)), nil
			}
		}
	}
	return nil, csThrow("MissingMethodException", "'%s' does not contain a definition for '%s' taking %d arguments.", t, name, len(args))
}

func csParse(t csType, s string) (any, bool) {
	s = strings.TrimSpace(s)
	switch t {
	case "Int32":
		v, err := strconv.ParseInt(s, 10, 64)
		return v, err == nil
	case "Double":
		v, err := strconv.ParseFloat(s, 64)
		return v, err == nil
	case "Boolean":
		switch strings.ToLower(s) {
		case "true":
			return true, true
		case "false":
			return false, true
		}
	}
	return nil, false
}

// csStringFormat fills composite format items {index}.
func csStringFormat(format string, args []any) (any, error) {
	var b strings.Builder
	for i := 0; i < len(format); i++ {
		c := format[i]
		switch {
		case c == '{' && i+1 < len(format) && format[i+1] == '{':
			b.WriteByte('{')
			i++
		case c == '}' && i+1 < len(format) && format[i+1] == '}':
			b.WriteByte('}')
			i++
		case c == '{':
			end := strings.IndexByte(format[i:], '}')
			if end < 0 {
				return nil, csThrow("FormatException", "Input string was not in a correct format.")
			}
			item := format[i+1 : i+end]
			spec := ""
			if j := strings.IndexByte(item, ':'); j >= 0 {
				item, spec = item[:j], item[j+1:]
			}
			n, err := strconv.Atoi(strings.TrimSpace(item))
			if err != nil || n < 0 || n >= len(args) {
				return nil, csThrow("FormatException", "Index (zero based) must be greater than or equal to zero and less than the size of the argument list.")
			}
			if spec != "" {
				s, err := csCallMethod(args[n], "ToString", nil, []csArg{{v: spec}})
				if err != nil {
					return nil, err
				}
				b.WriteString(csString(s))
			} else {
				b.WriteString(csString(args[n]))
			}
			i += end
		default:
			b.WriteByte(c)
		}
	}
	return b.String(), nil
}

func csStringMethod(s, name string, args []csArg) (any, error) {
	arg0, has0 := csArgString(args, 0)
	if len(args) > 0 {
		if c, ok := args[0].v.(csChar); ok {
			arg0, has0 = string(rune(c)), true
		}
	}
	fold := func(x string) string { return x }
	switch name {
	case "Contains", "StartsWith", "EndsWith", "IndexOf", "LastIndexOf", "Equals":
		if csIgnoreCase(args, 1) {
			fold = strings.ToLower
		}
	}
	switch name {
	case "Contains":
		if has0 {
			return strings.Contains(fold(s), fold(arg0)), nil
		}
	case "StartsWith":
		if has0 {
			return strings.HasPrefix(fold(s), fold(arg0)), nil
		}
	case "EndsWith":
		if has0 {
			return strings.HasSuffix(fold(s), fold(arg0)), nil
		}
	case "Equals":
		if len(args) >= 1 {
			o, ok := args[0].v.(string)
			return ok && fold(s) == fold(o), nil
		}
	case "IndexOf", "LastIndexOf":
		if has0 {
			var i int
			if name == "IndexOf" {
				i = strings.Index(fold(s), fold(arg0))
			} else {
				i = strings.LastIndex(fold(s), fold(arg0))
			}
			if i < 0 {
				return int64(-1), nil
			}
			return int64(len([]rune(s[:i]))), nil
		}
	case "Substring":
		r := []rune(s)
		start, ok := csArgInt(args, 0)
		if !ok {
			break
		}
		end := int64(len(r))
		if n, ok := csArgInt(args, 1); ok {
			end = start + n
		}
		if start < 0 || start > int64(len(r)) || end < start || end > int64(len(r)) {
			return nil, csThrow("ArgumentOutOfRangeException", "Index and length must refer to a location within the string.")
		}
		return string(r[start:end]), nil
	case "Replace":
		if len(args) == 2 {
			from, to := csString(args[0].v), csString(args[1].v)
			if from == "" {
				return nil, csThrow("ArgumentException", "String cannot be of zero length.")
			}
			return strings.ReplaceAll(s, from, to), nil
		}
	case "ToLower", "ToLowerInvariant":
		return strings.ToLower(s), nil
	case "ToUpper", "ToUpperInvariant":
		return strings.ToUpper(s), nil
	case "Trim", "TrimStart", "TrimEnd":
		cut := " \t\r\n\v\f"
		if len(args) > 0 {
			cut = ""
			for _, a := range args {
				cut += csString(a.v)
			}
		}
		switch name {
		case "TrimStart":
			return strings.TrimLeft(s, cut), nil
		case "TrimEnd":
			return strings.TrimRight(s, cut), nil
		}
		return strings.Trim(s, cut), nil
	case "Split":
		if len(args) == 0 {
			return strings.Fields(s), nil
		}
		var seps []string
		removeEmpty := false
		for _, a := range args {
			if e, ok := a.v.(csEnum); ok {
				removeEmpty = e.name == "RemoveEmptyEntries"
				continue
			}
			seps = append(seps, csString(a.v))
		}
		parts := []string{s}
		for _, sep := range seps {
			var next []string
			for _, p := range parts {
				next = append(next, strings.Split(p, sep)...)
			}
			parts = next
		}
		if removeEmpty {
			kept := parts[:0]
			for _, p := range parts {
				if p != "" {
					kept = append(kept, p)
				}
			}
			parts = kept
		}
		return parts, nil
	case "PadLeft", "PadRight":
		n, ok := csArgInt(args, 0)
		if !ok {
			break
		}
		pad := " "
		if len(args) == 2 {
			pad = csString(args[1].v)
		}
		for int64(len([]rune(s))) < n {
			if name == "PadLeft" {
				s = pad + s
			} else {
				s += pad
			}
		}
		return s, nil
	case "ToString":
		return s, nil
	case "ToCharArray":
		var out []string
		for _, r := range s {
			out = append(out, string(r))
		}
		return out, nil
	}
	return nil, csThrow("MissingMethodException", "'System.String' does not contain a definition for '%s' taking %d arguments.", name, len(args))
}

func csSequenceMethod(v []string, name string, args []csArg) (any, error) {
	switch name {
	case "Contains":
		if len(args) == 1 {
			for _, s := range v {
				if csEquals(s, args[0].v) {
					return true, nil
				}
			}
			return false, nil
		}
	case "First", "Last", "Single":
		if len(args) == 0 {
			if len(v) == 0 || name == "Single" && len(v) != 1 {
				return nil, csThrow("InvalidOperationException", "Sequence contains no elements")
			}
			if name == "Last" {
				return v[len(v)-1], nil
			}
			return v[0], nil
		}
	case "FirstOrDefault", "LastOrDefault":
		if len(args) == 0 {
			if len(v) == 0 {
				return nil, nil
			}
			if name == "LastOrDefault" {
				return v[len(v)-1], nil
			}
			return v[0], nil
		}
	case "Count":
		if len(args) == 0 {
			return int64(len(v)), nil
		}
	case "Any":
		if len(args) == 0 {
			return len(v) > 0, nil
		}
	case "ToArray", "ToList":
		if len(args) == 0 {
			return v, nil
		}
	}
	return nil, csNoMethod(v, name)
}

func csDateTimeMethod(t time.Time, name string, args []csArg) (any, error) {
	add := map[string]time.Duration{"AddMilliseconds": time.Millisecond, "AddSeconds": time.Second, "AddMinutes": time.Minute, "AddHours": time.Hour, "AddDays": 24 * time.Hour}
	if unit, ok := add[name]; ok && len(args) == 1 {
		if x, ok := csNumber(args[0].v); ok {
			return t.Add(time.Duration(x * float64(unit))), nil
		}
	}
	switch name {
	case "AddMonths", "AddYears":
		if n, ok := csArgInt(args, 0); ok {
			if name == "AddMonths" {
				return t.AddDate(0, int(n), 0), nil
			}
			return t.AddDate(int(n), 0, 0), nil
		}
	case "Add", "Subtract":
		if len(args) == 1 {
			switch x := args[0].v.(type) {
			case time.Duration:
				if name == "Subtract" {
					x = -x
				}
				return t.Add(x), nil
			case time.Time:
				if name == "Subtract" {
					return t.Sub(x), nil
				}
			}
		}
	case "ToUniversalTime", "ToLocalTime":
		return t.UTC(), nil
	case "ToString":
		if f, ok := csArgString(args, 0); ok && len(args) == 1 {
			return csFormatDateTime(t, f)
		}
	}
	return nil, csNoMethod(t, name)
}

// csFormatDateTime renders the standard formats o, s, u and r, and custom
// formats built from the common specifiers.
func csFormatDateTime(t time.Time, f string) (any, error) {
	switch f {
	case "o", "O":
		return t.Format("2006-01-02T15:04:05.0000000Z07:00"), nil
	case "s":
		return t.Format("2006-01-02T15:04:05"), nil
	case "u":
		return t.UTC().Format("2006-01-02 15:04:05Z"), nil
	case "r", "R":
		return t.UTC().Format("Mon, 02 Jan 2006 15:04:05 GMT"), nil
	}
	if len(f) == 1 {
		return nil, csThrow("FormatException", "The format %q is not supported.", f)
	}
	repl := []struct{ spec, layout string }{
		{"yyyy", "2006"}, {"yy", "06"}, {"MMMM", "January"}, {"MMM", "Jan"}, {"MM", "01"}, {"dddd", "Monday"}, {"ddd", "Mon"}, {"dd", "02"},
		{"HH", "15"}, {"hh", "03"}, {"mm", "04"}, {"ss", "05"}, {"fffffff", ".0000000"}, {"ffffff", ".000000"}, {"fff", ".000"}, {"tt", "PM"}, {"zzz", "-07:00"},
	}
	var b strings.Builder
	for i := 0; i < len(f); {
		matched := false
		for _, r := range repl {
			if strings.HasPrefix(f[i:], r.spec) {
				b.WriteString(r.layout)
				i += len(r.spec)
				matched = true
				break
			}
		}
		if matched {
			continue
		}
		switch c := f[i]; {
		case c == '\'':
			end := strings.IndexByte(f[i+1:], '\'')
			if end < 0 {
				return nil, csThrow("FormatException", "Cannot find a matching quote character for the character '''.")
			}
			b.WriteString(f[i+1 : i+1+end])
			i += end + 2
		case strings.ContainsRune("yMdHhmsftzK", rune(c)):
			return nil, csThrow("FormatException", "The format %q is not supported.", f)
		default:
			b.WriteByte(c)
			i++
		}
	}
	out := t.Format(b.String())
	// Go writes a fraction layout with its leading dot.
	if strings.Contains(f, ".fff") {
		out = strings.Replace(out, "..", ".", 1)
	}
	return out, nil
}

// csDictionary is the shape the context's read-only dictionaries share.
type csDictionary interface {
	keys() []string
	lookup(key string) (any, bool)
}

func csDictionaryCall(d csDictionary, typeName, name string, args []csArg) (any, error) {
	switch name {
	case "ContainsKey":
		if k, ok := csArgString(args, 0); ok && len(args) == 1 {
			_, found := d.lookup(k)
			return found, nil
		}
	case "TryGetValue":
		if k, ok := csArgString(args, 0); ok && len(args) == 2 && args[1].out {
			v, found := d.lookup(k)
			args[1].setOut(v)
			return found, nil
		}
	case "Count":
		if len(args) == 0 {
			return int64(len(d.keys())), nil
		}
	}
	return nil, csThrow("MissingMethodException", "'%s' does not contain a definition for '%s' taking %d arguments.", typeName, name, len(args))
}

func csKeyNotFound(key string) error {
	return csThrow("KeyNotFoundException", "The given key '%s' was not present in the dictionary.", key)
}
