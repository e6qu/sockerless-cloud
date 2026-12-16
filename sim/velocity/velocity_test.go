package velocity

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"
	"testing"
)

var errHost = errors.New("host failure")

// testHost is a host Object with a Getter, getters, an is-accessor, a
// get(String) fallback, a setter and a Stringer.
type testHost struct{ props map[string]any }

func (h *testHost) Get(name string) (any, bool) {
	v, ok := h.props[name]
	return v, ok
}

func (h *testHost) Method(name string, args []any) (any, bool, error) {
	switch {
	case name == "getTitle" && len(args) == 0:
		return "T", true, nil
	case name == "isReady" && len(args) == 0:
		return true, true, nil
	case name == "get" && len(args) == 1:
		if k, ok := args[0].(string); ok && strings.HasPrefix(k, "x") {
			return "any:" + k, true, nil
		}
	case name == "setLabel" && len(args) == 1:
		h.props["label"] = args[0]
		return "", true, nil
	case name == "echo" && len(args) == 1:
		return args[0], true, nil
	case name == "kind" && len(args) == 1:
		return fmt.Sprintf("%T", args[0]), true, nil
	case name == "numbers" && len(args) == 0:
		return []int{1, 2, 3}, true, nil
	case name == "goMap" && len(args) == 0:
		return map[string]any{"b": 1, "a": 2}, true, nil
	case name == "fail":
		return nil, true, errHost
	}
	return nil, false, nil
}

func (h *testHost) String() string { return "host" }

// jsonHost serves $input.path and $util.parseJson over JSON text, reading
// integers as Integer/Long and other numbers as Double, as API Gateway's
// JSON reader does.
type jsonHost struct{ body string }

func (j jsonHost) Method(name string, args []any) (any, bool, error) {
	if len(args) != 1 {
		return nil, false, nil
	}
	arg, ok := args[0].(string)
	if !ok {
		return nil, true, fmt.Errorf("%s takes a string", name)
	}
	switch name {
	case "parseJson":
		v, err := decodeJSON(arg)
		return v, true, err
	case "path":
		v, err := decodeJSON(j.body)
		if err != nil {
			return nil, true, err
		}
		if arg == "$" {
			return v, true, nil
		}
		for _, field := range strings.Split(strings.TrimPrefix(arg, "$."), ".") {
			obj, ok := v.(map[string]any)
			if !ok {
				return nil, true, nil
			}
			v = obj[field]
		}
		return v, true, nil
	}
	return nil, false, nil
}

func decodeJSON(s string) (any, error) {
	d := json.NewDecoder(strings.NewReader(s))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return nil, err
	}
	return numbers(v), nil
}

func numbers(v any) any {
	switch v := v.(type) {
	case json.Number:
		if n, err := v.Int64(); err == nil {
			return n
		}
		f, err := v.Float64()
		if err != nil {
			panic(err)
		}
		return f
	case map[string]any:
		for k, e := range v {
			v[k] = numbers(e)
		}
	case []any:
		for i, e := range v {
			v[i] = numbers(e)
		}
	}
	return v
}

func baseVars() map[string]any {
	return map[string]any{
		"a":      "x",
		"s":      "hello",
		"n":      3,
		"f":      2.5,
		"fl":     float32(1.5),
		"t":      true,
		"empty":  "",
		"my-var": "h",
		"l":      []any{1, 2},
		"sl":     []string{"a", "b"},
		"m":      map[string]any{"k": "v", "nested": map[string]any{"deep": "d"}},
		"gm":     map[string]any{"z": 1, "a": 2},
		"h":      &testHost{props: map[string]any{"color": "red"}},
		"quote":  `it\'s`,
	}
}

type tcase struct {
	name, src, want string
}

func run(t *testing.T, cases []tcase) {
	t.Helper()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tmpl, err := Parse("t.vtl", c.src)
			if err != nil {
				t.Fatalf("Parse(%q): %v", c.src, err)
			}
			var b strings.Builder
			if err := tmpl.Execute(&b, baseVars()); err != nil {
				t.Fatalf("Execute(%q): %v", c.src, err)
			}
			if got := b.String(); got != c.want {
				t.Errorf("Execute(%q)\n got %q\nwant %q", c.src, got, c.want)
			}
		})
	}
}

