package main

import (
	"net/http"
	"strings"
	"testing"
)

func evalTestExpr(t *testing.T, x *apimExchange, src string) (any, error) {
	t.Helper()
	e, isExpr, err := apimCompileValue(src)
	if err != nil {
		t.Fatalf("compile %s: %v", src, err)
	}
	if !isExpr {
		t.Fatalf("%s is not an expression", src)
	}
	return e.eval(apimContextObject{x})
}

func testExchange() *apimExchange {
	original, _ := apimParseURL("https://contoso.azure-api.net/echo/users/42?a=1&b=two")
	backend, _ := apimParseURL("https://backend.example.com/v1")
	return &apimExchange{
		r:           &http.Request{RemoteAddr: "203.0.113.7:5555"},
		method:      "GET",
		original:    original,
		backendBase: backend,
		relPath:     "/users/42",
		query:       original.Query.clone(),
		params:      map[string]string{"id": "42"},
		request: apimMessage{
			Header:  http.Header{"User-Agent": {"iPhone app"}, "X-Multi": {"a", "b"}},
			Body:    []byte(`{"name":"x"}`),
			HasBody: true,
		},
		variables: map[string]any{"count": int64(3), "name": "alpha"},
	}
}

func TestApimExpressionEvaluation(t *testing.T) {
	cases := []struct {
		src  string
		want any
	}{
		{`@(1 + 2 * 3)`, int64(7)},
		{`@(7 / 2)`, int64(3)},
		{`@(7.0 / 2)`, 3.5},
		{`@("a" + 1 + true)`, "a1True"},
		{`@(context.Request.Method)`, "GET"},
		{`@(context.Request.Url.Host)`, "backend.example.com"},
		{`@(context.Request.Url.Path)`, "/v1/users/42"},
		{`@(context.Request.Url.QueryString)`, "?a=1&b=two"},
		{`@(context.Request.OriginalUrl.Host)`, "contoso.azure-api.net"},
		{`@(context.Request.Url.Query.GetValueOrDefault("b", "none"))`, "two"},
		{`@(context.Request.Url.Query.GetValueOrDefault("zz", "none"))`, "none"},
		{`@(context.Request.Headers.GetValueOrDefault("User-Agent","").Contains("iPhone"))`, true},
		{`@(context.Request.Headers.GetValueOrDefault("X-Multi", ""))`, "a,b"},
		{`@(context.Request.Headers["X-Multi"].Length)`, int64(2)},
		{`@(context.Request.MatchedParameters["id"])`, "42"},
		{`@(context.Request.IpAddress)`, "203.0.113.7"},
		{`@(context.Variables.GetValueOrDefault<int>("count") + 1)`, int64(4)},
		{`@(context.Variables.GetValueOrDefault<string>("missing", "dflt"))`, "dflt"},
		{`@((string)context.Variables["name"])`, "alpha"},
		{`@(context.Variables.ContainsKey("name") ? "yes" : "no")`, "yes"},
		{`@(context.Product?.Name ?? "no product")`, "no product"},
		{`@($"id={context.Request.MatchedParameters["id"]};n={1+1}")`, "id=42;n=2"},
		{`@(String.Join("-", "a", "b", "c"))`, "a-b-c"},
		{`@(string.Format("{0}/{1}", "x", 5))`, "x/5"},
		{`@("Hello World".Split(' ')[1].ToUpper())`, "WORLD"},
		{`@("abc".Substring(1, 1))`, "b"},
		{`@(Convert.ToBase64String(Encoding.UTF8.GetBytes("hi")))`, "aGk="},
		{`@(System.Text.Encoding.UTF8.GetString(Convert.FromBase64String("aGk=")))`, "hi"},
		{`@(int.Parse("12") > 10 && !false)`, true},
		{`@("X".Equals("x", StringComparison.OrdinalIgnoreCase))`, true},
		{`@(context.Variables["count"] is int)`, true},
		{`@{ var total = 0; foreach (var s in "1,2,3".Split(',')) { total += int.Parse(s); } return total; }`, int64(6)},
		{`@{ string v; if (context.Request.Headers.TryGetValue("User-Agent", out var ua)) { v = ua[0]; } else { v = "none"; } return v; }`, "iPhone app"},
		{`@{ int n; return int.TryParse("x", out n) ? n : -1; }`, int64(-1)},
		{`@(context.Request.Body.As<string>(preserveContent: true))`, `{"name":"x"}`},
	}
	for _, c := range cases {
		got, err := evalTestExpr(t, testExchange(), c.src)
		if err != nil {
			t.Errorf("%s: %v", c.src, err)
			continue
		}
		if !csEquals(got, c.want) || csTypeOf(got) != csTypeOf(c.want) {
			t.Errorf("%s = %#v (%s), want %#v", c.src, got, csTypeOf(got), c.want)
		}
	}
}

