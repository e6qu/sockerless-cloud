package aws_cli_test

import (
	"context"
	"encoding/json"
	"net"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAPIGatewayV2WebSocketObservabilityCLI turns on a WebSocket stage's
// access log and detailed metrics with create-stage, sends the API a
// message and reads the stage's log with filter-log-events and its metrics
// with list-metrics.
func TestAPIGatewayV2WebSocketObservabilityCLI(t *testing.T) {
	t.Parallel()
	runCLIIgnore(awsCLI("iam", "create-role", "--role-name", "apigateway-cloudwatch", "--assume-role-policy-document",
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"apigateway.amazonaws.com"},"Action":"sts:AssumeRole"}]}`))
	runCLI(t, awsCLI("apigateway", "update-account", "--patch-operations",
		"op=replace,path=/cloudwatchRoleArn,value=arn:aws:iam::123456789012:role/apigateway-cloudwatch"))
	group := uniquename.New("/apigateway/cli-ws-access")
	runCLI(t, awsCLI("logs", "create-log-group", "--log-group-name", group))
	t.Cleanup(func() { runCLIIgnore(awsCLI("logs", "delete-log-group", "--log-group-name", group)) })

	var api struct {
		APIID string `json:"ApiId"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigatewayv2", "create-api", "--name", uniquename.New("ws-cli-observe"),
		"--protocol-type", "WEBSOCKET", "--route-selection-expression", "$request.body.action"))), &api))
	t.Cleanup(func() { runCLIIgnore(awsCLI("apigatewayv2", "delete-api", "--api-id", api.APIID)) })
	var integration struct {
		IntegrationID string `json:"IntegrationId"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigatewayv2", "create-integration", "--api-id", api.APIID,
		"--integration-type", "MOCK", "--template-selection-expression", `\$default`,
		"--request-templates", `{"$default":"{\"statusCode\":200}"}`))), &integration))
	runCLI(t, awsCLI("apigatewayv2", "create-integration-response", "--api-id", api.APIID, "--integration-id", integration.IntegrationID,
		"--integration-response-key", "$default", "--template-selection-expression", `\$default`,
		"--response-templates", `{"$default":"{\"pong\":true}"}`))
	var route struct {
		RouteID string `json:"RouteId"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigatewayv2", "create-route", "--api-id", api.APIID,
		"--route-key", "ping", "--target", "integrations/"+integration.IntegrationID))), &route))
	runCLI(t, awsCLI("apigatewayv2", "create-route-response", "--api-id", api.APIID, "--route-id", route.RouteID, "--route-response-key", "$default"))
	runCLI(t, awsCLI("apigatewayv2", "create-stage", "--api-id", api.APIID, "--stage-name", "prod", "--auto-deploy",
		"--access-log-settings", `DestinationArn=arn:aws:logs:us-east-1:123456789012:log-group:`+group+`,Format=$context.eventType $context.routeKey $context.status $context.requestId`,
		"--default-route-settings", "DetailedMetricsEnabled=true"))

	sim, err := url.Parse(baseURL)
	require.NoError(t, err)
	dialer := &websocket.Dialer{HandshakeTimeout: 30 * time.Second, NetDialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, sim.Host)
	}}
	conn, _, err := dialer.Dial("ws://"+api.APIID+".execute-api.us-east-1.amazonaws.com/prod", nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(`{"action":"ping"}`)))
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(time.Minute)))
	_, reply, err := conn.ReadMessage()
	require.NoError(t, err)
	assert.JSONEq(t, `{"pong":true}`, string(reply))

	var filtered struct {
		Events []struct {
			Message string `json:"message"`
		} `json:"events"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("logs", "filter-log-events", "--log-group-name", group))), &filtered))
	var messages []string
	for _, e := range filtered.Events {
		fields := strings.Fields(e.Message)
		require.Len(t, fields, 4, e.Message)
		assert.NotEqual(t, "-", fields[3], "every event has a request ID")
		messages = append(messages, strings.Join(fields[:3], " "))
	}
	assert.Equal(t, []string{"CONNECT $connect 200", "MESSAGE ping 200"}, messages)

	var metrics struct {
		Metrics []struct {
			MetricName string `json:"MetricName"`
		} `json:"Metrics"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("cloudwatch", "list-metrics", "--namespace", "AWS/ApiGateway",
		"--dimensions", "Name=ApiId,Value="+api.APIID, "Name=Method,Value=ping", "Name=Resource,Value=ping", "Name=Stage,Value=prod"))), &metrics))
	var names []string
	for _, m := range metrics.Metrics {
		names = append(names, m.MetricName)
	}
	assert.ElementsMatch(t, []string{"MessageCount", "ClientError", "IntegrationError", "ExecutionError"}, names)
}