var referenceCases = []tcase{
	{"text", "plain text", "plain text"},
	{"variable", "[$a]", "[x]"},
	{"braced", "${a}y", "xy"},
	{"undefined renders as written", "$foo", "$foo"},
	{"quiet undefined", "$!foo|", "|"},
	{"quiet braced", "$!{foo}|", "|"},
	{"undefined braced", "${foo}", "${foo}"},
	{"map property", "$m.k", "v"},
	{"nested property", "$m.nested.deep", "d"},
	{"missing property", "$m.nope", "$m.nope"},
	{"missing property chain", "$m.nope.deeper", "$m.nope.deeper"},
	{"string method", "$s.length()", "5"},
	{"missing method", "$s.nope()", "$s.nope()"},
	{"method argument reference", "$s.substring($n)", "lo"},
	{"escaped defined", `\$a`, "$a"},
	{"escaped undefined", `\$foo`, `\$foo`},
	{"double escape", `\\$a`, `\x`},
	{"triple escape", `\\\$a`, `\$a`},
	{"dollar without name", "$5 costs $ and $.", "$5 costs $ and $."},
	{"property on string", "$a.b.", "$a.b."},
	{"hyphen in name", "$my-var", "h"},
	{"trailing hyphen joins the name", "$a-", "$a-"},
	{"index", "$l[0]$l[-1]", "12"},
	{"map index", `$m["k"]$m.nested['deep']`, "vd"},
	{"unclosed index stays text", "$l[0", "[1, 2][0"},
	{"list method", "$l.size()", "2"},
	{"object stringer", "$h", "host"},
	{"object getter", "$h.color", "red"},
	{"object getX", "$h.title", "T"},
	{"object isX", "$h.ready", "true"},
	{"object get(name)", "$h.xyz", "any:xyz"},
	{"object missing property", "$h.nothing", "$h.nothing"},
	{"object method", `$h.echo("q")`, "q"},
	{"object argument types", `$h.kind(1)$h.kind(1.5)$h.kind([1])$h.kind({})$h.kind("s")$h.kind(true)`,
		"int64float64*velocity.List*velocity.Mapstringbool"},
	{"object returns Go slice", "$h.numbers()", "[1, 2, 3]"},
	{"object returns Go map", "$h.goMap()", "{a=2, b=1}"},
	{"object setter", `#set($h.label = "lbl")$h.label`, "lbl"},
	{"object missing method", "$h.missing(1)", "$h.missing(1)"},
	{"Go map keys sort", "$gm", "{a=2, z=1}"},
	{"string slice", "$sl", "[a, b]"},
	{"float32", "$fl", "1.5"},
	{"unparsed block", "#[[$a #if(]]#", "$a #if("},
	{"line comment", "a## comment\nb", "ab"},
	{"block comment", "a#* block\n *#b", "ab"},
	{"doc comment", "a#**doc*#b", "ab"},
	{"escaped directive", `\#if(true)x\#end`, "#if(true)x#end"},
	{"double-escaped directive", `\\#if(true)x#end`, `\x`},
	{"lone hash", "#1 #fff #", "#1 #fff #"},
}

func TestReferences(t *testing.T) { run(t, referenceCases) }

var setCases = []tcase{
	{"integer", "#set($x = 1)$x", "1"},
	{"no spaces", `#set( $x="a" )$x`, "a"},
	{"space before paren", "#set ($x = 2)$x", "2"},
	{"null leaves target", `#set($x = "a")#set($x = $nope)$x`, "a"},
	{"null leaves undefined", "#set($x = $nope)$x", "$x"},
	{"map property", "#set($m.k = 2)$m.k", "2"},
	{"map new key", `#set($m.new = "n")$m`, "{k=v, nested={deep=d}, new=n}"},
	{"list index", "#set($l[0] = 9)$l", "[9, 2]"},
	{"negative list index", "#set($l[-1] = 9)$l", "[1, 9]"},
	{"interpolated", `#set($x = "v$a")$x`, "vx"},
	{"single quotes are literal", `#set($x = 'v$a')$x`, "v$a"},
	{"doubled double quote", `#set($x = "say ""hi""")$x`, `say "hi"`},
	{"doubled single quote", `#set($x = 'it''s')$x`, "it's"},
	{"interpolated undefined", `#set($x = "$foo")$x`, "$foo"},
	{"interpolated directive", `#set($x = "#if(true)yes#end")$x`, "yes"},
	{"list literal", `#set($x = [1, "two", [3]])$x`, "[1, two, [3]]"},
	{"map literal", `#set($x = {"a": 1, "b": [true]})$x`, "{a=1, b=[true]}"},
	{"empty map", "#set($x = {})$x.isEmpty()", "true"},
	{"empty list", "#set($x = [])$x.size()", "0"},
	{"reference key", `#set($k = "dyn")#set($x = {$k: 1})$x`, "{dyn=1}"},
	{"integer key", `#set($x = {1: "a"})$x.get(1)`, "a"},
	{"multi-line literal", "#set($x = {\n  \"a\": 1,\n  \"b\": 2\n})$x", "{a=1, b=2}"},
}

