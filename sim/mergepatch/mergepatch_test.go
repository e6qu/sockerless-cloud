package mergepatch

import (
	"encoding/json"
	"reflect"
	"testing"
)

// The examples of RFC 7396 appendix A.
func TestApplyFollowsRFC7396Examples(t *testing.T) {
	for _, tc := range []struct{ target, patch, want string }{
		{`{"a":"b"}`, `{"a":"c"}`, `{"a":"c"}`},
		{`{"a":"b"}`, `{"b":"c"}`, `{"a":"b","b":"c"}`},
		{`{"a":"b"}`, `{"a":null}`, `{}`},
		{`{"a":"b","b":"c"}`, `{"a":null}`, `{"b":"c"}`},
		{`{"a":["b"]}`, `{"a":"c"}`, `{"a":"c"}`},
		{`{"a":"c"}`, `{"a":["b"]}`, `{"a":["b"]}`},
		{`{"a":{"b":"c"}}`, `{"a":{"b":"d","c":null}}`, `{"a":{"b":"d"}}`},
		{`{"a":[{"b":"c"}]}`, `{"a":[1]}`, `{"a":[1]}`},
		{`["a","b"]`, `["c","d"]`, `["c","d"]`},
		{`{"a":"b"}`, `["c"]`, `["c"]`},
		{`{"a":"foo"}`, `null`, `null`},
		{`{"a":"foo"}`, `"bar"`, `"bar"`},
		{`{"e":null}`, `{"a":1}`, `{"a":1,"e":null}`},
		{`[1,2]`, `{"a":"b","c":null}`, `{"a":"b"}`},
		{`{}`, `{"a":{"bb":{"ccc":null}}}`, `{"a":{"bb":{}}}`},
	} {
		got, err := Apply([]byte(tc.target), []byte(tc.patch))
		if err != nil {
			t.Fatalf("Apply(%s, %s): %v", tc.target, tc.patch, err)
		}
		var gotV, wantV any
		if err := json.Unmarshal(got, &gotV); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(tc.want), &wantV); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(gotV, wantV) {
			t.Errorf("Apply(%s, %s) = %s, want %s", tc.target, tc.patch, got, tc.want)
		}
	}
}

func TestApplyRefusesAPatchThatIsNotJSON(t *testing.T) {
	if _, err := Apply([]byte(`{}`), []byte(`{"a":`)); err == nil {
		t.Fatal("a truncated patch must be refused")
	}
}

func TestIntoDecodesTheMergeBack(t *testing.T) {
	type props struct {
		Name string            `json:"name"`
		Tags map[string]string `json:"tags,omitempty"`
	}
	v := props{Name: "a", Tags: map[string]string{"x": "1", "y": "2"}}
	if err := Into(&v, []byte(`{"tags":{"x":null,"z":"3"}}`)); err != nil {
		t.Fatal(err)
	}
	want := props{Name: "a", Tags: map[string]string{"y": "2", "z": "3"}}
	if !reflect.DeepEqual(v, want) {
		t.Fatalf("Into = %+v, want %+v", v, want)
	}
}
