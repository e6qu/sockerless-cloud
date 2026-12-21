package aws_cli_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"testing"
	"time"

	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAPIGatewayV2WebSocketCustomDomainCLI maps a custom domain name's base
// path to a WebSocket API stage with create-api-mapping, connects through
// the domain, and posts to the connection at the base path with
// post-to-connection.
func TestAPIGatewayV2WebSocketCustomDomainCLI(t *testing.T) {
	t.Parallel()
	domain := fmt.Sprintf("ws-%d.cli-v2-domains.example.com", time.Now().UnixNano())
	runCLI(t, awsCLI("apigatewayv2", "create-domain-name", "--domain-name", domain,
		"--domain-name-configurations", "EndpointType=REGIONAL,SecurityPolicy=TLS_1_2,CertificateArn="+importELBv2CertificateCLI(t, domain)))
	t.Cleanup(func() { runCLIIgnore(awsCLI("apigatewayv2", "delete-domain-name", "--domain-name", domain)) })

	var api struct {
		APIID string `json:"ApiId"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigatewayv2", "create-api", "--name", uniquename.New("ws-cli-domain"),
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
		"--response-templates", `{"$default":"{\"domain\":\"$context.domainName\",\"connection\":\"$context.connectionId\"}"}`))
	var route struct {
		RouteID string `json:"RouteId"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigatewayv2", "create-route", "--api-id", api.APIID,
		"--route-key", "whoami", "--target", "integrations/"+integration.IntegrationID))), &route))
	runCLI(t, awsCLI("apigatewayv2", "create-route-response", "--api-id", api.APIID, "--route-id", route.RouteID, "--route-response-key", "$default"))
	runCLI(t, awsCLI("apigatewayv2", "create-stage", "--api-id", api.APIID, "--stage-name", "prod", "--auto-deploy"))
	runCLI(t, awsCLI("apigatewayv2", "create-api-mapping", "--domain-name", domain,
		"--api-mapping-key", "chat", "--api-id", api.APIID, "--stage", "prod"))
	var httpAPI struct {
		APIID string `json:"ApiId"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigatewayv2", "create-api", "--name", uniquename.New("ws-cli-domain-http"),
		"--protocol-type", "HTTP"))), &httpAPI))
	t.Cleanup(func() { runCLIIgnore(awsCLI("apigatewayv2", "delete-api", "--api-id", httpAPI.APIID)) })
	runCLI(t, awsCLI("apigatewayv2", "create-stage", "--api-id", httpAPI.APIID, "--stage-name", "$default"))
	assert.Contains(t, runCLIExpectError(t, awsCLI("apigatewayv2", "create-api-mapping", "--domain-name", domain,
		"--api-mapping-key", "rest", "--api-id", httpAPI.APIID, "--stage", "$default")),
		"BadRequestException", "a domain name that maps a WebSocket API maps no HTTP API")

	sim, err := url.Parse(baseURL)
	require.NoError(t, err)
	dialer := &websocket.Dialer{HandshakeTimeout: 30 * time.Second, NetDialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, sim.Host)
	}}
	conn, _, err := dialer.Dial("ws://"+domain+"/chat", nil)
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
		Domain     string `json:"domain"`
		Connection string `json:"connection"`
	}
	require.NoError(t, json.Unmarshal([]byte(read()), &whoami))
	assert.Equal(t, domain, whoami.Domain)

	runCLI(t, awsCLIHostPrefixed("apigatewaymanagementapi", "post-to-connection", "--endpoint-url", "http://"+domain+"/chat",
		"--connection-id", whoami.Connection, "--cli-binary-format", "raw-in-base64-out", "--data", "through the domain"))
	assert.Equal(t, "through the domain", read())
}
