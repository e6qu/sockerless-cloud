package apigatewayprivateapi_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/e6qu/sockerless-cloud/simulator-aws/terraform-tests/internal/tfsim"
	"github.com/stretchr/testify/require"
)

// TestAPIGatewayPrivateAPITerraform applies an interface VPC endpoint for
// execute-api and a private REST API associated with it, with a resource
// policy admitting only that endpoint. The deployed stage answers on the
// API's Route 53 alias and on the endpoint's Regional DNS name, reporting
// the endpoint in $context.identity.vpceId, and the API's default endpoint
// refuses every caller. A private custom domain name maps the stage, and a
// domain name access association with the endpoint, named by the two, lets
// the endpoint invoke it.
func TestAPIGatewayPrivateAPITerraform(t *testing.T) {
	env := tfsim.Start(t, ".")
	env.Terraform(t, "init")
	env.Terraform(t, "apply", "-auto-approve")
	var outputs map[string]struct {
		Value string `json:"value"`
	}
	require.NoError(t, json.Unmarshal(env.Terraform(t, "output", "-json"), &outputs))
	apiID, vpceID := outputs["api_id"].Value, outputs["vpce_id"].Value

	// The invoke hosts are the API's and the endpoint's DNS names; the
	// simulator is the proxy coordinate that reaches them, over plain HTTP.
	proxy, err := url.Parse(env.BaseURL)
	require.NoError(t, err)
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxy)}}
	get := func(host string, header map[string]string) (int, string) {
		t.Helper()
		request, err := http.NewRequest(http.MethodGet, "http://"+host+"/"+outputs["stage"].Value, nil)
		require.NoError(t, err)
		for k, v := range header {
			request.Header.Set(k, v)
		}
		response, err := client.Do(request)
		require.NoError(t, err)
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		require.NoError(t, err)
		return response.StatusCode, string(body)
	}
	want := `{"vpce":"` + vpceID + `","stage":"prod"}`
	status, body := get(apiID+"-"+vpceID+".execute-api.us-east-1.amazonaws.com", nil)
	require.Equal(t, http.StatusOK, status, body)
	require.JSONEq(t, want, body)
	status, body = get(outputs["vpce_dns_name"].Value, map[string]string{"x-apigw-api-id": apiID})
	require.Equal(t, http.StatusOK, status, body)
	require.JSONEq(t, want, body)
	status, body = get(apiID+".execute-api.us-east-1.amazonaws.com", nil)
	require.Equal(t, http.StatusForbidden, status, body)

	domainARN := outputs["domain_name_arn"].Value
	require.Regexp(t, `^arn:aws:apigateway:us-east-1:\d{12}:/domainnames/orders\.private-api\.example\.test\+[a-z0-9]+$`, domainARN)
	require.Equal(t, strings.Replace(domainARN, ":/domainnames/", ":/domainnameaccessassociations/domainname/", 1)+"/vpcesource/"+vpceID,
		outputs["access_association_arn"].Value, "an access association is named by its domain name and its endpoint")

	env.Terraform(t, "plan", "-detailed-exitcode")
}
