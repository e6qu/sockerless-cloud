package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func apigwErrorOf(t *testing.T, rec *httptest.ResponseRecorder) (string, string) {
	t.Helper()
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("error body %q: %v", rec.Body.String(), err)
	}
	return rec.Header().Get("X-Amzn-Errortype"), body["Message"]
}

// The SDKs and the AWS CLI serialize a string map from typed input, so only a
// hand-written body can carry a scalar where API Gateway expects a string.
func TestAPIGatewayReadJSONAnswersScalarsAsSerializationExceptions(t *testing.T) {
	cases := []struct {
		body, code, message string
	}{
		{`{"variables":{"k":true}}`, "SerializationException", "class java.lang.Boolean can not be converted to an String"},
		{`{"variables":{"k":12}}`, "SerializationException", "class com.amazon.coral.value.json.numbers.TruncatingBigNumber can not be converted to an String"},
		{`{"variables":`, "BadRequestException", ""},
	}
	for _, c := range cases {
		rec := httptest.NewRecorder()
		var req struct {
			Variables map[string]string `json:"variables"`
		}
		if apigwReadJSON(rec, httptest.NewRequest(http.MethodPost, "/restapis/a/stages", strings.NewReader(c.body)), &req) {
			t.Fatalf("%s: decoded", c.body)
		}
		code, message := apigwErrorOf(t, rec)
		if rec.Code != http.StatusBadRequest || code != c.code || !strings.Contains(message, c.message) {
			t.Fatalf("%s: %d %s %q", c.body, rec.Code, code, message)
		}
	}
}

func TestAPIGatewayValidatedReportsEveryViolationBeforeTheHandler(t *testing.T) {
	reached := false
	mux := http.NewServeMux()
	mux.HandleFunc("PATCH /restapis/{restapi_id}/gatewayresponses/{responseType}",
		apigwValidated("UpdateGatewayResponse", func(http.ResponseWriter, *http.Request) { reached = true }))

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPatch, "/restapis/a/gatewayresponses/NOPE",
		strings.NewReader(`{"patchOperations":[{"op":"replace","path":"/statusCode","value":"404"},{"op":"bogus","path":"/x"}]}`)))
	code, message := apigwErrorOf(t, rec)
	want := "2 validation errors detected: Value 'bogus' at 'updateGatewayResponseInput.patchOperations.2.member.op' failed to satisfy constraint: " +
		"Member must satisfy enum value set: [add, remove, move, test, replace, copy]; Value 'NOPE' at 'responseType' failed to satisfy constraint: Member must satisfy enum value set: ["
	if reached || rec.Code != http.StatusBadRequest || code != "ValidationException" || !strings.HasPrefix(message, want) {
		t.Fatalf("reached=%v %d %s %q", reached, rec.Code, code, message)
	}

	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPatch, "/restapis/a/gatewayresponses/DEFAULT_4XX",
		strings.NewReader(`{"patchOperations":[{"op":"replace","path":"/statusCode","value":"404"}]}`)))
	if !reached {
		t.Fatalf("valid input did not reach the handler: %d %s", rec.Code, rec.Body.String())
	}
}
