package velocity

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// maxOutput bounds any string a template builds, its rendered output
// included, so a template that doubles a string in a loop fails instead of
// exhausting memory.
const maxOutput = 64 << 20

var errOutputTooLarge = fmt.Errorf("template output exceeds %d bytes", maxOutput)

// Map is Velocity's LinkedHashMap: string keys in insertion order. The zero
// Map is empty and ready to use.
type Map struct {
	keys []string
	vals map[string]any
	// mod counts structural changes, as Java's modCount does, so an
	// iteration fails when its map changes under it.
	mod int
}

func NewMap() *Map { return &Map{vals: map[string]any{}} }

func (m *Map) Get(key string) (any, bool) {
	v, ok := m.vals[key]
	return v, ok
}

// Put stores v under key and returns the value it replaced.
func (m *Map) Put(key string, v any) any {
	if m.vals == nil {
		m.vals = map[string]any{}
	}
	prev, ok := m.vals[key]
	if !ok {
		m.keys = append(m.keys, key)
		m.mod++
	}
	m.vals[key] = normalize(v)
	return prev
}

// Remove deletes key and returns the value it held.
func (m *Map) Remove(key string) any {
	prev, ok := m.vals[key]
	if !ok {
		return nil
	}
	delete(m.vals, key)
	i := slices.Index(m.keys, key)
	m.keys = slices.Delete(m.keys, i, i+1)
	m.mod++
	return prev
}

// Keys returns the keys in insertion order.
func (m *Map) Keys() []string { return slices.Clone(m.keys) }

func (m *Map) Len() int { return len(m.keys) }

func (m *Map) clear() {
	m.keys, m.vals = nil, nil
	m.mod++
}

// List is Velocity's ArrayList.
type List struct {
	items []any
	mod   int
	// fromRange marks a list a [a..b] range built; iterations over such
	// lists count against maxRangeIterations.
	fromRange bool
}

func NewList(items ...any) *List {
	l := &List{items: make([]any, len(items))}
	for i, v := range items {
		l.items[i] = normalize(v)
	}
	return l
}

func (l *List) Len() int { return len(l.items) }

func (l *List) At(i int) any { return l.items[i] }

func (l *List) Append(v any) {
	l.items = append(l.items, normalize(v))
	l.mod++
}

func normalize(v any) any {
	var n normalizer
	return n.value(v)
}

type seenKey struct {
	ptr uintptr
	n   int
	t   reflect.Type
}

// normalizer converts Go values into the template's value model,
// converting each Go map or slice once so shared and cyclic structure
// survives.
type normalizer struct{ seen map[seenKey]any }

func (n *normalizer) value(v any) any {
	switch v := v.(type) {
	case nil, bool, string, int64, float64, *big.Int, *Map, *List, Object:
		return v
	case int:
		return int64(v)
	case int32:
		return int64(v)
	case float32:
		return float64(v)
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Bool:
		return rv.Bool()
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return rv.Int()
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		if u := rv.Uint(); u <= math.MaxInt64 {
			return int64(u)
		}
		return new(big.Int).SetUint64(rv.Uint())
	case reflect.Float32, reflect.Float64:
		return rv.Float()
	case reflect.String:
		return rv.String()
	case reflect.Pointer, reflect.Interface:
		if rv.IsNil() {
			return nil
		}
	case reflect.Map:
		key := seenKey{rv.Pointer(), 0, rv.Type()}
		if c, ok := n.seen[key]; ok {
			return c
		}
		m := &Map{vals: make(map[string]any, rv.Len())}
		n.remember(key, m)
		type kv struct {
			k string
			v reflect.Value
		}
		entries := make([]kv, 0, rv.Len())
		for it := rv.MapRange(); it.Next(); {
			k := it.Key()
			ks := fmt.Sprint(k.Interface())
			if k.Kind() == reflect.String {
				ks = k.String()
			}
			entries = append(entries, kv{ks, it.Value()})
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].k < entries[j].k })
		for _, e := range entries {
			if _, dup := m.vals[e.k]; !dup {
				m.keys = append(m.keys, e.k)
			}
			m.vals[e.k] = n.value(e.v.Interface())
		}
		return m
	case reflect.Slice, reflect.Array:
		var key seenKey
		if rv.Kind() == reflect.Slice {
			key = seenKey{rv.Pointer(), rv.Len(), rv.Type()}
			if c, ok := n.seen[key]; ok {
				return c
			}
		}
		l := &List{items: make([]any, 0, rv.Len())}
		if rv.Kind() == reflect.Slice {
			n.remember(key, l)
		}
		for i := range rv.Len() {
			l.items = append(l.items, n.value(rv.Index(i).Interface()))
		}
		return l
	}
	return v
}

