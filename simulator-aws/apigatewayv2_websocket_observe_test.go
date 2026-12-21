package main

import (
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/e6qu/sockerless-cloud/sim/gateway"
)

// TestAPIGWWSContextValue reads the websocket-api-logging $context
// variables of a refused message and of a $connect event whose
// integration failed.
func TestAPIGWWSContextValue(t *testing.T) {
	at := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	c := &apigwWSConnection{
		id: "conn-1", deployed: apigwv2DeployedApi{Api: APIGWv2Api{ApiId: "a1b2c3"}}, stage: APIGWv2Stage{StageName: "live"},
		domainName: "a1b2c3.execute-api.us-east-1.amazonaws.com", sourceIP: "10.0.0.7", userAgent: "client/1", connectedAt: at,
		principalID: "alice", authorizer: map[string]any{"tier": "gold", "n": float64(3)},
	}
	refused := &apigwWSEvent{conn: c, route: APIGWv2Route{RouteKey: "nowhere"}, eventType: "MESSAGE", messageID: "m-1", requestID: "r-1", requestTime: at}
	refused.refuse(&gateway.Refusal{Status: http.StatusForbidden, Message: "Forbidden"})
	for name, want := range map[string]string{
		"apiId": "a1b2c3", "connectionId": "conn-1", "connectedAt": "1772600767000", "eventType": "MESSAGE",
		"messageId": "m-1", "requestId": "r-1", "extendedRequestId": "r-1", "routeKey": "nowhere", "stage": "live",
		"status": "403", "error.message": "Forbidden", "error.messageString": `"Forbidden"`,
		"requestTime": "04/Mar/2026:05:06:07 +0000", "requestTimeEpoch": "1772600767000",
		"identity.sourceIp": "10.0.0.7", "identity.userAgent": "client/1",
		"authorizer.principalId": "alice", "authorizer.tier": "gold", "authorizer.n": "3",
		"domainName": "a1b2c3.execute-api.us-east-1.amazonaws.com",
	} {
		if got, ok := apigwWSContextValue(refused, name); !ok || got != want {
			t.Errorf("$context.%s = %q, %v; want %q", name, got, ok, want)
		}
	}
	for _, name := range []string{"integrationLatency", "integration.status", "integration.error", "identity.caller", "authorizer.missing"} {
		if got, ok := apigwWSContextValue(refused, name); ok {
			t.Errorf("$context.%s of an event that reached no integration = %q", name, got)
		}
	}
	if !refused.clientError {
		t.Error("a 403 before the integration is not a ClientError")
	}

	failed := &apigwWSEvent{conn: c, route: APIGWv2Route{RouteKey: "$connect"}, eventType: "CONNECT", requestID: "r-2", requestTime: at,
		integrationCalled: true, integrationLatency: 12, integrationErr: errors.New("the Lambda function returned an error")}
	failed.refuse(&gateway.Refusal{Status: http.StatusInternalServerError, Message: "Internal server error"})
	for name, want := range map[string]string{
		"integrationLatency": "12", "integration.latency": "12", "integration.error": "the Lambda function returned an error", "status": "500",
	} {
		if got, ok := apigwWSContextValue(failed, name); !ok || got != want {
			t.Errorf("$context.%s = %q, %v; want %q", name, got, ok, want)
		}
	}
	if _, ok := apigwWSContextValue(failed, "messageId"); ok {
		t.Error("a CONNECT event has a message ID")
	}
	if failed.clientError {
		t.Error("a failed integration is a ClientError")
	}
}

// TestAPIGWWSConvertRequest decodes a text frame's base64 for an
// integration whose contentHandlingStrategy is CONVERT_TO_BINARY, as
// websocket-api-develop-binary-media-types has it, and passes it through
// otherwise.
func TestAPIGWWSConvertRequest(t *testing.T) {
	e := &apigwWSEvent{body: []byte("AAH+/w==")}
	got, err := apigwWSConvertRequest(e, APIGWv2Integration{ContentHandlingStrategy: "CONVERT_TO_BINARY"})
	if err != nil || string(got) != "\x00\x01\xfe\xff" {
		t.Errorf("CONVERT_TO_BINARY = %q, %v", got, err)
	}
	if got, err := apigwWSConvertRequest(e, APIGWv2Integration{}); err != nil || string(got) != "AAH+/w==" {
		t.Errorf("no strategy = %q, %v", got, err)
	}
	if _, err := apigwWSConvertRequest(&apigwWSEvent{body: []byte("{not base64}")}, APIGWv2Integration{ContentHandlingStrategy: "CONVERT_TO_BINARY"}); err == nil {
		t.Error("CONVERT_TO_BINARY decoded a frame that is no base64")
	}
}
