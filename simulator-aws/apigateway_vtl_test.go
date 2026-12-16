package main

import (
	"net/http"
	"net/url"
	"testing"
)

func TestAPIGatewayMappingTemplateVariables(t *testing.T) {
	x := &apigwExecution{
		api:        APIGWRestApi{Id: "a1b2c3d4e5"},
		stage:      "prod",
		stageVars:  map[string]string{"color": "blue"},
		httpMethod: http.MethodPost,
		pathParams: map[string]string{"id": "7"},
		query:      url.Values{"q": {"one", "two"}},
		header:     http.Header{"X-Trace": {"t-1"}},
	}
	body := []byte(`{"b": {"z": 1, "a": [1.50, "x"]}, "n": 12345678901, "s": "it's"}`)
	cases := []struct{ name, template, want string }{
		{"json keeps member order and number text", `$input.json('$.b')`, `{"z":1,"a":[1.50,"x"]}`},
		{"json of a missing member is empty", `[$input.json('$.nope')]`, `[]`},
		{"an indefinite path selects a list", `$input.json('$..a[0]')`, `[1.50]`},
		{"path yields template values", `#set($b = $input.path('$.b'))$b.a.size() $b.z $input.path('$.n')`, `2 1 12345678901`},
		{"params look in path, then query, then headers", `$input.params('id') $input.params('q') $input.params('X-Trace') [$input.params('none')]`, `7 two t-1 []`},
		{"params map", `$input.params().path.id $input.params().querystring.q`, `7 two`},
		{"body", `$input.body`, string(body)},
		{"escapeJavaScript", `$util.escapeJavaScript($input.path('$.s')) $util.escapeJavaScript("a/b é")`, "it\\'s a\\/b \\u00E9"},
		{"urlEncode as Java's URLEncoder", `$util.urlEncode("a b&c*~")`, `a+b%26c*%7E`},
		{"urlDecode", `$util.urlDecode("a+b%26c")`, `a b&c`},
		{"base64", `$util.base64Encode("hi") $util.base64Decode("aGk=")`, `aGk= hi`},
		{"parseJson", `#set($o = $util.parseJson('{"k":[3]}'))$o.k[0]`, `3`},
		{"context and stage variables", `$context.stage $context.apiId $context.httpMethod $stageVariables.color`, `prod a1b2c3d4e5 POST blue`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, _, err := apigwRender(x, tc.template, body)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestAPIGatewayMappingTemplateOverrides(t *testing.T) {
	x := &apigwExecution{header: http.Header{}, query: url.Values{}}
	out, overrides, err := apigwRenderRequestTemplate(x,
		`#set($context.requestOverride.header.X-A = "1")#set($context.requestOverride.querystring.q = "v")#set($context.requestOverride.path.p = "w")ok`, nil)
	if err != nil {
		t.Fatal(err)
	}
	if out != "ok" || overrides.header["X-A"] != "1" || overrides.query["q"] != "v" || overrides.path["p"] != "w" {
		t.Fatalf("got %q %+v", out, overrides)
	}
	var response apigwOverrides
	if _, err := apigwRenderResponseTemplate(x, `#set($context.responseOverride.status = 418)#set($context.responseOverride.header.X-B = "2")`, nil, &response); err != nil {
		t.Fatal(err)
	}
	if response.status != 418 || response.header["X-B"] != "2" {
		t.Fatalf("got %+v", response)
	}
}

func TestAPIGatewayBodyJSONPath(t *testing.T) {
	body := []byte(`{"item": "widget", "dims": {"w": 2}}`)
	for path, want := range map[string]string{"$.item": "widget", "$.dims": `{"w":2}`, "$.dims.w": "2"} {
		if got, ok := apigwBodyJSONPath(body, path); !ok || got != want {
			t.Errorf("%s: got %q %v, want %q", path, got, ok, want)
		}
	}
	if _, ok := apigwBodyJSONPath(body, "$.missing"); ok {
		t.Error("a missing member selects nothing")
	}
	if _, ok := apigwBodyJSONPath([]byte("not json"), "$.a"); ok {
		t.Error("a payload that is not JSON selects nothing")
	}
}