func (n *normalizer) remember(k seenKey, v any) {
	if n.seen == nil {
		n.seen = map[seenKey]any{}
	}
	n.seen[k] = v
}

var errCyclic = errors.New("java.lang.StackOverflowError: a collection contains itself through another collection")

// javaString renders v as Java's String.valueOf does: null as "null",
// collections as AbstractCollection and AbstractMap format them.
func javaString(v any) (string, error) {
	switch v := v.(type) {
	case nil:
		return "null", nil
	case string:
		return v, nil
	case int64:
		return strconv.FormatInt(v, 10), nil
	}
	var s stringifier
	if err := s.write(v); err != nil {
		return "", err
	}
	return s.b.String(), nil
}

type stringifier struct {
	b      strings.Builder
	active []any
}

func (s *stringifier) write(v any) error {
	switch v := v.(type) {
	case nil:
		s.b.WriteString("null")
	case string:
		s.b.WriteString(v)
	case bool:
		s.b.WriteString(strconv.FormatBool(v))
	case int64:
		s.b.WriteString(strconv.FormatInt(v, 10))
	case float64:
		s.b.WriteString(javaDouble(v))
	case *big.Int:
		s.b.WriteString(v.String())
	case *List:
		if slices.Contains(s.active, any(v)) {
			return errCyclic
		}
		s.active = append(s.active, v)
		s.b.WriteByte('[')
		for i, e := range v.items {
			if i > 0 {
				s.b.WriteString(", ")
			}
			if e == any(v) {
				s.b.WriteString("(this Collection)")
			} else if err := s.write(e); err != nil {
				return err
			}
			if s.b.Len() > maxOutput {
				return errOutputTooLarge
			}
		}
		s.b.WriteByte(']')
		s.active = s.active[:len(s.active)-1]
	case *Map:
		if slices.Contains(s.active, any(v)) {
			return errCyclic
		}
		s.active = append(s.active, v)
		s.b.WriteByte('{')
		for i, k := range v.keys {
			if i > 0 {
				s.b.WriteString(", ")
			}
			s.b.WriteString(k)
			s.b.WriteByte('=')
			if e := v.vals[k]; e == any(v) {
				s.b.WriteString("(this Map)")
			} else if err := s.write(e); err != nil {
				return err
			}
			if s.b.Len() > maxOutput {
				return errOutputTooLarge
			}
		}
		s.b.WriteByte('}')
		s.active = s.active[:len(s.active)-1]
	case *mapEntry:
		s.b.WriteString(v.key)
		s.b.WriteByte('=')
		return s.write(v.value())
	case fmt.Stringer:
		s.b.WriteString(v.String())
	default:
		fmt.Fprint(&s.b, v)
	}
	if s.b.Len() > maxOutput {
		return errOutputTooLarge
	}
	return nil
}

