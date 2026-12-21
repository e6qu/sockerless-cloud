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

// TestAPIGatewayExecuteLimitsCLI validates a request body against its model
// with test-invoke-method, and throttles a deployed method by the stage's
// method setting.
func TestAPIGatewayExecuteLimitsCLI(t *testing.T) {
	t.Parallel()
	var api struct {
		ID             string `json:"id"`
		RootResourceID string `json:"rootResourceId"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigateway", "create-rest-api", "--name", uniquename.New("cli-limits")))), &api))
	t.Cleanup(func() { runCLIIgnore(awsCLI("apigateway", "delete-rest-api", "--rest-api-id", api.ID)) })
	var res, validator struct {
		ID string `json:"id"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigateway", "create-resource", "--rest-api-id", api.ID,
		"--parent-id", api.RootResourceID, "--path-part", "orders"))), &res))
	runCLI(t, awsCLI("apigateway", "create-model", "--rest-api-id", api.ID, "--name", "Order", "--content-type", "application/json",
		"--schema", `{"type": "object", "required": ["quantity"], "properties": {"quantity": {"type": "integer", "minimum": 1}}}`))
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigateway", "create-request-validator", "--rest-api-id", api.ID,
		"--name", "body", "--validate-request-body"))), &validator))
	runCLI(t, awsCLI("apigateway", "put-method", "--rest-api-id", api.ID, "--resource-id", res.ID, "--http-method", "POST",
		"--authorization-type", "NONE", "--request-validator-id", validator.ID, "--request-models", `{"application/json":"Order"}`))
	runCLI(t, awsCLI("apigateway", "put-integration", "--rest-api-id", api.ID, "--resource-id", res.ID,
		"--http-method", "POST", "--type", "MOCK", "--request-templates", `{"application/json":"{\"statusCode\": 200}"}`))
	runCLI(t, awsCLI("apigateway", "put-method-response", "--rest-api-id", api.ID, "--resource-id", res.ID,
		"--http-method", "POST", "--status-code", "200"))
	runCLI(t, awsCLI("apigateway", "put-integration-response", "--rest-api-id", api.ID, "--resource-id", res.ID,
		"--http-method", "POST", "--status-code", "200", "--response-templates", `{"application/json":"{\"accepted\": true}"}`))

	var invoked struct {
		Status int    `json:"status"`
		Body   string `json:"body"`
	}
	testInvoke := func(body string) {
		t.Helper()
		require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigateway", "test-invoke-method", "--rest-api-id", api.ID,
			"--resource-id", res.ID, "--http-method", "POST", "--path-with-query-string", "/orders",
			"--headers", "Content-Type=application/json", "--body", body))), &invoked))
	}
	testInvoke(`{"quantity": 3}`)
	assert.Equal(t, 200, invoked.Status, invoked.Body)
	assert.JSONEq(t, `{"accepted": true}`, invoked.Body)
	testInvoke(`{"quantity": 0}`)
	assert.Equal(t, 400, invoked.Status)
	assert.JSONEq(t, `{"message": "Invalid request body"}`, invoked.Body)

	runCLI(t, awsCLI("apigateway", "create-deployment", "--rest-api-id", api.ID, "--stage-name", "prod"))
	runCLI(t, awsCLI("apigateway", "update-stage", "--rest-api-id", api.ID, "--stage-name", "prod", "--patch-operations",
		"op=replace,path=/~1orders/POST/throttling/burstLimit,value=1", "op=replace,path=/~1orders/POST/throttling/rateLimit,value=0.001"))
	proxy, err := url.Parse(baseURL)
	require.NoError(t, err)
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxy)}}
	post := func() int {
		t.Helper()
		request, err := http.NewRequest(http.MethodPost, "http://"+api.ID+".execute-api.us-east-1.amazonaws.com/prod/orders", http.NoBody)
		require.NoError(t, err)
		request.Header.Set("Content-Type", "text/plain")
		response, err := client.Do(request)
		require.NoError(t, err)
		response.Body.Close()
		return response.StatusCode
	}
	require.Equal(t, http.StatusOK, post())
	assert.Equal(t, http.StatusTooManyRequests, post(), "the method's burst of 1 admits one request")
}
