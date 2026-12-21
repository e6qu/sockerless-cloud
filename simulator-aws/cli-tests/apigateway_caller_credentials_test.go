package aws_cli_test

import (
	"context"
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

// TestAPIGatewayCallerCredentialsCLI sets an HTTP API route's and a
// WebSocket API route's integration credentials to arn:aws:iam::*:user/*
// with --credentials-arn and calls a function that grants API Gateway
// nothing: a caller IAM authorization verified invokes it as itself, and a
// route without IAM authorization has no caller to pass through.
func TestAPIGatewayCallerCredentialsCLI(t *testing.T) {
	t.Parallel()
	function := uniquename.New("cli-caller-credentials")
	cliCreateCountingFunction(t, function)
	var fn struct {
		Configuration struct {
			FunctionArn string `json:"FunctionArn"`
		} `json:"Configuration"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("lambda", "get-function", "--function-name", function))), &fn))
	invocationURI := "arn:aws:apigateway:us-east-1:lambda:path/2015-03-31/functions/" + fn.Configuration.FunctionArn + "/invocations"
	created := func(out string) string {
		var v struct {
			APIID         string `json:"ApiId"`
			IntegrationID string `json:"IntegrationId"`
			RouteID       string `json:"RouteId"`
		}
		require.NoError(t, json.Unmarshal([]byte(out), &v))
		return v.APIID + v.IntegrationID + v.RouteID
	}

	httpAPI := created(runCLI(t, awsCLI("apigatewayv2", "create-api", "--name", uniquename.New("cli-caller-http"), "--protocol-type", "HTTP")))
	t.Cleanup(func() { runCLIIgnore(awsCLI("apigatewayv2", "delete-api", "--api-id", httpAPI)) })
	httpIntegration := created(runCLI(t, awsCLI("apigatewayv2", "create-integration", "--api-id", httpAPI,
		"--integration-type", "AWS_PROXY", "--integration-uri", fn.Configuration.FunctionArn, "--payload-format-version", "2.0",
		"--credentials-arn", "arn:aws:iam::*:user/*")))
	runCLI(t, awsCLI("apigatewayv2", "create-route", "--api-id", httpAPI, "--route-key", "GET /who",
		"--authorization-type", "AWS_IAM", "--target", "integrations/"+httpIntegration))
	runCLI(t, awsCLI("apigatewayv2", "create-route", "--api-id", httpAPI, "--route-key", "GET /open",
		"--target", "integrations/"+httpIntegration))
	runCLI(t, awsCLI("apigatewayv2", "create-stage", "--api-id", httpAPI, "--stage-name", "$default", "--auto-deploy"))

	proxy, err := url.Parse(baseURL)
	require.NoError(t, err)
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxy)}}
	call := func(path string) (int, string) {
		request, err := http.NewRequest(http.MethodGet, "http://"+httpAPI+".execute-api.us-east-1.amazonaws.com"+path, nil)
		require.NoError(t, err)
		signRawSigV4(t, request, "execute-api", nil)
		response, err := client.Do(request)
		require.NoError(t, err)
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		require.NoError(t, err)
		return response.StatusCode, string(body)
	}
	status, body := call("/who")
	require.Equal(t, http.StatusOK, status, body)
	assert.Contains(t, body, `"routeKey":"GET /who"`, "the function ran as the verified caller and echoed its event")
	status, body = call("/open")
	assert.Equal(t, http.StatusInternalServerError, status, "a route without IAM authorization verifies no caller: %s", body)

	wsAPI := created(runCLI(t, awsCLI("apigatewayv2", "create-api", "--name", uniquename.New("cli-caller-ws"),
		"--protocol-type", "WEBSOCKET", "--route-selection-expression", "$request.body.action")))
	t.Cleanup(func() { runCLIIgnore(awsCLI("apigatewayv2", "delete-api", "--api-id", wsAPI)) })
	wsIntegration := created(runCLI(t, awsCLI("apigatewayv2", "create-integration", "--api-id", wsAPI,
		"--integration-type", "AWS", "--integration-method", "POST", "--integration-uri", invocationURI,
		"--credentials-arn", "arn:aws:iam::*:user/*")))
	runCLI(t, awsCLI("apigatewayv2", "create-integration-response", "--api-id", wsAPI, "--integration-id", wsIntegration,
		"--integration-response-key", "$default"))
	route := created(runCLI(t, awsCLI("apigatewayv2", "create-route", "--api-id", wsAPI, "--route-key", "$default",
		"--target", "integrations/"+wsIntegration)))
	runCLI(t, awsCLI("apigatewayv2", "create-route-response", "--api-id", wsAPI, "--route-id", route, "--route-response-key", "$default"))
	runCLI(t, awsCLI("apigatewayv2", "create-route", "--api-id", wsAPI, "--route-key", "$connect", "--authorization-type", "AWS_IAM"))
	runCLI(t, awsCLI("apigatewayv2", "create-stage", "--api-id", wsAPI, "--stage-name", "prod", "--auto-deploy"))

	dialer := &websocket.Dialer{HandshakeTimeout: 30 * time.Second, NetDialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, proxy.Host)
	}}
	target := "ws://" + wsAPI + ".execute-api.us-east-1.amazonaws.com/prod"
	handshake, err := http.NewRequest(http.MethodGet, "http://"+wsAPI+".execute-api.us-east-1.amazonaws.com/prod", nil)
	require.NoError(t, err)
	signRawSigV4(t, handshake, "execute-api", nil)
	conn, _, err := dialer.Dial(target, handshake.Header)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(`{"action":"who","as":"caller"}`)))
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(time.Minute)))
	_, message, err := conn.ReadMessage()
	require.NoError(t, err)
	assert.JSONEq(t, `{"action":"who","as":"caller"}`, string(message), "the function ran as the caller that signed the handshake")
}