// javaDouble formats f as Java's Double.toString does: plain decimal with
// at least one fractional digit for magnitudes in [1e-3, 1e7), computerized
// scientific notation such as 1.0E10 otherwise.
func javaDouble(f float64) string {
	switch {
	case math.IsNaN(f):
		return "NaN"
	case math.IsInf(f, 1):
		return "Infinity"
	case math.IsInf(f, -1):
		return "-Infinity"
	case f == 0:
		if math.Signbit(f) {
			return "-0.0"
		}
		return "0.0"
	}
	sign := ""
	if f < 0 {
		sign, f = "-", -f
	}
	sci := strconv.FormatFloat(f, 'e', -1, 64)
	mant, expPart, _ := strings.Cut(sci, "e")
	digits := strings.Replace(mant, ".", "", 1)
	exp, err := strconv.Atoi(expPart)
	if err != nil {
		panic(fmt.Sprintf("velocity: strconv produced exponent %q", expPart))
	}
	if f >= 1e-3 && f < 1e7 {
		if exp < 0 {
			return sign + "0." + strings.Repeat("0", -exp-1) + digits
		}
		if len(digits) <= exp+1 {
			return sign + digits + strings.Repeat("0", exp+1-len(digits)) + ".0"
		}
		return sign + digits[:exp+1] + "." + digits[exp+1:]
	}
	if len(digits) == 1 {
		// Java prints two significant digits here and picks the pair
		// nearest the exact value, so 4.9E-324 rather than 5.0E-324.
		mant, expPart, _ = strings.Cut(strconv.FormatFloat(f, 'e', 1, 64), "e")
		if exp, err = strconv.Atoi(expPart); err != nil {
			panic(fmt.Sprintf("velocity: strconv produced exponent %q", expPart))
		}
		return sign + mant + "E" + strconv.Itoa(exp)
	}
	return sign + digits[:1] + "." + digits[1:] + "E" + strconv.Itoa(exp)
}

// maxEqualsDepth stands in for the JVM stack an equals() over a cyclic
// collection overflows.
const maxEqualsDepth = 10000

// javaEquals is Java's a.equals(b) for template values.
func javaEquals(a, b any) (bool, error) { return equalsDepth(a, b, 0) }

func equalsDepth(a, b any, depth int) (bool, error) {
	if depth > maxEqualsDepth {
		return false, errCyclic
	}
	switch a := a.(type) {
	case nil:
		return b == nil, nil
	case string, bool, int64:
		return a == b, nil
	case float64:
		bf, ok := b.(float64)
		return ok && math.Float64bits(a) == math.Float64bits(bf), nil
	case *big.Int:
		bb, ok := b.(*big.Int)
		return ok && a.Cmp(bb) == 0, nil
	case *List:
		bl, ok := b.(*List)
		if !ok || len(a.items) != len(bl.items) {
			return false, nil
		}
		if a == bl {
			return true, nil
		}
		for i := range a.items {
			if eq, err := equalsDepth(a.items[i], bl.items[i], depth+1); !eq || err != nil {
				return false, err
			}
		}
		return true, nil
	case *Map:
		bm, ok := b.(*Map)
		if !ok || len(a.keys) != len(bm.keys) {
			return false, nil
		}
		if a == bm {
			return true, nil
		}
		for _, k := range a.keys {
			bv, ok := bm.vals[k]
			if !ok {
				return false, nil
			}
			if eq, err := equalsDepth(a.vals[k], bv, depth+1); !eq || err != nil {
				return false, err
			}
		}
		return true, nil
	case Object:
		r, ok, err := a.Method("equals", []any{b})
		if err != nil || ok {
			eq, _ := r.(bool)
			return eq, err
		}
	}
	return identical(a, b), nil
}

func identical(a, b any) bool {
	ta := reflect.TypeOf(a)
	return ta == reflect.TypeOf(b) && ta.Comparable() && a == b
}

func isNumber(v any) bool {
	switch v.(type) {
	case int64, float64, *big.Int:
		return true
	}
	return false
}

func truthy(v any) bool {
	switch v := v.(type) {
	case nil:
		return false
	case bool:
		return v
	}
	return true
}
