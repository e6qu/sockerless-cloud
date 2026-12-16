package jsonpath

import (
	"encoding/json"
	"reflect"
	"testing"
)

// The store document Goessner's article queries.
const store = `{"store":{"book":[
 {"category":"reference","author":"Nigel Rees","title":"Sayings of the Century","price":8.95},
 {"category":"fiction","author":"Evelyn Waugh","title":"Sword of Honour","price":12.99},
 {"category":"fiction","author":"Herman Melville","title":"Moby Dick","isbn":"0-553-21311-3","price":8.99},
 {"category":"fiction","author":"J. R. R. Tolkien","title":"The Lord of the Rings","isbn":"0-395-19395-8","price":22.99}],
 "bicycle":{"color":"red","price":19.95}}}`

func decode(t *testing.T, doc string) any {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(doc), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestGoessnersExamples(t *testing.T) {
	root := decode(t, store)
	for _, c := range []struct {
		path     string
		want     string
		definite bool
	}{
		{"$.store.book[*].author", `["Nigel Rees","Evelyn Waugh","Herman Melville","J. R. R. Tolkien"]`, false},
		{"$..author", `["Nigel Rees","Evelyn Waugh","Herman Melville","J. R. R. Tolkien"]`, false},
		{"$.store.bicycle.color", `["red"]`, true},
		{"$['store']['bicycle']['price']", `[19.95]`, true},
		{"$..book[2].title", `["Moby Dick"]`, false},
		{"$.store.book[-1].title", `["The Lord of the Rings"]`, true},
		{"$.store.book[0,1].title", `["Sayings of the Century","Sword of Honour"]`, false},
		{"$.store.book[:2].price", `[8.95,12.99]`, false},
		{"$.store.book[1:3].price", `[12.99,8.99]`, false},
		{"$.store.book[::-2].price", `[22.99,12.99]`, false},
		{"$..book[?(@.isbn)].title", `["Moby Dick","The Lord of the Rings"]`, false},
		{"$..book[?(@.price < 10)].title", `["Sayings of the Century","Moby Dick"]`, false},
		{"$.store.book[?(@.category == 'reference')].author", `["Nigel Rees"]`, false},
		{"$.store.missing", `[]`, true},
		{"$.store.book[9]", `[]`, true},
	} {
		p, err := Compile(c.path)
		if err != nil {
			t.Errorf("%s: %v", c.path, err)
			continue
		}
		got := p.Find(root)
		if got == nil {
			got = []any{}
		}
		if want := decode(t, c.want); !reflect.DeepEqual(got, want) {
			t.Errorf("%s found %v, want %v", c.path, got, want)
		}
		if p.Definite() != c.definite {
			t.Errorf("%s: Definite() = %v, want %v", c.path, p.Definite(), c.definite)
		}
	}
}

func TestRootSelectsTheWholeDocument(t *testing.T) {
	p, err := Compile("$")
	if err != nil {
		t.Fatal(err)
	}
	root := decode(t, `{"a":1}`)
	if got := p.Find(root); len(got) != 1 || !reflect.DeepEqual(got[0], root) || !p.Definite() {
		t.Fatalf("$ found %v", got)
	}
}

type ordered struct {
	keys   []string
	values map[string]any
}

func (o ordered) Keys() []string             { return o.keys }
func (o ordered) Get(key string) (any, bool) { v, ok := o.values[key]; return v, ok }

func TestAnObjectKeepsItsMembersOrder(t *testing.T) {
	root := ordered{keys: []string{"z", "a"}, values: map[string]any{"z": 1.0, "a": 2.0}}
	p, _ := Compile("$.*")
	if got := p.Find(root); !reflect.DeepEqual(got, []any{1.0, 2.0}) {
		t.Fatalf("$.* found %v, want the document's order", got)
	}
}

func TestCompileRefusesMalformedPaths(t *testing.T) {
	for _, bad := range []string{"store", "$.", "$[", "$['a'", "$[1:2:0]", "$[x]", "$[?(a)]", "$..", "$.a b"} {
		if _, err := Compile(bad); err == nil {
			t.Errorf("Compile(%q) succeeded", bad)
		}
	}
}

func FuzzCompileFind(f *testing.F) {
	for _, seed := range []string{"$", "$.a.b", "$..x[0]", "$[?(@.p > 1)]", "$['a','b']", "$[::-1]"} {
		f.Add(seed)
	}
	root := map[string]any{"a": []any{1.0, map[string]any{"b": "x"}}, "p": 2.0}
	f.Fuzz(func(t *testing.T, expr string) {
		if p, err := Compile(expr); err == nil {
			p.Find(root)
		}
	})
}
