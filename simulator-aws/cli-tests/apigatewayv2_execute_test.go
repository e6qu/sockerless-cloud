package aws_cli_test

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"testing"

	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAPIGatewayV2ExecuteCLI builds an HTTP API with the aws CLI — CORS, an
// HTTP proxy integration with parameter mappings, a route and a stage that
// deploys automatically — calls it, then removes the route's request
// parameter, the stage's route settings and access log settings, and the
// API's CORS configuration, and calls it again.
func TestAPIGatewayV2ExecuteCLI(t *testing.T) {
	t.Parallel()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	backend := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"path": r.URL.Path, "query": r.URL.RawQuery, "tenant": r.Header.Get("X-Tenant")})
	})}
	go func() { _ = backend.Serve(ln) }()
	t.Cleanup(func() { _ = backend.Close() })

	var api struct {
		APIID string `json:"ApiId"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigatewayv2", "create-api", "--name", uniquename.New("cli-v2-execute"),
		"--protocol-type", "HTTP", "--cors-configuration", "AllowOrigins=https://app.example.com,AllowMethods=GET"))), &api))
	t.Cleanup(func() { runCLIIgnore(awsCLI("apigatewayv2", "delete-api", "--api-id", api.APIID)) })

	var integration struct {
		IntegrationID string `json:"IntegrationId"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigatewayv2", "create-integration", "--api-id", api.APIID,
		"--integration-type", "HTTP_PROXY", "--integration-method", "GET", "--payload-format-version", "1.0",
		"--integration-uri", "http://"+ln.Addr().String()+"/orders/{id}",
		"--request-parameters", `{"overwrite:header.x-tenant":"$request.querystring.tenant","overwrite:querystring.stage":"$context.stage"}`))), &integration))

	var route struct {
		RouteID string `json:"RouteId"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigatewayv2", "create-route", "--api-id", api.APIID,
		"--route-key", "GET /orders/{id}", "--target", "integrations/"+integration.IntegrationID,
		"--request-parameters", `{"route.request.querystring.tenant":{"Required":false}}`))), &route))
	runCLI(t, awsCLI("apigatewayv2", "create-stage", "--api-id", api.APIID, "--stage-name", "live", "--auto-deploy",
		"--route-settings", `{"GET /orders/{id}":{"ThrottlingBurstLimit":10,"ThrottlingRateLimit":20}}`,
		"--access-log-settings", `DestinationArn=arn:aws:logs:us-east-1:123456789012:log-group:v2-access,Format=$context.requestId`))

	proxy, err := url.Parse(baseURL)
	require.NoError(t, err)
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxy)}}
	call := func(path string) (int, http.Header, string) {
		request, err := http.NewRequest(http.MethodGet, "http://"+api.APIID+".execute-api.us-east-1.amazonaws.com/live"+path, nil)
		require.NoError(t, err)
		request.Header.Set("Origin", "https://app.example.com")
		response, err := client.Do(request)
		require.NoError(t, err)
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		require.NoError(t, err)
		return response.StatusCode, response.Header, string(body)
	}
	status, header, body := call("/orders/5?tenant=acme")
	require.Equal(t, http.StatusOK, status, body)
	assert.JSONEq(t, `{"path":"/orders/5","query":"stage=live&tenant=acme","tenant":"acme"}`, body)
	assert.Equal(t, "https://app.example.com", header.Get("Access-Control-Allow-Origin"))

	runCLI(t, awsCLI("apigatewayv2", "delete-route-request-parameter", "--api-id", api.APIID, "--route-id", route.RouteID,
		"--request-parameter-key", "route.request.querystring.tenant"))
	assert.NotContains(t, runCLI(t, awsCLI("apigatewayv2", "get-route", "--api-id", api.APIID, "--route-id", route.RouteID)), "tenant")
	runCLI(t, awsCLI("apigatewayv2", "delete-route-settings", "--api-id", api.APIID, "--stage-name", "live", "--route-key", "GET /orders/{id}"))
	runCLI(t, awsCLI("apigatewayv2", "delete-access-log-settings", "--api-id", api.APIID, "--stage-name", "live"))
	stage := runCLI(t, awsCLI("apigatewayv2", "get-stage", "--api-id", api.APIID, "--stage-name", "live"))
	assert.NotContains(t, stage, "ThrottlingBurstLimit")
	assert.NotContains(t, stage, "v2-access")
	runCLI(t, awsCLI("apigatewayv2", "delete-cors-configuration", "--api-id", api.APIID))
	assert.NotContains(t, runCLI(t, awsCLI("apigatewayv2", "get-api", "--api-id", api.APIID)), "CorsConfiguration")

	status, header, body = call("/orders/6")
	require.Equal(t, http.StatusOK, status, body)
	assert.JSONEq(t, `{"path":"/orders/6","query":"stage=live","tenant":""}`, body)
	assert.Empty(t, header.Get("Access-Control-Allow-Origin"), "the automatic deployment carries the API without CORS")
}
