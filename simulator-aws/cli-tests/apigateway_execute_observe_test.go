package aws_cli_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"testing"

	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAPIGatewayExecuteObservabilityCLI turns on a stage's access and
// execution logs with update-account and update-stage, calls the stage and
// reads both logs with filter-log-events and its metrics with list-metrics.
func TestAPIGatewayExecuteObservabilityCLI(t *testing.T) {
	t.Parallel()
	runCLIIgnore(awsCLI("iam", "create-role", "--role-name", "apigateway-cloudwatch", "--assume-role-policy-document",
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"apigateway.amazonaws.com"},"Action":"sts:AssumeRole"}]}`))
	runCLI(t, awsCLI("apigateway", "update-account", "--patch-operations",
		"op=replace,path=/cloudwatchRoleArn,value=arn:aws:iam::123456789012:role/apigateway-cloudwatch"))

	var api struct {
		ID             string `json:"id"`
		Name           string `json:"name"`
		RootResourceID string `json:"rootResourceId"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigateway", "create-rest-api", "--name", uniquename.New("cli-observe")))), &api))
	t.Cleanup(func() { runCLIIgnore(awsCLI("apigateway", "delete-rest-api", "--rest-api-id", api.ID)) })
	runCLI(t, awsCLI("apigateway", "put-method", "--rest-api-id", api.ID, "--resource-id", api.RootResourceID, "--http-method", "GET",
		"--authorization-type", "NONE"))
	runCLI(t, awsCLI("apigateway", "put-integration", "--rest-api-id", api.ID, "--resource-id", api.RootResourceID,
		"--http-method", "GET", "--type", "MOCK", "--request-templates", `{"application/json":"{\"statusCode\": 200}"}`))
	runCLI(t, awsCLI("apigateway", "put-method-response", "--rest-api-id", api.ID, "--resource-id", api.RootResourceID,
		"--http-method", "GET", "--status-code", "200"))
	runCLI(t, awsCLI("apigateway", "put-integration-response", "--rest-api-id", api.ID, "--resource-id", api.RootResourceID,
		"--http-method", "GET", "--status-code", "200"))
	runCLI(t, awsCLI("apigateway", "create-deployment", "--rest-api-id", api.ID, "--stage-name", "prod"))
	group := uniquename.New("/apigateway/cli-access")
	runCLI(t, awsCLI("logs", "create-log-group", "--log-group-name", group))
	t.Cleanup(func() { runCLIIgnore(awsCLI("logs", "delete-log-group", "--log-group-name", group)) })
	runCLI(t, awsCLI("apigateway", "update-stage", "--rest-api-id", api.ID, "--stage-name", "prod", "--patch-operations",
		"op=replace,path=/accessLogSettings/destinationArn,value=arn:aws:logs:us-east-1:123456789012:log-group:"+group,
		"op=replace,path=/accessLogSettings/format,value=$context.requestId $context.httpMethod $context.status",
		"op=replace,path=/*/*/logging/loglevel,value=INFO"))

	proxy, err := url.Parse(baseURL)
	require.NoError(t, err)
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxy)}}
	response, err := client.Get("http://" + api.ID + ".execute-api.us-east-1.amazonaws.com/prod/")
	require.NoError(t, err)
	response.Body.Close()
	require.Equal(t, http.StatusOK, response.StatusCode)
	requestID := response.Header.Get("X-Amzn-Requestid")

	var filtered struct {
		Events []struct {
			Message string `json:"message"`
		} `json:"events"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("logs", "filter-log-events", "--log-group-name", group))), &filtered))
	require.Len(t, filtered.Events, 1)
	assert.Equal(t, requestID+" GET 200", filtered.Events[0].Message)
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("logs", "filter-log-events",
		"--log-group-name", "API-Gateway-Execution-Logs_"+api.ID+"/prod", "--filter-pattern", `"Method completed with status: 200"`))), &filtered))
	require.Len(t, filtered.Events, 1)
	assert.Equal(t, "("+requestID+") Method completed with status: 200", filtered.Events[0].Message)

	var metrics struct {
		Metrics []struct {
			MetricName string `json:"MetricName"`
		} `json:"Metrics"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("cloudwatch", "list-metrics", "--namespace", "AWS/ApiGateway",
		"--dimensions", "Name=ApiName,Value="+api.Name, "Name=Stage,Value=prod"))), &metrics))
	var names []string
	for _, m := range metrics.Metrics {
		names = append(names, m.MetricName)
	}
	assert.Subset(t, names, []string{"Count", "4XXError", "5XXError", "Latency", "IntegrationLatency"})
}