func TestApimExpressionBodyConsumed(t *testing.T) {
	x := testExchange()
	if _, err := evalTestExpr(t, x, `@(context.Request.Body.As<string>())`); err != nil {
		t.Fatal(err)
	}
	got, err := evalTestExpr(t, x, `@(context.Request.Body.As<string>())`)
	if err != nil {
		t.Fatal(err)
	}
	if got != "" {
		t.Fatalf("a body read without preserveContent stays readable: %q", got)
	}
}

func TestApimExpressionRuntimeErrors(t *testing.T) {
	cases := map[string]string{
		`@(context.Variables["nope"])`:                           "KeyNotFoundException",
		`@(context.Variables.GetValueOrDefault<int>("name"))`:    "InvalidCastException",
		`@(context.Product.Name)`:                                "NullReferenceException",
		`@(1 / (context.Variables.GetValueOrDefault<int>("x")))`: "DivideByZeroException",
	}
	for src, want := range cases {
		_, err := evalTestExpr(t, testExchange(), src)
		exc, ok := err.(*csException)
		if !ok || exc.typ != want {
			t.Errorf("%s: got %v, want %s", src, err, want)
		}
	}
}

func TestApimExpressionCompileRefusals(t *testing.T) {
	for _, src := range []string{
		`@(new JObject())`,
		`@(context.Request.Body.As<JObject>())`,
		`@(x => x)`,
		`@(unknownName)`,
		`@((IResponse)context.Variables["r"])`,
		`@{ var a = 1; }`,
		`@{ while (true) { } return 1; }`,
		`@(1 +)`,
	} {
		if _, _, err := apimCompileValue(src); err == nil {
			t.Errorf("%s compiled", src)
		}
	}
}

func TestApimPolicyRawXMLRoundTrip(t *testing.T) {
	raw := `<policies>
  <inbound>
    <base />
    <set-header name="X-Agent" exists-action="override">
      <value>@(context.Request.Headers.GetValueOrDefault("User-Agent", "") + "<&>")</value>
    </set-header>
    <rewrite-uri template="/v2/{id}?City=city&State=state" />
    <choose>
      <when condition="@(context.Variables.GetValueOrDefault<int>("n") > 1 && true)">
        <set-variable name="v" value='@("it's")' />
      </when>
    </choose>
  </inbound>
</policies>`
	doc, err := apimPolicyToXML(raw)
	if err != nil {
		t.Fatal(err)
	}
	root, err := parseApimPolicyXML(doc)
	if err != nil {
		t.Fatalf("%v\n%s", err, doc)
	}
	header := root.Children[0].Children[1]
	if got := header.Children[0].Text; got != `@(context.Request.Headers.GetValueOrDefault("User-Agent", "") + "<&>")` {
		t.Fatalf("value text %q", got)
	}
	when := root.Children[0].Children[3].Children[0]
	if got, _ := when.attr("condition"); got != `@(context.Variables.GetValueOrDefault<int>("n") > 1 && true)` {
		t.Fatalf("condition %q", got)
	}
	if got, _ := root.Children[0].Children[2].attr("template"); got != "/v2/{id}?City=city&State=state" {
		t.Fatalf("template %q", got)
	}
	back := apimPolicyToRaw(doc)
	if !strings.Contains(back, `@(context.Variables.GetValueOrDefault<int>("n") > 1 && true)`) || !strings.Contains(back, `+ "<&>")`) {
		t.Fatalf("rawxml rendering lost its expressions:\n%s", back)
	}
}
