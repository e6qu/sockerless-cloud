package aws_sdk_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/apigateway"
	apigwtypes "github.com/aws/aws-sdk-go-v2/service/apigateway/types"
	"github.com/aws/aws-sdk-go-v2/service/apigatewayv2"
	apigwv2types "github.com/aws/aws-sdk-go-v2/service/apigatewayv2/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// apigwEchoAPI deploys a REST API whose root and {proxy+} resources answer,
// through a MOCK integration, which API, stage, path and resource served the
// request.
func apigwEchoAPI(t *testing.T, c *apigateway.Client, name, stage string) string {
	t.Helper()
	apiID, ids := apigwRestAPI(t, c, "echo-"+name, "/{proxy+}")
	template := fmt.Sprintf(`{"api": "%s", "stage": "$context.stage", "path": "$context.path", "resource": "$context.resourcePath", `+
		`"proxy": "$input.params('proxy')", "domain": "$context.domainName"}`, name)
	for _, resource := range []string{ids["/"], ids["/{proxy+}"]} {
		_, err := c.PutMethod(ctx, &apigateway.PutMethodInput{
			RestApiId: aws.String(apiID), ResourceId: aws.String(resource), HttpMethod: aws.String("ANY"), AuthorizationType: aws.String("NONE"),
		})
		require.NoError(t, err)
		_, err = c.PutIntegration(ctx, &apigateway.PutIntegrationInput{
			RestApiId: aws.String(apiID), ResourceId: aws.String(resource), HttpMethod: aws.String("ANY"), Type: apigwtypes.IntegrationTypeMock,
			RequestTemplates: map[string]string{"application/json": `{"statusCode": 200}`},
		})
		require.NoError(t, err)
		_, err = c.PutMethodResponse(ctx, &apigateway.PutMethodResponseInput{
			RestApiId: aws.String(apiID), ResourceId: aws.String(resource), HttpMethod: aws.String("ANY"), StatusCode: aws.String("200"),
		})
		require.NoError(t, err)
		_, err = c.PutIntegrationResponse(ctx, &apigateway.PutIntegrationResponseInput{
			RestApiId: aws.String(apiID), ResourceId: aws.String(resource), HttpMethod: aws.String("ANY"), StatusCode: aws.String("200"),
			ResponseTemplates: map[string]string{"application/json": template},
		})
		require.NoError(t, err)
	}
	apigwDeploy(t, c, apiID, stage, nil)
	return apiID
}

// apigwCustomDomain creates a Regional custom domain name and returns its
// Regional domain name, the host its DNS alias resolves to.
func apigwCustomDomain(t *testing.T, c *apigatewayv2.Client, name string, mode apigwv2types.RoutingMode) string {
	t.Helper()
	in := &apigatewayv2.CreateDomainNameInput{DomainName: aws.String(name), DomainNameConfigurations: apigwv2RegionalConfig(t, name)}
	if mode != "" {
		in.RoutingMode = mode
	}
	d, err := c.CreateDomainName(ctx, in)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = c.DeleteDomainName(ctx, &apigatewayv2.DeleteDomainNameInput{DomainName: aws.String(name)})
	})
	require.Len(t, d.DomainNameConfigurations, 1)
	return aws.ToString(d.DomainNameConfigurations[0].ApiGatewayDomainName)
}

// apigwDomainInvoke sends a request for a custom domain name to the Regional
// domain name its DNS record aliases, as a client resolving the name does.
func apigwDomainInvoke(t *testing.T, regional, domain, method, path string, header map[string]string) apigwInvocation {
	t.Helper()
	request, err := http.NewRequestWithContext(ctx, method, "http://"+regional+path, nil)
	require.NoError(t, err)
	request.Host = domain
	for k, v := range header {
		request.Header.Set(k, v)
	}
	return apigwDo(t, request)
}

func apigwEchoOf(t *testing.T, inv apigwInvocation) map[string]string {
	t.Helper()
	require.Equal(t, http.StatusOK, inv.status, inv.body)
	var out map[string]string
	require.NoError(t, json.Unmarshal([]byte(inv.body), &out), inv.body)
	return out
}

