package apigatewaydomainname_test

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"testing"
	"time"

	"github.com/e6qu/sockerless-cloud/simulator-aws/terraform-tests/internal/tfsim"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
)

// TestAPIGatewayDomainNameTerraform applies a Regional custom domain name on a
// DNS-validated certificate, a Route 53 alias to it, a base path mapping onto
// a REST API stage, an HTTP API custom domain name on the same certificate
// with an API mapping, a routing rule, and a VPC link to a Network Load
// Balancer; calls the REST API through the domain, by its base path mapping
// and by the routing rule; then destroys them.
func TestAPIGatewayDomainNameTerraform(t *testing.T) {
	env := tfsim.Start(t, ".")
	env.Terraform(t, "init")
	env.Terraform(t, "apply", "-auto-approve")

	var outputs map[string]struct {
		Value string `json:"value"`
	}
	require.NoError(t, json.Unmarshal(env.Terraform(t, "output", "-json"), &outputs))
	require.Regexp(t, regexp.MustCompile(`^d-[a-z0-9]{10}\.execute-api\.us-east-1\.amazonaws\.com$`), outputs["regional_domain_name"].Value)
	require.Equal(t, "Z1UJRXOUMOOFQ8", outputs["regional_zone_id"].Value)
	require.Equal(t, "arn:aws:apigateway:us-east-1::/domainnames/api.example.test", outputs["domain_arn"].Value)
	require.Equal(t, "api.example.test", outputs["alias_fqdn"].Value)
	require.Equal(t, "orders", outputs["base_path"].Value)
	require.NotEmpty(t, outputs["vpc_link_id"].Value)
	require.Regexp(t, regexp.MustCompile(`^d-[a-z0-9]{10}\.execute-api\.us-east-1\.amazonaws\.com$`), outputs["http_target_domain_name"].Value)
	require.Equal(t, "Z1UJRXOUMOOFQ8", outputs["http_hosted_zone_id"].Value)

	call := func(path string, header http.Header) (int, map[string]string) {
		t.Helper()
		request, err := http.NewRequest(http.MethodGet, env.BaseURL+path, nil)
		require.NoError(t, err)
		request.Host = "api.example.test"
		request.Header = header
		response, err := http.DefaultClient.Do(request)
		require.NoError(t, err)
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		require.NoError(t, err)
		var out map[string]string
		if response.StatusCode == http.StatusOK {
			require.NoError(t, json.Unmarshal(body, &out), string(body))
		}
		return response.StatusCode, out
	}
	status, mapped := call("/orders", http.Header{})
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, map[string]string{"path": "/orders", "domain": "api.example.test", "stage": "v1"}, mapped)
	status, ruled := call("/tenant", http.Header{"X-Tenant": {"blue-team"}})
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, "/tenant", ruled["path"])
	status, _ = call("/tenant", http.Header{})
	require.Equal(t, http.StatusForbidden, status, "without the header no rule matches and no mapping is /tenant")

	sim, err := url.Parse(env.BaseURL)
	require.NoError(t, err)
	dialer := &websocket.Dialer{HandshakeTimeout: 30 * time.Second, NetDialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, sim.Host)
	}}
	conn, _, err := dialer.Dial("ws://ws.example.test/chat", nil)
	require.NoError(t, err, "the chat base path maps the WebSocket API's stage")
	defer conn.Close()
	require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(`{"action":"whoami"}`)))
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(time.Minute)))
	_, message, err := conn.ReadMessage()
	require.NoError(t, err)
	require.JSONEq(t, `{"domain":"ws.example.test","stage":"live"}`, string(message))

	env.Terraform(t, "plan", "-detailed-exitcode")
	env.Terraform(t, "destroy", "-auto-approve")
}
