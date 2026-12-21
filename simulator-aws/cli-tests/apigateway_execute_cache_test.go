package aws_cli_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAPIGatewayExecuteCacheCLI provisions a stage cache with update-stage,
// sees a deployed GET method answered from it, and empties it with
// flush-stage-cache.
func TestAPIGatewayExecuteCacheCLI(t *testing.T) {
	t.Parallel()
	var api struct {
		ID             string `json:"id"`
		RootResourceID string `json:"rootResourceId"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigateway", "create-rest-api", "--name", uniquename.New("cli-cache")))), &api))
	t.Cleanup(func() { runCLIIgnore(awsCLI("apigateway", "delete-rest-api", "--rest-api-id", api.ID)) })
	var res struct {
		ID string `json:"id"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigateway", "create-resource", "--rest-api-id", api.ID,
		"--parent-id", api.RootResourceID, "--path-part", "pets"))), &res))
	runCLI(t, awsCLI("apigateway", "put-method", "--rest-api-id", api.ID, "--resource-id", res.ID, "--http-method", "GET",
		"--authorization-type", "NONE"))
	runCLI(t, awsCLI("apigateway", "put-integration", "--rest-api-id", api.ID, "--resource-id", res.ID,
		"--http-method", "GET", "--type", "MOCK", "--request-templates", `{"application/json":"{\"statusCode\": 200}"}`))
	runCLI(t, awsCLI("apigateway", "put-method-response", "--rest-api-id", api.ID, "--resource-id", res.ID,
		"--http-method", "GET", "--status-code", "200"))
	runCLI(t, awsCLI("apigateway", "put-integration-response", "--rest-api-id", api.ID, "--resource-id", res.ID,
		"--http-method", "GET", "--status-code", "200", "--response-templates", `{"application/json":"{\"request\": \"$context.requestId\"}"}`))
	runCLI(t, awsCLI("apigateway", "create-deployment", "--rest-api-id", api.ID, "--stage-name", "prod"))
	runCLI(t, awsCLI("apigateway", "update-stage", "--rest-api-id", api.ID, "--stage-name", "prod", "--patch-operations",
		"op=replace,path=/cacheClusterEnabled,value=true", "op=replace,path=/cacheClusterSize,value=0.5",
		"op=replace,path=/*/*/caching/enabled,value=true"))
	for {
		var stage struct {
			CacheClusterStatus string `json:"cacheClusterStatus"`
		}
		require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigateway", "get-stage", "--rest-api-id", api.ID, "--stage-name", "prod"))), &stage))
		if stage.CacheClusterStatus == "AVAILABLE" {
			break
		}
		require.Equal(t, "CREATE_IN_PROGRESS", stage.CacheClusterStatus)
		time.Sleep(200 * time.Millisecond)
	}

	proxy, err := url.Parse(baseURL)
	require.NoError(t, err)
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxy)}}
	get := func() string {
		t.Helper()
		response, err := client.Get("http://" + api.ID + ".execute-api.us-east-1.amazonaws.com/prod/pets")
		require.NoError(t, err)
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, response.StatusCode, string(body))
		return string(body)
	}
	first := get()
	assert.Equal(t, first, get(), "the stage cache answers the repeated request")
	runCLI(t, awsCLI("apigateway", "flush-stage-cache", "--rest-api-id", api.ID, "--stage-name", "prod"))
	assert.NotEqual(t, first, get(), "flush-stage-cache empties the cache")
}