// TestAPIGateway_CustomDomainServesItsMappings expects a request to a custom
// domain name to reach the stage of the mapping with the longest matching
// path, the empty mapping catching the rest, with the matched path stripped;
// a base path mapping without a stage to take the stage from the path; an
// HTTP API to serve through the domain once its default endpoint is
// disabled; and a domain that matches no mapping to answer 403.
func TestAPIGateway_CustomDomainServesItsMappings(t *testing.T) {
	t.Parallel()
	v1 := apigwClient()
	v2 := apigwv2Client()
	domain := fmt.Sprintf("api-%d.sdk-custom-domains.example.com", time.Now().UnixNano())
	regional := apigwCustomDomain(t, v2, domain, "")

	root := apigwEchoAPI(t, v1, "root", "prod")
	items := apigwEchoAPI(t, v1, "items", "beta")
	staged := apigwEchoAPI(t, v1, "staged", "v2")
	_, err := v1.CreateBasePathMapping(ctx, &apigateway.CreateBasePathMappingInput{
		DomainName: aws.String(domain), BasePath: aws.String("(none)"), RestApiId: aws.String(root), Stage: aws.String("prod"),
	})
	require.NoError(t, err)
	_, err = v1.CreateBasePathMapping(ctx, &apigateway.CreateBasePathMappingInput{
		DomainName: aws.String(domain), BasePath: aws.String("staged"), RestApiId: aws.String(staged),
	})
	require.NoError(t, err)
	_, err = v2.CreateApiMapping(ctx, &apigatewayv2.CreateApiMappingInput{
		DomainName: aws.String(domain), ApiMappingKey: aws.String("orders/v1/items"), ApiId: aws.String(items), Stage: aws.String("beta"),
	})
	require.NoError(t, err)

	httpAPI := apigwv2HTTPAPI(t, v2, "custom-domain", nil)
	integration, err := v2.CreateIntegration(ctx, &apigatewayv2.CreateIntegrationInput{
		ApiId: aws.String(httpAPI), IntegrationType: apigwv2types.IntegrationTypeHttpProxy,
		IntegrationMethod: aws.String("ANY"), IntegrationUri: aws.String(apigwv2Backend(t)), PayloadFormatVersion: aws.String("1.0"),
	})
	require.NoError(t, err)
	apigwv2Route(t, v2, httpAPI, "$default", aws.ToString(integration.IntegrationId), nil)
	_, err = v2.CreateStage(ctx, &apigatewayv2.CreateStageInput{ApiId: aws.String(httpAPI), StageName: aws.String("$default")})
	require.NoError(t, err)
	_, err = v2.UpdateApi(ctx, &apigatewayv2.UpdateApiInput{ApiId: aws.String(httpAPI), DisableExecuteApiEndpoint: aws.Bool(true)})
	require.NoError(t, err)
	_, err = v2.CreateDeployment(ctx, &apigatewayv2.CreateDeploymentInput{ApiId: aws.String(httpAPI), StageName: aws.String("$default")})
	require.NoError(t, err)
	_, err = v2.CreateApiMapping(ctx, &apigatewayv2.CreateApiMappingInput{
		DomainName: aws.String(domain), ApiMappingKey: aws.String("orders"), ApiId: aws.String(httpAPI), Stage: aws.String("$default"),
	})
	require.NoError(t, err)

	catchAll := apigwEchoOf(t, apigwDomainInvoke(t, regional, domain, http.MethodGet, "/customers/7", nil))
	assert.Equal(t, map[string]string{
		"api": "root", "stage": "prod", "path": "/customers/7", "resource": "/{proxy+}", "proxy": "customers/7", "domain": domain,
	}, catchAll, "the empty mapping catches a path no other mapping matches")

	deepest := apigwEchoOf(t, apigwDomainInvoke(t, regional, domain, http.MethodGet, "/orders/v1/items/123", nil))
	assert.Equal(t, "items", deepest["api"], "the longest matching mapping wins")
	assert.Equal(t, "beta", deepest["stage"])
	assert.Equal(t, "123", deepest["proxy"], "API Gateway strips the matched base path")
	assert.Equal(t, "/orders/v1/items/123", deepest["path"], "$context.path is the path the client sent")

	exact := apigwEchoOf(t, apigwDomainInvoke(t, regional, domain, http.MethodGet, "/orders/v1/items", nil))
	assert.Equal(t, "items", exact["api"])
	assert.Equal(t, "/", exact["resource"], "the mapping's own path reaches the root resource")

	fromPath := apigwEchoOf(t, apigwDomainInvoke(t, regional, domain, http.MethodGet, "/staged/v2/hats", nil))
	assert.Equal(t, "staged", fromPath["api"])
	assert.Equal(t, "v2", fromPath["stage"], "a base path mapping without a stage takes it from the path")
	assert.Equal(t, "hats", fromPath["proxy"])

	viaHTTPAPI := apigwDomainInvoke(t, regional, domain, http.MethodGet, "/orders/list?x=1", nil)
	require.Equal(t, http.StatusOK, viaHTTPAPI.status, viaHTTPAPI.body)
	echo := apigwv2Echo(t, viaHTTPAPI)
	assert.Equal(t, "/list", echo["path"], "the HTTP API receives the path within its mapping")
	assert.Equal(t, "x=1", echo["query"])
	disabled := apigwInvoke(t, httpAPI, http.MethodGet, "/list", "", nil)
	assert.Equal(t, http.StatusForbidden, disabled.status, "the default endpoint stays disabled")

	other := fmt.Sprintf("bare-%d.sdk-custom-domains.example.com", time.Now().UnixNano())
	otherRegional := apigwCustomDomain(t, v2, other, "")
	unmapped := apigwDomainInvoke(t, otherRegional, other, http.MethodGet, "/anything", nil)
	assert.Equal(t, http.StatusForbidden, unmapped.status)
	assert.JSONEq(t, `{"message":"Forbidden"}`, unmapped.body)

	edge := fmt.Sprintf("edge-%d.sdk-custom-domains.example.com", time.Now().UnixNano())
	_, err = v1.CreateDomainName(ctx, &apigateway.CreateDomainNameInput{DomainName: aws.String(edge), CertificateArn: aws.String(importELBv2Certificate(t, edge))})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = v1.DeleteDomainName(ctx, &apigateway.DeleteDomainNameInput{DomainName: aws.String(edge)})
	})
	_, err = v2.CreateApiMapping(ctx, &apigatewayv2.CreateApiMappingInput{
		DomainName: aws.String(edge), ApiId: aws.String(httpAPI), Stage: aws.String("$default"),
	})
	var badRequest *apigwv2types.BadRequestException
	require.ErrorAs(t, err, &badRequest, "an HTTP API maps only to a Regional domain name")
}

