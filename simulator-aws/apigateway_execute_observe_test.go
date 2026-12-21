package main

import (
	"testing"

	"github.com/e6qu/sockerless-cloud/sim/gateway"
)

// api-gateway-metrics-and-dimensions: API Gateway drops an ApiName's
// non-ASCII characters, and names an API without ASCII ones by its ID.
func TestAPIGatewayMetricAPINameDropsNonASCII(t *testing.T) {
	for name, want := range map[string]string{"orders": "orders", "café-api": "caf-api", "注文": "abc123"} {
		if got := apigwMetricAPIName(APIGWRestApi{Id: "abc123", Name: name}); got != want {
			t.Errorf("%q: %q", name, got)
		}
	}
}

func TestAPIGatewayAccessLogRendersContextVariables(t *testing.T) {
	x := &apigwExecution{
		api: APIGWRestApi{Id: "abc123"}, requestID: "r-1", httpMethod: "GET", stage: "prod",
		status: 403, responseLength: 42, trace: gateway.NewTrace(),
		refusal: &gateway.Refusal{Kind: "MISSING_AUTHENTICATION_TOKEN", Message: "Missing Authentication Token"},
	}
	got := apigwRenderAccessLog(x, `$context.requestId $context.status $context.responseLength $context.error.responseType $context.error.messageString $context.integrationLatency $context.resourcePath`)
	want := `r-1 403 42 MISSING_AUTHENTICATION_TOKEN "Missing Authentication Token" - -`
	if got != want {
		t.Fatalf("%q", got)
	}
}
