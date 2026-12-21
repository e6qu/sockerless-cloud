package apigatewayv2execute_test

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs"
	"github.com/e6qu/sockerless-cloud/simulator-aws/terraform-tests/internal/tfsim"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAPIGatewayV2ExecuteTerraform applies an HTTP API whose HTTP proxy
// integration maps a stage variable into the backend's query and a header
// into the answer, under CORS and route throttling settings, and an HTTP API
// defined by an OpenAPI body; it calls both, reads the second's export and
// destroys the stack, reading the first's access log lines and detailed
// metrics on the way, and has a user without the log delivery permissions
// try to turn on a stage's access logging.
func TestAPIGatewayV2ExecuteTerraform(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	backend := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Backend", "yes")
		_ = json.NewEncoder(w).Encode(map[string]string{"path": r.URL.Path, "query": r.URL.RawQuery})
	})}
	go func() { _ = backend.Serve(ln) }()
	t.Cleanup(func() { _ = backend.Close() })
	backendVar := "backend=http://" + ln.Addr().String()

	env := tfsim.Start(t, ".")
	env.Terraform(t, "init")
	env.Terraform(t, "apply", "-auto-approve", "-var", backendVar)

	var outputs map[string]struct {
		Value string `json:"value"`
	}
	require.NoError(t, json.Unmarshal(env.Terraform(t, "output", "-json"), &outputs))
	invokeURL := outputs["invoke_url"].Value
	require.True(t, strings.HasPrefix(invokeURL, "https://"), invokeURL)

	// The invoke URL's host is the API's execute-api name; the simulator is the
	// proxy coordinate that reaches it, over plain HTTP.
	proxy, err := url.Parse(env.BaseURL)
	require.NoError(t, err)
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxy)}}
	get := func(path string, header map[string]string) (int, http.Header, string) {
		request, err := http.NewRequest(http.MethodGet, strings.Replace(invokeURL, "https://", "http://", 1)+path, nil)
		require.NoError(t, err)
		for k, v := range header {
			request.Header.Set(k, v)
		}
		response, err := client.Do(request)
		require.NoError(t, err)
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		require.NoError(t, err)
		return response.StatusCode, response.Header, string(body)
	}

	status, header, body := get("/pets/9", map[string]string{"Origin": "https://app.example.com"})
	require.Equal(t, http.StatusOK, status, body)
	require.JSONEq(t, `{"path":"/pets/9","query":"flavor=mint"}`, body)
	require.Equal(t, "GET /pets/{petId}", header.Get("X-Route"))
	require.Equal(t, "https://app.example.com", header.Get("Access-Control-Allow-Origin"))
	require.Equal(t, "x-backend", header.Get("Access-Control-Expose-Headers"))

	status, _, body = get("/signed", nil)
	require.Equal(t, http.StatusForbidden, status, "an IAM route refuses an unsigned request: %s", body)

	status, _, body = get("/nowhere", nil)
	require.Equal(t, http.StatusNotFound, status, body)
	require.JSONEq(t, `{"message":"Not Found"}`, body)

	importedURL := strings.Replace(outputs["imported_endpoint"].Value, "https://", "http://", 1)
	response, err := client.Get(importedURL + "/books/12")
	require.NoError(t, err)
	imported, err := io.ReadAll(response.Body)
	response.Body.Close()
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, response.StatusCode, string(imported))
	require.JSONEq(t, `{"path":"/books/12","query":""}`, string(imported), "the API's body defines its routes")
	require.Contains(t, outputs["imported_export"].Value, `"/books/{id}"`)

	ctx := context.Background()
	creds := credentials.NewStaticCredentialsProvider("test", "test", "")
	logs := cloudwatchlogs.New(cloudwatchlogs.Options{Region: "us-east-1", BaseEndpoint: aws.String(env.Endpoint), Credentials: creds, HTTPClient: env.Client})
	events, err := logs.FilterLogEvents(ctx, &cloudwatchlogs.FilterLogEventsInput{LogGroupName: aws.String("/tf/v2-access")})
	require.NoError(t, err)
	var lines []string
	for _, event := range events.Events {
		lines = append(lines, aws.ToString(event.Message))
	}
	require.Len(t, lines, 3, "the live stage logs each of its three requests: %v", lines)
	assert.Contains(t, lines, `{"requestId":"`+header.Get("Apigw-Requestid")+`","routeKey":"GET /pets/{petId}","status":"200"}`)

	metrics := cloudwatch.New(cloudwatch.Options{Region: "us-east-1", BaseEndpoint: aws.String(env.Endpoint), Credentials: creds, HTTPClient: env.Client})
	listed, err := metrics.ListMetrics(ctx, &cloudwatch.ListMetricsInput{
		Namespace: aws.String("AWS/ApiGateway"), MetricName: aws.String("Count"),
		Dimensions: []cwtypes.DimensionFilter{{Name: aws.String("Resource"), Value: aws.String("/pets/{petId}")}},
	})
	require.NoError(t, err)
	require.Len(t, listed.Metrics, 1, "detailed metrics name the route's method and resource")

	gatewayOnly := env.In("gateway-only")
	gatewayOnly.Terraform(t, "init")
	keys := []string{"-var", "access_key=" + outputs["gateway_only_access_key"].Value, "-var", "secret_key=" + outputs["gateway_only_secret_key"].Value}
	refused := gatewayOnly.TerraformFails(t, append([]string{"apply", "-auto-approve"}, keys...)...)
	require.Contains(t, string(refused), "Insufficient permissions to enable logging",
		"a user without the log delivery permissions cannot turn on a stage's access logging")
	gatewayOnly.Terraform(t, append([]string{"destroy", "-auto-approve"}, keys...)...)

	env.Terraform(t, "plan", "-detailed-exitcode", "-var", backendVar)
	env.Terraform(t, "destroy", "-auto-approve", "-var", backendVar)
}