// TestAPIGatewayV2_CustomDomainRoutingRules expects routing rules to be
// evaluated in priority order before API mappings: header globs, a base
// path condition that strips the path, the Host of a wildcard domain name,
// and a fall back to the mappings when no rule matches; and the rule
// restrictions to be enforced.
func TestAPIGatewayV2_CustomDomainRoutingRules(t *testing.T) {
	t.Parallel()
	v1 := apigwClient()
	v2 := apigwv2Client()
	zone := fmt.Sprintf("rules-%d.sdk-custom-domains.example.com", time.Now().UnixNano())
	domain := "*." + zone
	regional := apigwCustomDomain(t, v2, domain, apigwv2types.RoutingModeRoutingRuleThenApiMapping)

	hello := apigwEchoAPI(t, v1, "hello", "prod")
	shopper := apigwEchoAPI(t, v1, "shopper", "prod")
	tenant := apigwEchoAPI(t, v1, "tenant", "prod")
	fallback := apigwEchoAPI(t, v1, "fallback", "prod")

	rule := func(priority int32, apiID string, strip bool, conditions ...apigwv2types.RoutingRuleCondition) error {
		_, err := v2.CreateRoutingRule(ctx, &apigatewayv2.CreateRoutingRuleInput{
			DomainName: aws.String(domain), Priority: aws.Int32(priority), Conditions: append([]apigwv2types.RoutingRuleCondition{}, conditions...),
			Actions: []apigwv2types.RoutingRuleAction{{InvokeApi: &apigwv2types.RoutingRuleActionInvokeApi{
				ApiId: aws.String(apiID), Stage: aws.String("prod"), StripBasePath: aws.Bool(strip),
			}}},
		})
		return err
	}
	header := func(name, glob string) apigwv2types.RoutingRuleCondition {
		return apigwv2types.RoutingRuleCondition{MatchHeaders: &apigwv2types.RoutingRuleMatchHeaders{
			AnyOf: []apigwv2types.RoutingRuleMatchHeaderValue{{Header: aws.String(name), ValueGlob: aws.String(glob)}},
		}}
	}
	basePath := func(path string) apigwv2types.RoutingRuleCondition {
		return apigwv2types.RoutingRuleCondition{MatchBasePaths: &apigwv2types.RoutingRuleMatchBasePaths{AnyOf: []string{path}}}
	}
	require.NoError(t, rule(10, hello, false, header("Hello", "World")))
	require.NoError(t, rule(50, shopper, true, header("Accept", "*webp*"), header("Pet", "Dog-*"), basePath("PetStoreShopper")))
	require.NoError(t, rule(100, tenant, false, header("Host", "a."+zone)))
	_, err := v2.CreateApiMapping(ctx, &apigatewayv2.CreateApiMappingInput{
		DomainName: aws.String(domain), ApiId: aws.String(fallback), Stage: aws.String("prod"),
	})
	require.NoError(t, err)

	host := "b." + zone
	first := apigwEchoOf(t, apigwDomainInvoke(t, regional, host, http.MethodGet, "/PetStoreShopper/dogs",
		map[string]string{"hello": "World", "Pet": "Dog-Bella", "Accept": "image/webp"}))
	assert.Equal(t, "hello", first["api"], "the lowest priority rule that matches wins")
	assert.Equal(t, "PetStoreShopper/dogs", first["proxy"], "a rule without stripBasePath forwards the whole path")
	assert.Equal(t, host, first["domain"])

	stripped := apigwEchoOf(t, apigwDomainInvoke(t, regional, host, http.MethodGet, "/PetStoreShopper/dogs",
		map[string]string{"Pet": "Dog-Bella", "Accept": "image/webp"}))
	assert.Equal(t, "shopper", stripped["api"])
	assert.Equal(t, "dogs", stripped["proxy"], "stripBasePath removes the matched base path")

	caseSensitive := apigwEchoOf(t, apigwDomainInvoke(t, regional, host, http.MethodGet, "/PetStoreShopper/dogs",
		map[string]string{"Hello": "world", "Pet": "dog-bella", "Accept": "image/webp"}))
	assert.Equal(t, "fallback", caseSensitive["api"], "header glob values match case-sensitively")

	byHost := apigwEchoOf(t, apigwDomainInvoke(t, regional, "a."+zone, http.MethodGet, "/x", nil))
	assert.Equal(t, "tenant", byHost["api"], "a Host condition tells a wildcard domain's subdomains apart")

	mapped := apigwEchoOf(t, apigwDomainInvoke(t, regional, "c."+zone, http.MethodGet, "/x", nil))
	assert.Equal(t, "fallback", mapped["api"], "a request no rule matches falls back to the API mappings")

	var conflict *apigwv2types.ConflictException
	require.ErrorAs(t, rule(10, hello, false), &conflict, "two rules cannot share a priority")
	var badRequest *apigwv2types.BadRequestException
	require.ErrorAs(t, rule(2000000, hello, false), &badRequest, "the priority reaches 1,000,000 at most")
	require.ErrorAs(t, rule(20, hello, false, header("Authorization", "*")), &badRequest, "Authorization is not a condition header")
	require.ErrorAs(t, rule(20, hello, false, header("X-Version", "a*b")), &badRequest, "a wildcard sits only at a glob's ends")
	require.ErrorAs(t, rule(20, hello, false, header("A", "1"), header("B", "2"), header("C", "3")), &badRequest, "at most two header conditions")
	var notFound *apigwv2types.NotFoundException
	require.ErrorAs(t, rule(20, "nosuchapi1", false), &notFound, "a rule invokes an API that exists")

	mappingsOnly := fmt.Sprintf("mappings-%d.sdk-custom-domains.example.com", time.Now().UnixNano())
	apigwCustomDomain(t, v2, mappingsOnly, "")
	_, err = v2.CreateRoutingRule(ctx, &apigatewayv2.CreateRoutingRuleInput{
		DomainName: aws.String(mappingsOnly), Priority: aws.Int32(1), Conditions: []apigwv2types.RoutingRuleCondition{},
		Actions: []apigwv2types.RoutingRuleAction{{InvokeApi: &apigwv2types.RoutingRuleActionInvokeApi{ApiId: aws.String(hello), Stage: aws.String("prod")}}},
	})
	require.ErrorAs(t, err, &badRequest, "an API_MAPPING_ONLY domain name takes no routing rule")
}