func TestSet(t *testing.T) { run(t, setCases) }

var arithmeticCases = []tcase{
	{"integer division truncates", "#set($x = 7 / 2)$x", "3"},
	{"negative division truncates toward zero", "#set($x = -7 / 2)$x", "-3"},
	{"remainder takes the dividend's sign", "#set($x = -7 % 3)$x", "-1"},
	{"double division", "#set($x = 7.0 / 2)$x", "3.5"},
	{"precedence", "#set($x = 1 + 2 * 3)$x", "7"},
	{"parentheses", "#set($x = (1 + 2) * 3)$x", "9"},
	{"left associative", "#set($x = 10 - 4 - 3)$x", "3"},
	{"widens past Long", "#set($x = 9223372036854775807 + 1)$x", "9223372036854775808"},
	{"widened multiplies", "#set($x = 9223372036854775807 * 2)$x", "18446744073709551614"},
	{"narrows back", "#set($x = 99999999999999999999 - 99999999999999999998)$x", "1"},
	{"division by zero is null", "#set($x = 1 / 0)$x", "$x"},
	{"double remainder by zero is null", "#set($x = 1.5 % 0)$x", "$x"},
	{"string plus number", `#set($x = "a" + 1)$x`, "a1"},
	{"number plus string", `#set($x = 1 + "a")$x`, "1a"},
	{"string plus null uses source", `#set($x = "a" + $nope)$x`, "a$nope"},
	{"list plus number is null", "#set($x = $l + 1)$x", "$x"},
	{"double sum", "#set($x = 0.1 + 0.2)$x", "0.30000000000000004"},
	{"integer times double", "#set($x = $n * $f)$x", "7.5"},
	{"whole double", "#set($x = 2 * 3.0)$x", "6.0"},
	{"exponent literal", "#set($x = 1.0E10)$x", "1.0E10"},
	{"negative literal", "#set($x = -1)$x", "-1"},
	{"subtraction", "#set($x = $n - 1)$x", "2"},
	{"hyphen joins an identifier", "#set($x = $n-1)$x", "$x"},
}

func TestArithmetic(t *testing.T) { run(t, arithmeticCases) }

var conditionCases = []tcase{
	{"numbers compare by value", "#if(1 == 1.0)y#end", "y"},
	{"mixed types compare by toString", `#if("1" == 1)y#end`, "y"},
	{"null equals null", "#if($nope == $nope2)y#end", "y"},
	{"null differs from a value", "#if($nope == 1)y#{else}n#end", "n"},
	{"relational", "#if(2 > 1 && 1 < 2 && 2 >= 2 && 2 <= 2)y#end", "y"},
	{"word operators", "#if(2 gt 1 and not false and 1 lt 2 and 1 le 1 and 1 ge 1 and 1 eq 1 and 1 ne 2)y#end", "y"},
	{"or", "#if(false or true)y#end", "y"},
	{"strings do not order", `#if("a" < "b")y#{else}n#end`, "n"},
	{"not null", "#if(!$nope)y#end", "y"},
	{"empty string is true", "#if($empty)y#end", "y"},
	{"zero is true", "#if(0)y#end", "y"},
	{"lists compare by equals", "#if($l == [1, 2])y#end", "y"},
	{"not equal", `#if($m.k != "v")y#{else}n#end`, "n"},
	{"null is false", "#if(false || $nope)y#{else}n#end", "n"},
	{"elseif", "#if($n == 1)one#elseif($n == 3)three#{else}other#end", "three"},
	{"braced", "#{if}(true)braced#{end}", "braced"},
	{"boolean variable", "#if($t)y#end", "y"},
	{"method condition", "#if($l.contains(2))y#end", "y"},
	{"interpolation compares", `#if("$a" == "x")y#end`, "y"},
	{"negated group", "#if(!($n > 5))y#end", "y"},
}

func TestConditions(t *testing.T) { run(t, conditionCases) }

