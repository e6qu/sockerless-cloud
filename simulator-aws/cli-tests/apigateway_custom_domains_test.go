package aws_cli_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAPIGatewayCustomDomainCLI maps a REST API stage to a custom domain
// name with create-api-mapping, routes to it with a routing rule on a
// header, and calls the domain: the mapping strips its path, the rule
// matches before the mappings, and a path neither matches answers 403.
func TestAPIGatewayCustomDomainCLI(t *testing.T) {
	t.Parallel()
	var api struct {
		ID             string `json:"id"`
		RootResourceID string `json:"rootResourceId"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigateway", "create-rest-api", "--name", uniquename.New("cli-domain")))), &api))
	t.Cleanup(func() { runCLIIgnore(awsCLI("apigateway", "delete-rest-api", "--rest-api-id", api.ID)) })
	var res struct {
		ID string `json:"id"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigateway", "create-resource", "--rest-api-id", api.ID,
		"--parent-id", api.RootResourceID, "--path-part", "{name}"))), &res))
	runCLI(t, awsCLI("apigateway", "put-method", "--rest-api-id", api.ID, "--resource-id", res.ID,
		"--http-method", "GET", "--authorization-type", "NONE"))
	runCLI(t, awsCLI("apigateway", "put-integration", "--rest-api-id", api.ID, "--resource-id", res.ID,
		"--http-method", "GET", "--type", "MOCK", "--request-templates", `{"application/json":"{\"statusCode\": 200}"}`))
	runCLI(t, awsCLI("apigateway", "put-method-response", "--rest-api-id", api.ID, "--resource-id", res.ID,
		"--http-method", "GET", "--status-code", "200"))
	runCLI(t, awsCLI("apigateway", "put-integration-response", "--rest-api-id", api.ID, "--resource-id", res.ID,
		"--http-method", "GET", "--status-code", "200", "--response-templates",
		`{"application/json":"{\"hello\": \"$input.params('name')\", \"path\": \"$context.path\", \"domain\": \"$context.domainName\"}"}`))
	runCLI(t, awsCLI("apigateway", "create-deployment", "--rest-api-id", api.ID, "--stage-name", "prod"))

	domain := fmt.Sprintf("cli-%d.cli-custom-domains.example.com", time.Now().UnixNano())
	runCLI(t, awsCLI("apigatewayv2", "create-domain-name", "--domain-name", domain,
		"--domain-name-configurations", "EndpointType=REGIONAL,CertificateArn="+importELBv2CertificateCLI(t, domain),
		"--routing-mode", "ROUTING_RULE_THEN_API_MAPPING"))
	t.Cleanup(func() { runCLIIgnore(awsCLI("apigatewayv2", "delete-domain-name", "--domain-name", domain)) })
	runCLI(t, awsCLI("apigatewayv2", "create-api-mapping", "--domain-name", domain,
		"--api-id", api.ID, "--stage", "prod", "--api-mapping-key", "people"))

	var rule struct {
		RoutingRuleID string `json:"RoutingRuleId"`
		Priority      int    `json:"Priority"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigatewayv2", "create-routing-rule", "--domain-name", domain,
		"--priority", "10",
		"--conditions", `[{"MatchHeaders":{"AnyOf":[{"Header":"x-tenant","ValueGlob":"blue*"}]}}]`,
		"--actions", fmt.Sprintf(`[{"InvokeApi":{"ApiId":"%s","Stage":"prod"}}]`, api.ID)))), &rule))
	require.NotEmpty(t, rule.RoutingRuleID)
	assert.Equal(t, 10, rule.Priority)
	assert.Contains(t, runCLI(t, awsCLI("apigatewayv2", "list-routing-rules", "--domain-name", domain)), rule.RoutingRuleID)
	assert.Contains(t, runCLI(t, awsCLI("apigatewayv2", "get-routing-rule", "--domain-name", domain,
		"--routing-rule-id", rule.RoutingRuleID)), `"blue*"`)

	proxy, err := url.Parse(baseURL)
	require.NoError(t, err)
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxy)}}
	call := func(path, tenant string) (int, string) {
		t.Helper()
		request, err := http.NewRequest(http.MethodGet, "http://"+domain+path, nil)
		require.NoError(t, err)
		if tenant != "" {
			request.Header.Set("X-Tenant", tenant)
		}
		response, err := client.Do(request)
		require.NoError(t, err)
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		require.NoError(t, err)
		return response.StatusCode, string(body)
	}

	status, body := call("/people/ada", "")
	require.Equal(t, http.StatusOK, status, body)
	assert.JSONEq(t, `{"hello":"ada","path":"/people/ada","domain":"`+domain+`"}`, body)

	status, body = call("/grace", "blue-team")
	require.Equal(t, http.StatusOK, status, body)
	assert.JSONEq(t, `{"hello":"grace","path":"/grace","domain":"`+domain+`"}`, body)

	status, _ = call("/grace", "")
	assert.Equal(t, http.StatusForbidden, status, "no rule matches and no mapping is empty")

	runCLI(t, awsCLI("apigatewayv2", "delete-routing-rule", "--domain-name", domain, "--routing-rule-id", rule.RoutingRuleID))
	status, _ = call("/grace", "blue-team")
	assert.Equal(t, http.StatusForbidden, status, "the deleted rule routes nothing")
}
