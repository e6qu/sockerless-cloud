package main

import "testing"

// TestAPIGWWSEvaluate checks the route selection expressions of
// websocket-api-develop-routes against the page's own payload and results.
func TestAPIGWWSEvaluate(t *testing.T) {
	body := []byte(`{"service":"chat","action":"join","data":{"room":"room1234"},"tags":["a","b"]}`)
	for expr, want := range map[string]string{
		"$request.body.action":                               "join",
		"${request.body.action}":                             "join",
		"${request.body.service}/${request.body.action}":     "chat/join",
		"${request.body.action}-${request.body.invalidPath}": "join-",
		"action":                  "action",
		`\$default`:               "$default",
		"$request.body.data.room": "room1234",
		"${request.body.tags}":    "[a, b]",
		"${request.body.data}":    `{"room":"room1234"}`,
	} {
		got, ok := apigwWSEvaluate(expr, body, nil)
		if !ok || got != want {
			t.Errorf("apigwWSEvaluate(%q) = %q, %v; want %q", expr, got, ok, want)
		}
	}
	if _, ok := apigwWSEvaluate("$request.body.action", []byte("not json"), nil); ok {
		t.Error("an expression over a body that is not JSON evaluates")
	}
	if got, ok := apigwWSEvaluate("static", []byte("not json"), nil); !ok || got != "static" {
		t.Errorf("a static expression over a body that is not JSON = %q, %v", got, ok)
	}
	for key, matches := range map[string]bool{`/2\d\d/`: true, `/4\d\d/`: false, "200": true, "20": false} {
		if apigwWSResponseKeyMatches(key, "200") != matches {
			t.Errorf("apigwWSResponseKeyMatches(%q, 200) != %v", key, matches)
		}
	}
}
