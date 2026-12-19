package azure_cli_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os/exec"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAPIMGatewayCLI configures an API Management service through `az rest`
// and calls its gatewayUrl as `az rest` does any URL: the gateway checks the
// subscription key, runs the global and API policies and forwards to the
// API's backend.
func TestAPIMGatewayCLI(t *testing.T) {
	t.Parallel()
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"path": r.URL.Path, "query": r.URL.RawQuery, "global": r.Header.Get("X-Global"), "op": r.Header.Get("X-Op"), "body": string(body),
		})
	}))
	t.Cleanup(backend.Close)

	const apiVersion = "?api-version=2022-08-01"
	svc := fmt.Sprintf("%s/subscriptions/%s/resourceGroups/%s/providers/Microsoft.ApiManagement/service/%s",
		baseURL, subscriptionID, resourceGroup, "cli-apim-gw")
	var created struct {
		Properties struct {
			GatewayURL string `json:"gatewayUrl"`
		} `json:"properties"`
	}
	parseJSON(t, runCLI(t, azRest("PUT", svc+apiVersion,
		`{"location":"eastus","sku":{"name":"Developer","capacity":1},"properties":{"publisherEmail":"ops@example.com","publisherName":"Ops"}}`)), &created)
	gateway, err := url.Parse(created.Properties.GatewayURL)
	require.NoError(t, err)

	api := svc + "/apis/orders"
	runCLI(t, azRest("PUT", api+apiVersion, fmt.Sprintf(
		`{"properties":{"displayName":"Orders","path":"orders","serviceUrl":%q,"protocols":["http","https"],"subscriptionRequired":true}}`, backend.URL+"/svc")))
	runCLI(t, azRest("PUT", api+"/operations/get-order"+apiVersion,
		`{"properties":{"displayName":"Get order","method":"GET","urlTemplate":"/{orderId}","templateParameters":[{"name":"orderId","type":"string","required":true}]}}`))

	policy := func(path, value string) {
		body, err := json.Marshal(map[string]any{"properties": map[string]string{"format": "rawxml", "value": value}})
		require.NoError(t, err)
		runCLI(t, azRest("PUT", path+"/policies/policy"+apiVersion, string(body)))
	}
	policy(svc, `<policies><inbound><set-header name="X-Global" exists-action="override"><value>@(context.Deployment.ServiceName)</value></set-header></inbound><backend><forward-request timeout="30" /></backend><outbound /><on-error /></policies>`)
	policy(api+"/operations/get-order", `<policies><inbound><base /><set-header name="X-Op" exists-action="override"><value>@(context.Operation.Id + ":" + context.Request.MatchedParameters["orderId"])</value></set-header></inbound></policies>`)
	if out := runCLI(t, azRest("GET", svc+"/policies"+apiVersion, "")); !assert.Contains(t, out, "X-Global") {
		return
	}

	runCLI(t, azRest("PUT", svc+"/subscriptions/orders-sub"+apiVersion, `{"properties":{"displayName":"Orders","scope":"/apis/orders"}}`))
	var secrets struct {
		PrimaryKey string `json:"primaryKey"`
	}
	parseJSON(t, runCLI(t, azRest("POST", svc+"/subscriptions/orders-sub/listSecrets"+apiVersion, "")), &secrets)
	require.NotEmpty(t, secrets.PrimaryKey)

	// The gateway is Host-routed; the CLI dials the loopback base URL and
	// carries the gatewayUrl's host.
	call := func(path string, headers ...string) *exec.Cmd {
		return azRest("GET", baseURL+path, "", append([]string{"--skip-authorization-header", "--headers", "Host=" + gateway.Host}, headers...)...)
	}

	failure := runCLIExpectFailure(t, call("/orders/42"))
	assert.Contains(t, failure, "Access denied due to missing subscription key.")

	var echo map[string]string
	parseJSON(t, runCLI(t, call("/orders/42?expand=lines", "Ocp-Apim-Subscription-Key="+secrets.PrimaryKey)), &echo)
	assert.Equal(t, "/svc/42", echo["path"])
	assert.Equal(t, "expand=lines", echo["query"])
	assert.Equal(t, "cli-apim-gw", echo["global"])
	assert.Equal(t, "get-order:42", echo["op"])

	failure = runCLIExpectFailure(t, call("/orders", "Ocp-Apim-Subscription-Key="+secrets.PrimaryKey))
	assert.Contains(t, failure, "Resource not found")

	runCLI(t, azRest("DELETE", svc+"/policies/policy"+apiVersion, ""))
	runCLIExpectFailure(t, azRest("GET", svc+"/policies/policy"+apiVersion, ""))
}
