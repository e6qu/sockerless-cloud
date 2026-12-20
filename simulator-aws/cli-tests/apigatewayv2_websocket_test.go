package aws_cli_test

import (
	"context"
	"encoding/json"
	"net"
	"net/url"
	"testing"
	"time"

	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAPIGatewayV2WebSocketCLI builds a WebSocket API with the aws CLI — a
// MOCK integration with its integration response, a route with a route
// response and a stage that deploys automatically — answers a client's
// message, and reaches the client through the API Gateway Management API.
func TestAPIGatewayV2WebSocketCLI(t *testing.T) {
	t.Parallel()
	var api struct {
		APIID       string `json:"ApiId"`
		APIEndpoint string `json:"ApiEndpoint"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigatewayv2", "create-api", "--name", uniquename.New("ws-cli"),
		"--protocol-type", "WEBSOCKET", "--route-selection-expression", "$request.body.action"))), &api))
	t.Cleanup(func() { runCLIIgnore(awsCLI("apigatewayv2", "delete-api", "--api-id", api.APIID)) })
	assert.Equal(t, "wss://"+api.APIID+".execute-api.us-east-1.amazonaws.com", api.APIEndpoint)

	var integration struct {
		IntegrationID string `json:"IntegrationId"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigatewayv2", "create-integration", "--api-id", api.APIID,
		"--integration-type", "MOCK", "--template-selection-expression", `\$default`,
		"--request-templates", `{"$default":"{\"statusCode\":200}"}`))), &integration))
	runCLI(t, awsCLI("apigatewayv2", "create-integration-response", "--api-id", api.APIID, "--integration-id", integration.IntegrationID,
		"--integration-response-key", "$default", "--template-selection-expression", `\$default`,
		"--response-templates", `{"$default":"{\"connection\":\"$context.connectionId\",\"route\":\"$context.routeKey\"}"}`))
	var route struct {
		RouteID string `json:"RouteId"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigatewayv2", "create-route", "--api-id", api.APIID,
		"--route-key", "whoami", "--target", "integrations/"+integration.IntegrationID))), &route))
	runCLI(t, awsCLI("apigatewayv2", "create-route-response", "--api-id", api.APIID, "--route-id", route.RouteID, "--route-response-key", "$default"))
	runCLI(t, awsCLI("apigatewayv2", "create-stage", "--api-id", api.APIID, "--stage-name", "prod", "--auto-deploy"))

	sim, err := url.Parse(baseURL)
	require.NoError(t, err)
	dialer := &websocket.Dialer{HandshakeTimeout: 30 * time.Second, NetDialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, sim.Host)
	}}
	conn, _, err := dialer.Dial("ws://"+api.APIID+".execute-api.us-east-1.amazonaws.com/prod", nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	read := func() string {
		require.NoError(t, conn.SetReadDeadline(time.Now().Add(time.Minute)))
		_, message, err := conn.ReadMessage()
		require.NoError(t, err)
		return string(message)
	}
	require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(`{"action":"whoami"}`)))
	var whoami struct {
		Connection string `json:"connection"`
		Route      string `json:"route"`
	}
	require.NoError(t, json.Unmarshal([]byte(read()), &whoami))
	assert.Equal(t, "whoami", whoami.Route)
	require.NotEmpty(t, whoami.Connection)

	management := func(args ...string) []string {
		return append([]string{"apigatewaymanagementapi"}, append(args,
			"--endpoint-url", "http://"+api.APIID+".execute-api.us-east-1.amazonaws.com/prod", "--connection-id", whoami.Connection)...)
	}
	var described struct {
		ConnectedAt  string `json:"ConnectedAt"`
		LastActiveAt string `json:"LastActiveAt"`
		Identity     struct {
			SourceIP string `json:"SourceIp"`
		} `json:"Identity"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLIHostPrefixed(management("get-connection")...))), &described))
	assert.NotEmpty(t, described.ConnectedAt)
	assert.NotEmpty(t, described.LastActiveAt)
	assert.NotEmpty(t, described.Identity.SourceIP)

	runCLI(t, awsCLIHostPrefixed(management("post-to-connection", "--cli-binary-format", "raw-in-base64-out", "--data", "hello from the CLI")...))
	assert.Equal(t, "hello from the CLI", read())

	runCLI(t, awsCLIHostPrefixed(management("delete-connection")...))
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(time.Minute)))
	_, _, err = conn.ReadMessage()
	var closed *websocket.CloseError
	require.ErrorAs(t, err, &closed)
	assert.Equal(t, websocket.CloseNormalClosure, closed.Code)
	assert.Contains(t, runCLIExpectError(t, awsCLIHostPrefixed(management("get-connection")...)), "GoneException")
}