var foreachCases = []tcase{
	{"range", "#foreach($i in [1..3])$i#end", "123"},
	{"descending range", "#foreach($i in [3..1])$i#end", "321"},
	{"range across zero", "#foreach($i in [-1..1])$i,#end", "-1,0,1,"},
	{"range from references", "#foreach($i in [$n..5])$i#end", "345"},
	{"foreach scope", "#foreach($i in $l)$foreach.index:$foreach.count:$foreach.hasNext:$foreach.first:$foreach.last;#end",
		"0:1:true:true:false;1:2:false:false:true;"},
	{"legacy counters", "#foreach($i in $l)$velocityCount$velocityHasNext;#end", "1true;2false;"},
	{"map values in order", `#foreach($v in {"b": 1, "a": 2})$v#end`, "12"},
	{"entry set", `#set($mm = {"b": 1, "a": 2})#foreach($e in $mm.entrySet())$e.key=$e.value;#end`, "b=1;a=2;"},
	{"break", "#foreach($i in [1..5])#if($i == 3)#break#end$i#end", "12"},
	{"parent scope", "#foreach($i in [1..2])#foreach($j in [1..2])$foreach.parent.count$foreach.count #end#end", "11 12 21 22 "},
	{"break parent", "#foreach($i in [1..3])#foreach($j in [1..3])#if($j == 2)#break($foreach.parent)#end$i$j #end#end", "11 "},
	{"loop variable restored", `#set($i = "x")#foreach($i in [1..2])$i#end$i`, "12x"},
	{"loop variable removed", "#foreach($j in [1])#end$j", "$j"},
	{"null iterates nothing", "#foreach($i in $nope)x#end", ""},
	{"string iterates nothing", "#foreach($i in $s)x#end", ""},
	{"empty list", "#foreach($i in [])x#end", ""},
	{"scope outside a loop", "$foreach.count", "$foreach.count"},
	{"set during iteration", "#foreach($i in $l)#set($l[$foreach.index] = $i * 10)#end$l", "[10, 20]"},
	{"Go map values", "#foreach($v in $m)$v;#end", "v;{deep=d};"},
	{"stop", "#foreach($i in [1..3])$i#if($i == 2)#stop#end#end after", "12"},
	{"stop at top", "a#stop b", "a"},
	{"break at top", "a#break b", "a"},
}

func TestForeach(t *testing.T) { run(t, foreachCases) }

var macroCases = []tcase{
	{"call", `#macro(greet $name)Hello $name!#end#greet("Bob")`, "Hello Bob!"},
	{"comma and space arguments", "#macro(add $x $y)#set($r = $x + $y)$r#end#add(1, 2) #add(3 4)", "3 7"},
	{"call before definition", `#greet("A")#macro(greet $n)hi $n#end`, "hi A"},
	{"recursion", "#macro(down $n)$n#if($n > 0)#set($k = $n - 1)#down($k)#end#end#down(3)", "3210"},
	{"arguments pass by name", "#macro(twice $x)$x$x#end#set($q = [])#twice($q.add(1))$q.size()", "truetrue2"},
	{"set a literal parameter", "#macro(m $p)#set($p = 5)$p#end#m(1)", "5"},
	{"set a reference parameter writes through", "#macro(m $p)#set($p = 5)#end#set($v = 1)#m($v)$v", "5"},
	{"missing argument", "#macro(m $a $b)$b#end#m(1)", "$b"},
	{"break leaves the macro", "#macro(m)a#break b#end#m()c", "ac"},
	{"unknown macro is text", "#nomacro()", "#nomacro()"},
	{"literal arguments", `#macro(m $x)[$x]#end#m([1, 2]) #m({"k": "v"}) #m(-1) #m(true) #m('s')`, "[[1, 2]] [{k=v}] [-1] [true] [s]"},
	{"braced call", "#macro(m)z#end#{m}()", "z"},
	{"name without parentheses is text", "#macro(m)z#end#m.", "#m."},
}

func TestMacros(t *testing.T) { run(t, macroCases) }

