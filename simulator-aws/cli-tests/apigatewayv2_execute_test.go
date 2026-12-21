package aws_cli_test

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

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

// TestAPIGatewayV2ImportCLI imports an OpenAPI 3.0 definition from a file
// with the aws CLI, calls the route it built, exports the API as YAML and
// reimports a smaller definition over it.
func TestAPIGatewayV2ImportCLI(t *testing.T) {
	t.Parallel()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	backend := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"path": r.URL.Path})
	})}
	go func() { _ = backend.Serve(ln) }()
	t.Cleanup(func() { _ = backend.Close() })
	definition := func(path string) string {
		return `{"openapi": "3.0.1", "info": {"title": "cli-import", "version": "1.0"},
  "paths": {"` + path + `": {"get": {"x-amazon-apigateway-integration": {"type": "HTTP_PROXY", "httpMethod": "GET", "uri": "http://` + ln.Addr().String() + path + `", "payloadFormatVersion": "1.0"}}}}}`
	}
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "api.json"), []byte(definition("/books")), 0o600))

	var api struct {
		APIID string `json:"ApiId"`
		Name  string `json:"Name"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigatewayv2", "import-api", "--body", "file://"+filepath.Join(dir, "api.json")))), &api))
	t.Cleanup(func() { runCLIIgnore(awsCLI("apigatewayv2", "delete-api", "--api-id", api.APIID)) })
	assert.Equal(t, "cli-import", api.Name)
	assert.Contains(t, runCLI(t, awsCLI("apigatewayv2", "get-routes", "--api-id", api.APIID)), `"RouteKey": "GET /books"`)
	runCLI(t, awsCLI("apigatewayv2", "create-stage", "--api-id", api.APIID, "--stage-name", "$default", "--auto-deploy"))

	proxy, err := url.Parse(baseURL)
	require.NoError(t, err)
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxy)}}
	get := func(path string) (int, string) {
		response, err := client.Get("http://" + api.APIID + ".execute-api.us-east-1.amazonaws.com" + path)
		require.NoError(t, err)
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		require.NoError(t, err)
		return response.StatusCode, string(body)
	}
	status, body := get("/books")
	require.Equal(t, http.StatusOK, status, body)
	assert.JSONEq(t, `{"path":"/books"}`, body)

	exported := filepath.Join(dir, "exported.yaml")
	runCLI(t, awsCLI("apigatewayv2", "export-api", "--api-id", api.APIID, "--output-type", "YAML", "--specification", "OAS30", exported))
	written, err := os.ReadFile(exported)
	require.NoError(t, err)
	assert.Contains(t, string(written), "/books:")
	assert.Contains(t, string(written), "x-amazon-apigateway-integration:")

	runCLI(t, awsCLI("apigatewayv2", "reimport-api", "--api-id", api.APIID, "--body", definition("/authors")))
	routes := runCLI(t, awsCLI("apigatewayv2", "get-routes", "--api-id", api.APIID))
	assert.Contains(t, routes, `"RouteKey": "GET /authors"`)
	assert.NotContains(t, routes, "/books")
	status, body = get("/authors")
	require.Equal(t, http.StatusOK, status, body)
	assert.JSONEq(t, `{"path":"/authors"}`, body)
}

// TestAPIGatewayV2AccessLogsCLI quick-creates an HTTP API with the aws CLI,
// adds a stage that sends its access log to a log group (quick create's own
// $default stage is managed by API Gateway and cannot be changed), calls
// it, and reads the log line and the stage's Count metric back.
func TestAPIGatewayV2AccessLogsCLI(t *testing.T) {
	t.Parallel()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	backend := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "ok")
	})}
	go func() { _ = backend.Serve(ln) }()
	t.Cleanup(func() { _ = backend.Close() })

	group := uniquename.New("cli-v2-access")
	runCLI(t, awsCLI("logs", "create-log-group", "--log-group-name", group))
	t.Cleanup(func() { runCLIIgnore(awsCLI("logs", "delete-log-group", "--log-group-name", group)) })
	var groups struct {
		LogGroups []struct {
			Arn string `json:"arn"`
		} `json:"logGroups"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("logs", "describe-log-groups", "--log-group-name-prefix", group))), &groups))
	require.Len(t, groups.LogGroups, 1)

	var api struct {
		APIID string `json:"ApiId"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigatewayv2", "create-api", "--name", uniquename.New("cli-v2-access"),
		"--protocol-type", "HTTP", "--target", "http://"+ln.Addr().String()))), &api))
	t.Cleanup(func() { runCLIIgnore(awsCLI("apigatewayv2", "delete-api", "--api-id", api.APIID)) })
	settings, err := json.Marshal(map[string]string{"DestinationArn": groups.LogGroups[0].Arn, "Format": "$context.requestId $context.status $context.routeKey"})
	require.NoError(t, err)
	runCLI(t, awsCLI("apigatewayv2", "create-stage", "--api-id", api.APIID, "--stage-name", "logged", "--auto-deploy", "--access-log-settings", string(settings)))

	proxy, err := url.Parse(baseURL)
	require.NoError(t, err)
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxy)}}
	began := time.Now().Add(-time.Minute).UTC()
	response, err := client.Get("http://" + api.APIID + ".execute-api.us-east-1.amazonaws.com/logged/anything")
	require.NoError(t, err)
	_, err = io.Copy(io.Discard, response.Body)
	require.NoError(t, err)
	require.NoError(t, response.Body.Close())
	require.Equal(t, http.StatusOK, response.StatusCode)

	var events struct {
		Events []struct {
			Message string `json:"message"`
		} `json:"events"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("logs", "filter-log-events", "--log-group-name", group))), &events))
	require.Len(t, events.Events, 1)
	assert.Equal(t, response.Header.Get("Apigw-Requestid")+" 200 $default", events.Events[0].Message)

	var stats struct {
		Datapoints []struct {
			Sum float64 `json:"Sum"`
		} `json:"Datapoints"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("cloudwatch", "get-metric-statistics", "--namespace", "AWS/ApiGateway",
		"--metric-name", "Count", "--dimensions", "Name=ApiId,Value="+api.APIID, "Name=Stage,Value=logged",
		"--start-time", began.Format(time.RFC3339), "--end-time", time.Now().Add(time.Minute).UTC().Format(time.RFC3339),
		"--period", "60", "--statistics", "Sum"))), &stats))
	total := 0.0
	for _, point := range stats.Datapoints {
		total += point.Sum
	}
	assert.Equal(t, 1.0, total)
}
