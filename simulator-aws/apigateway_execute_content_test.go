package main

import (
	"net/http"
	"testing"

	"github.com/e6qu/sockerless-cloud/sim/gateway"
)

// The rows of api-gateway-payload-encodings-workflow's response table, with
// binaryMediaTypes set to image/png.
func TestAPIGatewayResponseConversionFollowsTheWorkflowTable(t *testing.T) {
	const text, encoded = "aGk=", "aGk="
	cases := []struct {
		payloadBinary   bool
		accept, handled string
		wantBody        string
		wantBinary      bool
	}{
		{false, "application/json", "", text, false},
		{false, "application/json", "CONVERT_TO_BINARY", "hi", true},
		{false, "application/json", "CONVERT_TO_TEXT", text, false},
		{false, "image/png", "", "hi", true},
		{false, "image/png", "CONVERT_TO_BINARY", "hi", true},
		{false, "image/png", "CONVERT_TO_TEXT", text, false},
		{true, "application/json", "", encoded, false},
		{true, "application/json", "CONVERT_TO_BINARY", "hi", true},
		{true, "application/json", "CONVERT_TO_TEXT", encoded, false},
		{true, "image/png, application/json", "", "hi", true},
		{true, "image/png", "CONVERT_TO_BINARY", "hi", true},
		{true, "image/png", "CONVERT_TO_TEXT", encoded, false},
	}
	for _, c := range cases {
		x := &apigwExecution{api: APIGWRestApi{BinaryMediaTypes: []string{"image/png"}}, header: http.Header{"Accept": {c.accept}}}
		payload := []byte(text)
		if c.payloadBinary {
			payload = []byte("hi")
		}
		out, binary, err := apigwConvertPayload(x, payload, c.payloadBinary, apigwResponseTarget(x, c.handled))
		if err != nil || string(out) != c.wantBody || binary != c.wantBinary {
			t.Errorf("%+v: %q %v %v", c, out, binary, err)
		}
	}
}

func TestAPIGatewayConvertToBinaryRefusesTextThatIsNotBase64(t *testing.T) {
	x := &apigwExecution{trace: gateway.NewTrace()}
	if _, _, err := apigwConvertPayload(x, []byte("not base64!"), false, "CONVERT_TO_BINARY"); err == nil {
		t.Fatal("decoded")
	}
}