var whitespaceCases = []tcase{
	{"set line", "#set($a = 1)\nx", "x"},
	{"indented set line", "  #set($a = 1)\nx", "x"},
	{"set with trailing blanks", "\t#set($a = 1)  \nx", "x"},
	{"set after text keeps the space", "a #set($a = 1)\nx", "a x"},
	{"set after a reference", "$a #set($b = 1)\nx", "xx"},
	{"consecutive sets", "a\n#set($a = 1)\n#set($b = 2)\nb", "a\nb"},
	{"crlf", "#set($a = 1)\r\nx", "x"},
	{"if lines", "#if(true)\nyes\n#end\nafter", "yes\nafter"},
	{"indented if keeps indentation", "  #if(true)\n  yes\n  #end\nafter", "    yes\n  after"},
	{"foreach lines", "#foreach($i in [1..2])\n$i\n#end\n", "1\n2\n"},
	{"else lines", "#if(false)\nno\n#else\nyes\n#end\n", "yes\n"},
	{"elseif lines", "#if(false)\nno\n#elseif(true)\nyes\n#end\n", "yes\n"},
	{"braced end keeps the newline", "#{if}(true)\nx#{end}\ny", "x\ny"},
	{"inline if keeps the space", "#if(true) x#end", " x"},
	{"end eats trailing blanks", "#if(true)x#end  \ny", "xy"},
	{"comment line", "## c\nx", "x"},
	{"indented comment keeps the indent", "  ## c\nx", "  x"},
	{"macro lines", "#macro(m)\nbody\n#end\n#m()\n#m()\n", "body\nbody\n"},
}

func TestWhitespace(t *testing.T) { run(t, whitespaceCases) }

var stringCases = []tcase{
	{"substring", "$s.substring(1, 3)", "el"},
	{"indexOf", `$s.indexOf("l") $s.indexOf("l", 3) $s.lastIndexOf("l") $s.lastIndexOf("l", 2) $s.indexOf("z") $s.indexOf(108)`, "2 3 3 2 -1 2"},
	{"predicates", `$s.contains("ell") $s.startsWith("he") $s.endsWith("lo") $s.startsWith("l", 2)`, "true true true true"},
	{"equality", `$s.equals("hello") $s.equalsIgnoreCase("HELLO") $s.equalsIgnoreCase($nope)`, "true true false"},
	{"case", "$s.toUpperCase() $s.toUpperCase().toLowerCase()", "HELLO hello"},
	{"trim", `#set($p = "  x ")[$p.trim()]`, "[x]"},
	{"replace", `$s.replace("l", "L")`, "heLLo"},
	{"replaceAll group", `#set($d = "a-b-c")$d.replaceAll("-(\w)", "$1")`, "abc"},
	{"replaceAll groups reordered", `#set($e = "joe@example")$e.replaceAll("(\w+)@(\w+)", "$2 at $1")`, "example at joe"},
	{"replaceFirst", `#set($e = "joe@example")$e.replaceFirst("[aeiou]", "_")`, "j_e@example"},
	{"escaped dollar replacement", `$s.replaceAll("l", "\$")`, "he$$o"},
	{"unescape single quotes", `$quote.replaceAll("\\'","'")`, "it's"},
	{"no match reads no replacement", `$s.replaceAll("x", "$")`, "hello"},
	{"posix class", `$s.replaceAll("\p{Alpha}", "*") $s.matches("\p{Lower}+")`, "***** true"},
	{"quoted pattern", `$s.replaceAll("\Q.\E", "")`, "hello"},
	{"matches is whole", `$s.matches("h.*o") $s.matches("ell")`, "true false"},
	{"split drops trailing empties", `#set($c = "a,b,,c,,")$c.split(",") $c.split(",").size() $c.split(",", -1).size() $c.split(",", 2)`,
		"[a, b, , c] 4 6 [a, b,,c,,]"},
	{"split keeps inner empties", `#set($c = "boo:and:foo")$c.split("o")`, "[b, , :and:f]"},
	{"split on empty", `$s.split("")`, "[h, e, l, l, o]"},
	{"split on whitespace", `#set($w = "a b")$w.split("\s")`, "[a, b]"},
	{"misc", `$empty.isEmpty() $s.charAt(1) $s.concat("!") $s.compareTo("hellp") $s.compareTo("hell")`, "true e hello! -1 1"},
	{"utf-16 length", `#set($u = "héllo")$u.length()`, "5"},
	{"surrogate pair", `#set($u = "😀a")$u.length() $u.substring(2)`, "3 a"},
	{"toString", "$s.toString()", "hello"},
	{"empty property", "$s.empty", "false"},
}

func TestStringMethods(t *testing.T) { run(t, stringCases) }

