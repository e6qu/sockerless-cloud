package aws_cli_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAPIGatewayV2WebSocketKeysModelsCLI builds with the aws CLI a
// WebSocket API whose $connect route requires an API key a usage plan
// holds, a route that validates its messages against a model, and a route
// $default route whose HTTP integration converts base64 text to binary and
// back.
func TestAPIGatewayV2WebSocketKeysModelsCLI(t *testing.T) {
	t.Parallel()
	received := make(chan []byte, 1)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	backend := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		received <- body
		_, _ = w.Write([]byte{0xca, 0xfe})
	})}
	go func() { _ = backend.Serve(ln) }()
	t.Cleanup(func() { _ = backend.Close() })

	var api struct {
		APIID string `json:"ApiId"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigatewayv2", "create-api", "--name", uniquename.New("ws-cli-keys"),
		"--protocol-type", "WEBSOCKET", "--route-selection-expression", "$request.body.action"))), &api))
	t.Cleanup(func() { runCLIIgnore(awsCLI("apigatewayv2", "delete-api", "--api-id", api.APIID)) })
	runCLI(t, awsCLI("apigatewayv2", "create-model", "--api-id", api.APIID, "--name", "Note", "--content-type", "application/json",
		"--schema", `{"type":"object","required":["text"],"properties":{"text":{"type":"string"}}}`))
	var integration struct {
		IntegrationID string `json:"IntegrationId"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigatewayv2", "create-integration", "--api-id", api.APIID,
		"--integration-type", "MOCK", "--template-selection-expression", `\$default`,
		"--request-templates", `{"$default":"{\"statusCode\":200}"}`))), &integration))
	runCLI(t, awsCLI("apigatewayv2", "create-integration-response", "--api-id", api.APIID, "--integration-id", integration.IntegrationID,
		"--integration-response-key", "$default", "--template-selection-expression", `\$default`,
		"--response-templates", `{"$default":"{\"noted\":true}"}`))
	var binary struct {
		IntegrationID string `json:"IntegrationId"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigatewayv2", "create-integration", "--api-id", api.APIID,
		"--integration-type", "HTTP", "--integration-method", "POST", "--integration-uri", "http://"+ln.Addr().String()+"/blob",
		"--content-handling-strategy", "CONVERT_TO_BINARY"))), &binary))
	runCLI(t, awsCLI("apigatewayv2", "create-integration-response", "--api-id", api.APIID, "--integration-id", binary.IntegrationID,
		"--integration-response-key", "$default", "--content-handling-strategy", "CONVERT_TO_TEXT"))
	var route struct {
		RouteID string `json:"RouteId"`
	}
	runCLI(t, awsCLI("apigatewayv2", "create-route", "--api-id", api.APIID, "--route-key", "$connect",
		"--target", "integrations/"+integration.IntegrationID, "--api-key-required"))
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigatewayv2", "create-route", "--api-id", api.APIID,
		"--route-key", "note", "--target", "integrations/"+integration.IntegrationID,
		"--model-selection-expression", `\$default`, "--request-models", `{"$default":"Note"}`))), &route))
	runCLI(t, awsCLI("apigatewayv2", "create-route-response", "--api-id", api.APIID, "--route-id", route.RouteID, "--route-response-key", "$default"))
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigatewayv2", "create-route", "--api-id", api.APIID,
		"--route-key", "$default", "--target", "integrations/"+binary.IntegrationID))), &route))
	runCLI(t, awsCLI("apigatewayv2", "create-route-response", "--api-id", api.APIID, "--route-id", route.RouteID, "--route-response-key", "$default"))
	runCLI(t, awsCLI("apigatewayv2", "create-stage", "--api-id", api.APIID, "--stage-name", "prod", "--auto-deploy"))

	var key struct {
		ID    string `json:"id"`
		Value string `json:"value"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigateway", "create-api-key", "--name", uniquename.New("ws-cli-key"), "--enabled"))), &key))
	t.Cleanup(func() { runCLIIgnore(awsCLI("apigateway", "delete-api-key", "--api-key", key.ID)) })
	var plan struct {
		ID string `json:"id"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigateway", "create-usage-plan", "--name", uniquename.New("ws-cli-plan"),
		"--api-stages", "apiId="+api.APIID+",stage=prod"))), &plan))
	t.Cleanup(func() { runCLIIgnore(awsCLI("apigateway", "delete-usage-plan", "--usage-plan-id", plan.ID)) })
	runCLI(t, awsCLI("apigateway", "create-usage-plan-key", "--usage-plan-id", plan.ID, "--key-id", key.ID, "--key-type", "API_KEY"))

	sim, err := url.Parse(baseURL)
	require.NoError(t, err)
	dialer := &websocket.Dialer{HandshakeTimeout: 30 * time.Second, NetDialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, sim.Host)
	}}
	stage := "ws://" + api.APIID + ".execute-api.us-east-1.amazonaws.com/prod"
	_, resp, err := dialer.Dial(stage, nil)
	require.ErrorIs(t, err, websocket.ErrBadHandshake)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode, "the $connect route requires an API key")
	conn, _, err := dialer.Dial(stage, http.Header{"X-Api-Key": {key.Value}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	send := func(message string) string {
		require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(message)))
		require.NoError(t, conn.SetReadDeadline(time.Now().Add(time.Minute)))
		_, reply, err := conn.ReadMessage()
		require.NoError(t, err)
		return string(reply)
	}
	assert.JSONEq(t, `{"noted":true}`, send(`{"action":"note","text":"hi"}`))
	assert.Contains(t, send(`{"action":"note"}`), `"message":"Bad request body"`)
	assert.Equal(t, base64.StdEncoding.EncodeToString([]byte{0xca, 0xfe}), send(base64.StdEncoding.EncodeToString([]byte{0x01, 0x02})),
		"a message that is no JSON takes the $default route, whose CONVERT_TO_TEXT encodes the backend's bytes")
	assert.Equal(t, []byte{0x01, 0x02}, <-received, "CONVERT_TO_BINARY decodes the base64 text frame")
}
