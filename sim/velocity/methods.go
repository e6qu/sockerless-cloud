package velocity

import (
	"fmt"
	"math"
	"math/big"
	"slices"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

func indexOutOfBounds(i, size int) error {
	return fmt.Errorf("java.lang.IndexOutOfBoundsException: Index: %d, Size: %d", i, size)
}

func stringIndexOutOfBounds(i int) error {
	return fmt.Errorf("java.lang.StringIndexOutOfBoundsException: String index out of range: %d", i)
}

// property resolves $v.name the way Velocity 1.7's introspection does: a Map
// answers get("name"); anything else tries getname(), getName(),
// get("name"), isname() and isName() in turn.
func (s *state) property(v any, name string) (any, error) {
	if m, ok := v.(*Map); ok {
		r, _ := m.Get(name)
		return r, nil
	}
	if g, ok := v.(Getter); ok {
		if r, ok := g.Get(name); ok {
			return normalize(r), nil
		}
	}
	flipped := flipFirst(name)
	calls := []struct {
		name string
		args []any
	}{
		{"get" + name, nil}, {"get" + flipped, nil}, {"get", []any{name}},
		{"is" + name, nil}, {"is" + flipped, nil},
	}
	for _, c := range calls {
		r, ok, err := s.invoke(v, c.name, c.args)
		if err != nil {
			return nil, err
		}
		if ok {
			return r, nil
		}
	}
	return nil, nil
}

func flipFirst(name string) string {
	r, size := utf8.DecodeRuneInString(name)
	if unicode.IsLower(r) {
		return string(unicode.ToUpper(r)) + name[size:]
	}
	return string(unicode.ToLower(r)) + name[size:]
}

// method calls $v.name(args); a method v lacks yields null.
func (s *state) method(v any, name string, args []any) (any, error) {
	r, ok, err := s.invoke(v, name, args)
	if !ok {
		return nil, err
	}
	return r, err
}

func (s *state) invoke(v any, name string, args []any) (any, bool, error) {
	switch v := v.(type) {
	case string:
		return s.stringMethod(v, name, args)
	case int64, float64, *big.Int:
		return numberMethod(v, name, args)
	case bool:
		if name == "booleanValue" && len(args) == 0 {
			return v, true, nil
		}
	case *List:
		return s.listMethod(v, name, args)
	case *Map:
		return mapMethod(v, name, args)
	case Object:
		r, ok, err := v.Method(name, args)
		if err != nil {
			return nil, true, err
		}
		return normalize(r), ok, nil
	}
	return objectMethod(v, name, args)
}

// objectMethod answers the java.lang.Object methods every value has.
func objectMethod(v any, name string, args []any) (any, bool, error) {
	switch {
	case name == "toString" && len(args) == 0:
		str, err := javaString(v)
		return str, true, err
	case name == "equals" && len(args) == 1:
		eq, err := javaEquals(v, args[0])
		return eq, true, err
	}
	return nil, false, nil
}

// noOverload answers a call whose argument fits no overload: a null
// argument reaches the method and throws, anything else matches nothing.
func noOverload(a any) (any, bool, error) {
	if a == nil {
		return nil, true, errNullPointer
	}
	return nil, false, nil
}

// intArg reads a Java int parameter: an Integer, or a Long within int's
// range.
func intArg(a any) (int, bool) {
	n, ok := a.(int64)
	if !ok || n < math.MinInt32 || n > math.MaxInt32 {
		return 0, false
	}
	return int(n), true
}

func u16(s string) []uint16 { return utf16.Encode([]rune(s)) }

func fromU16(u []uint16) string { return string(utf16.Decode(u)) }

// stringMethod implements java.lang.String's methods. Indexes count UTF-16
// code units, as Java's do.
func (s *state) stringMethod(str, name string, args []any) (any, bool, error) {
	switch len(args) {
	case 0:
		switch name {
		case "length":
			return int64(len(u16(str))), true, nil
		case "isEmpty":
			return str == "", true, nil
		case "trim":
			return strings.TrimFunc(str, func(r rune) bool { return r <= ' ' }), true, nil
		case "toLowerCase":
			return strings.ToLower(str), true, nil
		case "toUpperCase":
			return strings.ToUpper(str), true, nil
		case "toString":
			return str, true, nil
		}
	case 1:
		a := args[0]
		switch name {
		case "equals":
			b, ok := a.(string)
			return ok && b == str, true, nil
		case "equalsIgnoreCase":
			b, ok := a.(string)
			return ok && compareIgnoreCase(u16(str), u16(b)) == 0, true, nil
		case "charAt":
			i, ok := intArg(a)
			if !ok {
				return noOverload(a)
			}
			u := u16(str)
			if i < 0 || i >= len(u) {
				return nil, true, stringIndexOutOfBounds(i)
			}
			return fromU16(u[i : i+1]), true, nil
		case "substring":
			i, ok := intArg(a)
			if !ok {
				return noOverload(a)
			}
			u := u16(str)
			if i < 0 || i > len(u) {
				return nil, true, stringIndexOutOfBounds(len(u) - i)
			}
			return fromU16(u[i:]), true, nil
		case "indexOf", "lastIndexOf":
			needle, ok := charSequenceOrChar(a)
			if !ok {
				return noOverload(a)
			}
			h := u16(str)
			if needle == nil {
				return int64(-1), true, nil
			}
			if name == "indexOf" {
				return int64(indexU16(h, needle, 0)), true, nil
			}
			return int64(lastIndexU16(h, needle, len(h))), true, nil
		}
		b, ok := a.(string)
		if !ok {
			switch name {
			case "contains", "startsWith", "endsWith", "concat", "matches", "split", "compareTo", "compareToIgnoreCase":
				return noOverload(a)
			}
			return objectMethod(str, name, args)
		}
		switch name {
		case "contains":
			return strings.Contains(str, b), true, nil
		case "startsWith":
			return strings.HasPrefix(str, b), true, nil
		case "endsWith":
			return strings.HasSuffix(str, b), true, nil
		case "concat":
			if len(str)+len(b) > maxOutput {
				return nil, true, errOutputTooLarge
			}
			return str + b, true, nil
		case "compareTo":
			return int64(compareU16(u16(str), u16(b))), true, nil
		case "compareToIgnoreCase":
			return int64(compareIgnoreCase(u16(str), u16(b))), true, nil
		case "matches":
			re, err := s.javaRegexp(b, true)
			if err != nil {
				return nil, true, err
			}
			return re.MatchString(str), true, nil
		case "split":
			re, err := s.javaRegexp(b, false)
			if err != nil {
				return nil, true, err
			}
			return stringList(javaSplit(re, str, 0)), true, nil
		}
	case 2:
		a, b := args[0], args[1]
		switch name {
		case "substring":
			i, ok1 := intArg(a)
			j, ok2 := intArg(b)
			if !ok1 || !ok2 {
				if a == nil || b == nil {
					return nil, true, errNullPointer
				}
				return nil, false, nil
			}
			u := u16(str)
			switch {
			case i < 0:
				return nil, true, stringIndexOutOfBounds(i)
			case j > len(u):
				return nil, true, stringIndexOutOfBounds(j)
			case i > j:
				return nil, true, stringIndexOutOfBounds(j - i)
			}
			return fromU16(u[i:j]), true, nil
		case "indexOf", "lastIndexOf":
			needle, ok := charSequenceOrChar(a)
			from, ok2 := intArg(b)
			if !ok || !ok2 {
				return noOverload(a)
			}
			if needle == nil {
				return int64(-1), true, nil
			}
			if name == "indexOf" {
				return int64(indexU16(u16(str), needle, from)), true, nil
			}
			return int64(lastIndexU16(u16(str), needle, from)), true, nil
		case "startsWith":
			prefix, ok := a.(string)
			off, ok2 := intArg(b)
			if !ok || !ok2 {
				return noOverload(a)
			}
			h, n := u16(str), u16(prefix)
			return off >= 0 && off+len(n) <= len(h) && slices.Equal(h[off:off+len(n)], n), true, nil
		case "split":
			pattern, ok := a.(string)
			limit, ok2 := intArg(b)
			if !ok || !ok2 {
				return noOverload(a)
			}
			re, err := s.javaRegexp(pattern, false)
			if err != nil {
				return nil, true, err
			}
			return stringList(javaSplit(re, str, limit)), true, nil
		}
		from, ok1 := a.(string)
		to, ok2 := b.(string)
		if !ok1 || !ok2 {
			if a == nil || b == nil {
				return nil, true, errNullPointer
			}
			return nil, false, nil
		}
		switch name {
		case "replace":
			n := strings.Count(str, from)
			if len(str)+n*(len(to)-len(from)) > maxOutput {
				return nil, true, errOutputTooLarge
			}
			return strings.ReplaceAll(str, from, to), true, nil
		case "replaceAll", "replaceFirst":
			re, err := s.javaRegexp(from, false)
			if err != nil {
				return nil, true, err
			}
			out, err := javaReplace(re, str, to, name == "replaceAll")
			return out, true, err
		}
	}
	return objectMethod(str, name, args)
}

// charSequenceOrChar reads indexOf's argument: a String, or an int code
// point. A value that is no code point yields a nil needle, which Java
// never finds.
func charSequenceOrChar(a any) ([]uint16, bool) {
	switch a := a.(type) {
	case string:
		return u16(a), true
	case int64:
		if a < 0 || a > unicode.MaxRune || (a >= 0xD800 && a <= 0xDFFF) {
			return nil, true
		}
		return utf16.Encode([]rune{rune(a)}), true
	}
	return nil, false
}

func stringList(parts []string) *List {
	l := &List{items: make([]any, len(parts))}
	for i, p := range parts {
		l.items[i] = p
	}
	return l
}

func indexU16(h, n []uint16, from int) int {
	from = max(from, 0)
	if from >= len(h) {
		if len(n) == 0 {
			return len(h)
		}
		return -1
	}
	for i := from; i+len(n) <= len(h); i++ {
		if slices.Equal(h[i:i+len(n)], n) {
			return i
		}
	}
	return -1
}

func lastIndexU16(h, n []uint16, from int) int {
	if from < 0 {
		return -1
	}
	from = min(from, len(h)-len(n))
	for i := from; i >= 0; i-- {
		if slices.Equal(h[i:i+len(n)], n) {
			return i
		}
	}
	return -1
}

func compareU16(a, b []uint16) int {
	for i := range min(len(a), len(b)) {
		if a[i] != b[i] {
			return int(a[i]) - int(b[i])
		}
	}
	return len(a) - len(b)
}

// compareIgnoreCase is String.compareToIgnoreCase: each char folds through
// toUpperCase and then toLowerCase.
func compareIgnoreCase(a, b []uint16) int {
	for i := range min(len(a), len(b)) {
		x, y := a[i], b[i]
		if x == y {
			continue
		}
		x = uint16(unicode.ToLower(unicode.ToUpper(rune(x))))
		y = uint16(unicode.ToLower(unicode.ToUpper(rune(y))))
		if x != y {
			return int(x) - int(y)
		}
	}
	return len(a) - len(b)
}

func numberMethod(v any, name string, args []any) (any, bool, error) {
	switch len(args) {
	case 0:
		switch name {
		case "intValue":
			n, _ := javaIntValue(v)
			return n, true, nil
		case "longValue":
			return javaLongValue(v), true, nil
		case "doubleValue":
			return toFloat(v), true, nil
		}
	case 1:
		if name == "compareTo" {
			if !sameClass(v, args[0]) {
				return noOverload(args[0])
			}
			if x, ok := v.(float64); ok {
				if y, ok := args[0].(float64); ok {
					return int64(javaDoubleCompare(x, y)), true, nil
				}
			}
			return int64(compareNumbers(v, args[0])), true, nil
		}
	}
	return objectMethod(v, name, args)
}

func javaLongValue(v any) int64 {
	switch v := v.(type) {
	case int64:
		return v
	case *big.Int:
		low := new(big.Int).And(v, new(big.Int).SetUint64(math.MaxUint64))
		return int64(low.Uint64())
	case float64:
		switch {
		case math.IsNaN(v):
			return 0
		case v >= math.MaxInt64:
			return math.MaxInt64
		case v <= math.MinInt64:
			return math.MinInt64
		}
		return int64(v)
	}
	return 0
}

// javaDoubleCompare is Double.compare: -0.0 sorts below 0.0 and NaN above
// everything.
func javaDoubleCompare(x, y float64) int {
	switch {
	case x < y:
		return -1
	case x > y:
		return 1
	}
	xb, yb := int64(math.Float64bits(x)), int64(math.Float64bits(y))
	if math.IsNaN(x) {
		xb = 0x7ff8000000000000
	}
	if math.IsNaN(y) {
		yb = 0x7ff8000000000000
	}
	switch {
	case xb < yb:
		return -1
	case xb > yb:
		return 1
	}
	return 0
}

// listMethod implements java.util.ArrayList's methods. A method Java
// declares void returns "", which renders as nothing.
func (s *state) listMethod(l *List, name string, args []any) (any, bool, error) {
	n := len(l.items)
	switch len(args) {
	case 0:
		switch name {
		case "size":
			return int64(n), true, nil
		case "isEmpty":
			return n == 0, true, nil
		case "clear":
			l.items = nil
			l.mod++
			return "", true, nil
		}
	case 1:
		a := args[0]
		switch name {
		case "get":
			i, ok := intArg(a)
			if !ok {
				return noOverload(a)
			}
			if i < 0 || i >= n {
				return nil, true, indexOutOfBounds(i, n)
			}
			return l.items[i], true, nil
		case "add":
			l.items = append(l.items, a)
			l.mod++
			return true, true, nil
		case "addAll":
			other, ok := a.(*List)
			if !ok {
				return noOverload(a)
			}
			l.items = append(l.items, slices.Clone(other.items)...)
			l.mod++
			return len(other.items) > 0, true, nil
		case "remove":
			if i, ok := intArg(a); ok {
				if i < 0 || i >= n {
					return nil, true, indexOutOfBounds(i, n)
				}
				removed := l.items[i]
				l.items = slices.Delete(l.items, i, i+1)
				l.mod++
				return removed, true, nil
			}
			i, err := l.indexOf(a)
			if err != nil || i < 0 {
				return false, true, err
			}
			l.items = slices.Delete(l.items, i, i+1)
			l.mod++
			return true, true, nil
		case "contains":
			i, err := l.indexOf(a)
			return i >= 0, true, err
		case "indexOf":
			i, err := l.indexOf(a)
			return int64(i), true, err
		case "lastIndexOf":
			for i := n - 1; i >= 0; i-- {
				eq, err := javaEquals(a, l.items[i])
				if err != nil || eq {
					return int64(i), true, err
				}
			}
			return int64(-1), true, nil
		}
	case 2:
		a, b := args[0], args[1]
		switch name {
		case "add":
			i, ok := intArg(a)
			if !ok {
				return noOverload(a)
			}
			if i < 0 || i > n {
				return nil, true, indexOutOfBounds(i, n)
			}
			l.items = slices.Insert(l.items, i, b)
			l.mod++
			return "", true, nil
		case "set":
			i, ok := intArg(a)
			if !ok {
				return noOverload(a)
			}
			if i < 0 || i >= n {
				return nil, true, indexOutOfBounds(i, n)
			}
			prev := l.items[i]
			l.items[i] = b
			return prev, true, nil
		case "subList":
			i, ok1 := intArg(a)
			j, ok2 := intArg(b)
			if !ok1 || !ok2 {
				return noOverload(a)
			}
			switch {
			case i < 0:
				return nil, true, fmt.Errorf("java.lang.IndexOutOfBoundsException: fromIndex = %d", i)
			case j > n:
				return nil, true, fmt.Errorf("java.lang.IndexOutOfBoundsException: toIndex = %d", j)
			case i > j:
				return nil, true, fmt.Errorf("java.lang.IllegalArgumentException: fromIndex(%d) > toIndex(%d)", i, j)
			}
			return &List{items: slices.Clone(l.items[i:j])}, true, nil
		}
	}
	return objectMethod(l, name, args)
}

func (l *List) indexOf(v any) (int, error) {
	for i, e := range l.items {
		eq, err := javaEquals(v, e)
		if err != nil || eq {
			return i, err
		}
	}
	return -1, nil
}

// mapMethod implements java.util.LinkedHashMap's methods. Keys are strings;
// a key of another type is looked up by its String.valueOf.
func mapMethod(m *Map, name string, args []any) (any, bool, error) {
	switch len(args) {
	case 0:
		switch name {
		case "size":
			return int64(len(m.keys)), true, nil
		case "isEmpty":
			return len(m.keys) == 0, true, nil
		case "keySet":
			return stringList(m.keys), true, nil
		case "values":
			l := &List{items: make([]any, len(m.keys))}
			for i, k := range m.keys {
				l.items[i] = m.vals[k]
			}
			return l, true, nil
		case "entrySet":
			l := &List{items: make([]any, len(m.keys))}
			for i, k := range m.keys {
				l.items[i] = &mapEntry{m: m, key: k}
			}
			return l, true, nil
		case "clear":
			m.clear()
			return "", true, nil
		}
	case 1:
		a := args[0]
		switch name {
		case "get", "containsKey", "remove":
			k, err := javaString(a)
			if err != nil {
				return nil, true, err
			}
			switch name {
			case "get":
				v, _ := m.Get(k)
				return v, true, nil
			case "containsKey":
				_, ok := m.Get(k)
				return ok, true, nil
			}
			return m.Remove(k), true, nil
		case "containsValue":
			for _, k := range m.keys {
				eq, err := javaEquals(a, m.vals[k])
				if err != nil || eq {
					return eq, true, err
				}
			}
			return false, true, nil
		case "putAll":
			other, ok := a.(*Map)
			if !ok {
				return noOverload(a)
			}
			for _, k := range slices.Clone(other.keys) {
				m.Put(k, other.vals[k])
			}
			return "", true, nil
		}
	case 2:
		switch name {
		case "put", "getOrDefault", "putIfAbsent":
			k, err := javaString(args[0])
			if err != nil {
				return nil, true, err
			}
			v, present := m.Get(k)
			switch name {
			case "put":
				return m.Put(k, args[1]), true, nil
			case "getOrDefault":
				if present {
					return v, true, nil
				}
				return args[1], true, nil
			}
			if v == nil {
				m.Put(k, args[1])
			}
			return v, true, nil
		}
	}
	return objectMethod(m, name, args)
}

// mapEntry is a Map.Entry from entrySet(); setValue writes through to its
// map.
type mapEntry struct {
	m   *Map
	key string
}

func (e *mapEntry) value() any { return e.m.vals[e.key] }

func (e *mapEntry) Method(name string, args []any) (any, bool, error) {
	switch {
	case name == "getKey" && len(args) == 0:
		return e.key, true, nil
	case name == "getValue" && len(args) == 0:
		return e.value(), true, nil
	case name == "setValue" && len(args) == 1:
		return e.m.Put(e.key, args[0]), true, nil
	case name == "toString" && len(args) == 0:
		str, err := javaString(e)
		return str, true, err
	case name == "equals" && len(args) == 1:
		o, ok := args[0].(*mapEntry)
		if !ok {
			return false, true, nil
		}
		eq, err := javaEquals(e.value(), o.value())
		return eq && e.key == o.key, true, err
	}
	return nil, false, nil
}

// index resolves $v[i]: a List by position, counting a negative index from
// the end as Velocity 1.7 does; a Map by key; an Object through get(i).
func (s *state) index(v, idx any) (any, error) {
	switch c := v.(type) {
	case *List:
		i, ok := intArg(idx)
		if !ok {
			return nil, nil
		}
		n := len(c.items)
		if i < 0 {
			i += n
		}
		if i < 0 || i >= n {
			return nil, indexOutOfBounds(i, n)
		}
		return c.items[i], nil
	case *Map:
		k, err := javaString(idx)
		if err != nil {
			return nil, err
		}
		r, _ := c.Get(k)
		return r, nil
	case Object:
		r, _, err := c.Method("get", []any{idx})
		return normalize(r), err
	}
	return nil, nil
}

func (s *state) setIndex(v, idx, val any) error {
	switch c := v.(type) {
	case *List:
		i, ok := intArg(idx)
		if !ok {
			return nil
		}
		n := len(c.items)
		if i < 0 {
			i += n
		}
		if i < 0 || i >= n {
			return indexOutOfBounds(i, n)
		}
		c.items[i] = val
	case *Map:
		k, err := javaString(idx)
		if err != nil {
			return err
		}
		c.Put(k, val)
	case Object:
		for _, name := range []string{"set", "put"} {
			if _, ok, err := c.Method(name, []any{idx, val}); ok || err != nil {
				return err
			}
		}
	}
	return nil
}

// setProperty assigns $v.name: a Map puts the key; an Object tries
// setname(v), setName(v) and put("name", v).
func (s *state) setProperty(v any, name string, val any) error {
	switch c := v.(type) {
	case *Map:
		c.Put(name, val)
	case Object:
		calls := []struct {
			name string
			args []any
		}{
			{"set" + name, []any{val}}, {"set" + flipFirst(name), []any{val}}, {"put", []any{name, val}},
		}
		for _, call := range calls {
			if _, ok, err := c.Method(call.name, call.args); ok || err != nil {
				return err
			}
		}
	}
	return nil
}