var collectionCases = []tcase{
	{"add through set", `#set($q = [])#set($r = $q.add(1))#set($r = $q.add("two"))$q $r`, "[1, two] true"},
	{"add renders true", "#set($q = [])$q.add(3)", "true"},
	{"list queries", "#set($q = [1, 2, 3])$q.get(1) $q.size() $q.isEmpty() $q.contains(3) $q.indexOf(3) $q.lastIndexOf(9)", "2 3 false true 2 -1"},
	{"remove by index", "#set($q = [1, 2, 3])$q.remove(0) $q", "1 [2, 3]"},
	{"remove by value", `#set($q = ["a", "b"])$q.remove("a") $q`, "true [b]"},
	{"set by index", "#set($q = [1, 2])$q.set(0, 5) $q", "1 [5, 2]"},
	{"void insert renders nothing", "#set($q = [1])$q.add(0, 5)$q", "[5, 1]"},
	{"list properties", "#set($q = [1])$q.empty $q.size", "false $q.size"},
	{"subList", "#set($q = [1, 2, 3, 4])$q.subList(1, 3)", "[2, 3]"},
	{"addAll", "#set($q = [1])#set($r = $q.addAll([2, 3]))$q", "[1, 2, 3]"},
	{"clear", "#set($q = [1])$q.clear()$q", "[]"},
	{"list contains itself", "#set($q = [])#set($r = $q.add($q))$q", "[(this Collection)]"},
	{"map contains itself", `#set($q = {})#set($r = $q.put("me", $q))$q`, "{me=(this Map)}"},
	{"list toString and equals", "#set($q = [1, 2])$q.toString() $q.equals([1, 2])", "[1, 2] true"},
	{"map renders", `#set($mm = {"a": 1, "b": 2})$mm`, "{a=1, b=2}"},
	{"put of a new key renders as written", `#set($mm = {})$mm.put("a", 1)`, `$mm.put("a", 1)`},
	{"put returns the old value", `#set($mm = {"a": 1})$mm.put("a", 2)$mm.a`, "12"},
	{"quiet put", `#set($mm = {})$!mm.put("a", 1)$mm`, "{a=1}"},
	{"map queries", `#set($mm = {"a": 1, "b": 2})$mm.containsKey("a") $mm.containsKey("z") $mm.containsValue(2) $mm.size() $mm.isEmpty()`, "true false true 2 false"},
	{"map remove", `#set($mm = {"a": 1, "b": 2})#set($r = $mm.remove("a"))$r $mm`, "1 {b=2}"},
	{"getOrDefault", `#set($mm = {"a": 1})$mm.getOrDefault("z", 0) $mm.get("a")`, "0 1"},
	{"entry setValue", `#set($mm = {"a": 1})#foreach($e in $mm.entrySet())#set($r = $e.setValue(5))#end$mm`, "{a=5}"},
	{"putAll", `#set($mm = {"a": 1})$mm.putAll({"b": 2})$mm`, "{a=1, b=2}"},
	{"views", `#set($mm = {"b": 1, "a": 2})$mm.keySet() $mm.values() $mm.entrySet()`, "[b, a] [1, 2] [b=1, a=2]"},
	{"map property is a key", "#set($mm = {})$mm.empty", "$mm.empty"},
	{"numbers", "$n.toString() $f.intValue() $n.doubleValue() $n.equals(3) $n.compareTo(5) $f.longValue()", "3 2 3.0 true -1 2"},
	{"booleans", "$t.toString() $t.booleanValue() $t.equals(true)", "true true true"},
	{"double renders", "$f", "2.5"},
}

func TestCollectionsAndNumbers(t *testing.T) { run(t, collectionCases) }

func TestJavaDouble(t *testing.T) {
	for f, want := range map[float64]string{
		1:                    "1.0",
		2.5:                  "2.5",
		100:                  "100.0",
		0.1:                  "0.1",
		0.001:                "0.001",
		0.0001:               "1.0E-4",
		1.5e-5:               "1.5E-5",
		9999999:              "9999999.0",
		1e7:                  "1.0E7",
		1234567:              "1234567.0",
		1e10:                 "1.0E10",
		123456789.123:        "1.23456789123E8",
		1e21:                 "1.0E21",
		-3.25:                "-3.25",
		math.Copysign(0, -1): "-0.0",
		0:                    "0.0",
		math.Inf(1):          "Infinity",
		math.Inf(-1):         "-Infinity",
		249.99:               "249.99",
		math.MaxFloat64:      "1.7976931348623157E308",
		5e-324:               "4.9E-324",
		1e-323:               "9.9E-324",
	} {
		if got := javaDouble(f); got != want {
			t.Errorf("javaDouble(%v) = %q, want %q", f, got, want)
		}
	}
	if got := javaDouble(math.NaN()); got != "NaN" {
		t.Errorf("javaDouble(NaN) = %q", got)
	}
}

func TestAPIGatewayMappingTemplate(t *testing.T) {
	const src = `#set($inputRoot = $input.path('$'))
{
  "name": "$inputRoot.name",
  #if($inputRoot.tags.size() > 0)
  "first": "$inputRoot.tags[0]",
  #end
  "count": $inputRoot.tags.size()
}`
	tmpl, err := Parse("request.vtl", src)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		body  string
		first any
		count float64
	}{
		{`{"name": "pet", "tags": ["a", "b"]}`, "a", 2},
		{`{"name": "pet", "tags": []}`, nil, 0},
	} {
		var b strings.Builder
		if err := tmpl.Execute(&b, map[string]any{"input": jsonHost{body: c.body}}); err != nil {
			t.Fatal(err)
		}
		var got map[string]any
		if err := json.Unmarshal([]byte(b.String()), &got); err != nil {
			t.Fatalf("output is not JSON: %v\n%s", err, b.String())
		}
		if got["name"] != "pet" || got["first"] != c.first || got["count"] != c.count {
			t.Errorf("body %s rendered %v", c.body, got)
		}
	}

	var b strings.Builder
	if err := tmpl.Execute(&b, map[string]any{"input": jsonHost{body: `{"name": "pet", "tags": ["a"]}`}}); err != nil {
		t.Fatal(err)
	}
	const want = "{\n  \"name\": \"pet\",\n    \"first\": \"a\",\n    \"count\": 1\n}"
	if b.String() != want {
		t.Errorf("rendered\n%q\nwant\n%q", b.String(), want)
	}
}

func TestAPIGatewayParseJSONExample(t *testing.T) {
	const src = `#set ($errorMessageObj = $util.parseJson($input.path('$.errorMessage')))
{
   "errorMessageObjKey2ArrVal" : $errorMessageObj.key2.arr[0]
}`
	tmpl, err := Parse("response.vtl", src)
	if err != nil {
		t.Fatal(err)
	}
	host := jsonHost{body: `{"errorMessage":"{\"key1\":\"var1\",\"key2\":{\"arr\":[1,2,3]}}"}`}
	var b strings.Builder
	if err := tmpl.Execute(&b, map[string]any{"input": host, "util": host}); err != nil {
		t.Fatal(err)
	}
	const want = "{\n   \"errorMessageObjKey2ArrVal\" : 1\n}"
	if b.String() != want {
		t.Errorf("rendered %q, want %q", b.String(), want)
	}
}

func TestParseErrors(t *testing.T) {
	for _, c := range []struct {
		src       string
		line, col int
		msg       string
	}{
		{"#if($a)x", 1, 1, "no matching #end"},
		{"x\n#end", 2, 1, "no open"},
		{"line1\n  $a.b(", 2, 8, "ends early"},
		{"#set($a 1)", 1, 9, `expected '='`},
		{"#* never closed", 1, 1, "no closing *#"},
		{`#set($a = "abc)`, 1, 11, "no closing"},
		{`#include("x")`, 1, 1, "not supported"},
		{"#foreach($i [1])#end", 1, 13, "expected in"},
		{"#set($a.b() = 1)", 1, 6, "method call"},
		{"#else", 1, 1, "no open"},
		{"#if(true)#else#else#end", 1, 15, "follows #else"},
		{"#macro()#end", 1, 8, "needs a name"},
		{"#if(" + strings.Repeat("(", 2000) + ")", 1, 0, "nests deeper"},
		{"#[[ open", 1, 1, "no closing ]]#"},
		{"#if(1 2)#end", 1, 7, `expected ')'`},
	} {
		_, err := Parse("bad.vtl", c.src)
		var ve *Error
		if !errors.As(err, &ve) {
			t.Errorf("Parse(%.40q) = %v, want an *Error", c.src, err)
			continue
		}
		if ve.Template != "bad.vtl" || ve.Line != c.line || (c.col != 0 && ve.Column != c.col) || !strings.Contains(ve.Error(), c.msg) {
			t.Errorf("Parse(%.40q) = %v, want line %d col %d containing %q", c.src, err, c.line, c.col, c.msg)
		}
	}
}

func TestRuntimeErrors(t *testing.T) {
	for _, c := range []struct {
		src       string
		line, col int
		msg       string
	}{
		{"ok $h.fail()", 1, 6, "host failure"},
		{"\n\n  $l[5]", 3, 5, "IndexOutOfBoundsException: Index: 5, Size: 2"},
		{"$s.substring(9)", 1, 3, "StringIndexOutOfBoundsException"},
		{"#foreach($i in [1..200000])#end", 1, 16, "more than 100000"},
		{"#foreach($i in [1..1000])#foreach($j in [1..1000])#end#end", 1, 26, "over ranges"},
		{"#macro(inf)#inf()#end#inf()", 1, 12, "maximum macro call depth of 20"},
		{"#set($q = [1, 2])#foreach($i in $q)#set($r = $q.add(3))#end", 1, 18, "ConcurrentModificationException"},
		{`$s.replaceAll("(?=l)", "")`, 1, 3, "PatternSyntaxException"},
		{`$s.replaceAll("[a[b]]", "")`, 1, 3, "nested character classes"},
		{`$s.replaceAll("l", "$")`, 1, 3, "Illegal group reference"},
		{`$s.replaceAll("l", "$2")`, 1, 3, "No group 2"},
		{"#set($p = [])#set($q = [$p])#set($r = $p.add($q))$p", 1, 50, "StackOverflowError"},
		{"$s.contains($nope)", 1, 3, "NullPointerException"},
		{"#break($a)", 1, 1, "#break takes"},
		{`#set($x = "aaaaaaaaaaaaaaaa")#foreach($i in [1..30])#set($x = "$x$x")#end`, 1, 0, "exceeds"},
	} {
		tmpl, err := Parse("run.vtl", c.src)
		if err != nil {
			t.Errorf("Parse(%q): %v", c.src, err)
			continue
		}
		var b strings.Builder
		err = tmpl.Execute(&b, baseVars())
		var ve *Error
		if !errors.As(err, &ve) {
			t.Errorf("Execute(%q) = %v, want an *Error", c.src, err)
			continue
		}
		if ve.Template != "run.vtl" || ve.Line != c.line || (c.col != 0 && ve.Column != c.col) || !strings.Contains(ve.Error(), c.msg) {
			t.Errorf("Execute(%q) = %v, want line %d col %d containing %q", c.src, err, c.line, c.col, c.msg)
		}
		if b.Len() != 0 {
			t.Errorf("Execute(%q) wrote %q despite failing", c.src, b.String())
		}
	}
}

func TestHostErrorUnwraps(t *testing.T) {
	tmpl, err := Parse("t.vtl", "$h.fail()")
	if err != nil {
		t.Fatal(err)
	}
	err = tmpl.Execute(io.Discard, baseVars())
	if !errors.Is(err, errHost) || err.Error() != "t.vtl:1:3: host failure" {
		t.Fatalf("Execute = %v, want the host error at t.vtl:1:3", err)
	}
}

func TestTemplateIsReusable(t *testing.T) {
	tmpl, err := Parse("t.vtl", `#set($q = [])#set($r = $q.add($v))$q`)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"one", "two"} {
		var b strings.Builder
		if err := tmpl.Execute(&b, map[string]any{"v": v}); err != nil {
			t.Fatal(err)
		}
		if b.String() != "["+v+"]" {
			t.Errorf("Execute with %s = %q", v, b.String())
		}
	}
}

func TestExecuteLeavesCallerValues(t *testing.T) {
	m := map[string]any{"k": "v"}
	tmpl, err := Parse("t.vtl", `#set($m.k = "changed")$m.k`)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	if err := tmpl.Execute(&b, map[string]any{"m": m}); err != nil {
		t.Fatal(err)
	}
	if b.String() != "changed" || m["k"] != "v" {
		t.Errorf("rendered %q, caller map now %v", b.String(), m)
	}
	shared := NewMap()
	if err := tmpl.Execute(io.Discard, map[string]any{"m": shared}); err != nil {
		t.Fatal(err)
	}
	if v, _ := shared.Get("k"); v != "changed" {
		t.Errorf("a *Map the caller passes is the template's own: got %v", v)
	}
}

func allCases() []tcase {
	var all []tcase
	for _, cs := range [][]tcase{referenceCases, setCases, arithmeticCases, conditionCases, foreachCases, macroCases, whitespaceCases, stringCases, collectionCases} {
		all = append(all, cs...)
	}
	return all
}

func FuzzParseExecute(f *testing.F) {
	for _, c := range allCases() {
		f.Add(c.src)
	}
	f.Fuzz(func(t *testing.T, src string) {
		tmpl, err := Parse("fuzz.vtl", src)
		var ve *Error
		if err != nil {
			if !errors.As(err, &ve) {
				t.Fatalf("Parse returned %T %v, want an *Error", err, err)
			}
			return
		}
		if err := tmpl.Execute(io.Discard, baseVars()); err != nil && !errors.As(err, &ve) {
			t.Fatalf("Execute returned %T %v, want an *Error", err, err)
		}
	})
}
