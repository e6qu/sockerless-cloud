package aws_sdk_test

import (
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/apigatewayv2"
	apigwv2types "github.com/aws/aws-sdk-go-v2/service/apigatewayv2/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// apigwv2PetStore is an OpenAPI 3.0 definition in the shape the HTTP API
// import page shows: HTTP proxy integrations, one shared through
// components.x-amazon-apigateway-integrations, a $default route, a JWT
// authorizer found through openIdConnectUrl, IAM authorization and CORS.
func apigwv2PetStore(backend, issuer string) string {
	return `{
  "openapi": "3.0.1",
  "info": {"title": "Example Pet Store", "description": "A Pet Store API.", "version": "1.0"},
  "servers": [{"url": "https://example.com/{basePath}", "variables": {"basePath": {"default": "v1/shop"}}}],
  "x-amazon-apigateway-importexport-version": "1.0",
  "paths": {
    "/pets": {
      "get": {
        "operationId": "ListPets",
        "x-amazon-apigateway-integration": {"$ref": "#/components/x-amazon-apigateway-integrations/petstore"}
      },
      "post": {
        "requestBody": {"content": {"application/json": {"schema": {"type": "object"}}}},
        "security": [{"signed": []}],
        "x-amazon-apigateway-integration": {"$ref": "#/components/x-amazon-apigateway-integrations/petstore"}
      }
    },
    "/pets/{petId}": {
      "get": {
        "parameters": [{"name": "petId", "in": "path", "required": true, "schema": {"type": "string"}}],
        "security": [{"oidc": ["read"]}],
        "x-amazon-apigateway-integration": {
          "type": "HTTP_PROXY", "httpMethod": "GET", "uri": "` + backend + `/pets/{petId}", "payloadFormatVersion": 1.0,
          "requestParameters": {"overwrite:header.x-account": "${AWS::AccountId}"}
        }
      }
    },
    "/$default": {
      "x-amazon-apigateway-any-method": {
        "isDefaultRoute": true,
        "x-amazon-apigateway-integration": {"type": "HTTP_PROXY", "httpMethod": "ANY", "uri": "` + backend + `", "payloadFormatVersion": 1.0}
      }
    }
  },
  "components": {
    "securitySchemes": {
      "oidc": {
        "type": "openIdConnect",
        "openIdConnectUrl": "` + issuer + `/.well-known/openid-configuration",
        "x-amazon-apigateway-authorizer": {"type": "jwt", "jwtConfiguration": {"audience": ["my-app"]}, "identitySource": "$request.header.Authorization"}
      },
      "signed": {"type": "apiKey", "name": "Authorization", "in": "header", "x-amazon-apigateway-authtype": "awsSigv4"}
    },
    "x-amazon-apigateway-integrations": {
      "petstore": {"type": "http_proxy", "httpMethod": "ANY", "uri": "` + backend + `/pets", "payloadFormatVersion": "1.0"}
    }
  },
  "x-amazon-apigateway-cors": {"allowOrigins": ["https://app.example.com"], "allowMethods": ["GET", "POST"], "maxAge": 60}
}`
}

func apigwv2RouteKeys(t *testing.T, c *apigatewayv2.Client, apiID string) map[string]apigwv2types.Route {
	t.Helper()
	routes, err := c.GetRoutes(ctx, &apigatewayv2.GetRoutesInput{ApiId: aws.String(apiID)})
	require.NoError(t, err)
	out := map[string]apigwv2types.Route{}
	for _, rt := range routes.Items {
		out[aws.ToString(rt.RouteKey)] = rt
	}
	return out
}

// TestAPIGatewayV2_ImportBuildsTheAPI imports an OpenAPI 3.0 definition,
// serves what it built, exports it and imports the export into an identical
// API, and reimports a smaller definition over the first.
func TestAPIGatewayV2_ImportBuildsTheAPI(t *testing.T) {
	t.Parallel()
	backend := apigwv2Backend(t)
	issuer := newAPIGWv2Issuer(t)
	c := apigwv2Client()

	imported, err := c.ImportApi(ctx, &apigatewayv2.ImportApiInput{Body: aws.String(apigwv2PetStore(backend, issuer.url)), Basepath: aws.String("prepend")})
	require.NoError(t, err)
	apiID := aws.ToString(imported.ApiId)
	t.Cleanup(func() { _, _ = c.DeleteApi(ctx, &apigatewayv2.DeleteApiInput{ApiId: aws.String(apiID)}) })
	assert.Equal(t, "Example Pet Store", aws.ToString(imported.Name))
	assert.Equal(t, "A Pet Store API.", aws.ToString(imported.Description))
	assert.Equal(t, "1.0", aws.ToString(imported.Version))
	assert.Equal(t, []string{"https://app.example.com"}, imported.CorsConfiguration.AllowOrigins)
	require.Len(t, imported.ImportInfo, 1, "HTTP APIs ignore a requestBody: %v", imported.ImportInfo)
	assert.Contains(t, imported.ImportInfo[0], "requestBody")

	routes := apigwv2RouteKeys(t, c, apiID)
	require.Len(t, routes, 4, "basepath=prepend puts the servers path before each route")
	for _, key := range []string{"GET /v1/shop/pets", "POST /v1/shop/pets", "GET /v1/shop/pets/{petId}", "$default"} {
		require.Contains(t, routes, key)
	}
	assert.Equal(t, "ListPets", aws.ToString(routes["GET /v1/shop/pets"].OperationName))
	assert.Equal(t, aws.ToString(routes["GET /v1/shop/pets"].Target), aws.ToString(routes["POST /v1/shop/pets"].Target),
		"routes that reference one component integration share it")
	assert.Equal(t, apigwv2types.AuthorizationTypeAwsIam, routes["POST /v1/shop/pets"].AuthorizationType)
	assert.Equal(t, apigwv2types.AuthorizationTypeJwt, routes["GET /v1/shop/pets/{petId}"].AuthorizationType)
	assert.Equal(t, []string{"read"}, routes["GET /v1/shop/pets/{petId}"].AuthorizationScopes)
	authorizer, err := c.GetAuthorizer(ctx, &apigatewayv2.GetAuthorizerInput{ApiId: aws.String(apiID), AuthorizerId: routes["GET /v1/shop/pets/{petId}"].AuthorizerId})
	require.NoError(t, err)
	assert.Equal(t, "oidc", aws.ToString(authorizer.Name))
	assert.Equal(t, issuer.url, aws.ToString(authorizer.JwtConfiguration.Issuer), "openIdConnectUrl names the issuer")
	integrations, err := c.GetIntegrations(ctx, &apigatewayv2.GetIntegrationsInput{ApiId: aws.String(apiID)})
	require.NoError(t, err)
	require.Len(t, integrations.Items, 3)
	for _, it := range integrations.Items {
		if strings.HasSuffix(aws.ToString(it.IntegrationUri), "/{petId}") {
			assert.Equal(t, "123456789012", it.RequestParameters["overwrite:header.x-account"], "the import resolves ${AWS::AccountId}")
		}
	}

	_, err = c.CreateStage(ctx, &apigatewayv2.CreateStageInput{ApiId: aws.String(apiID), StageName: aws.String("$default"), AutoDeploy: aws.Bool(true)})
	require.NoError(t, err)
	listed := apigwInvoke(t, apiID, http.MethodGet, "/v1/shop/pets", "", map[string]string{"Origin": "https://app.example.com"})
	require.Equal(t, http.StatusOK, listed.status, listed.body)
	assert.Equal(t, "/pets", apigwv2Echo(t, listed)["path"])
	assert.Equal(t, "https://app.example.com", listed.header.Get("Access-Control-Allow-Origin"))
	assert.Equal(t, http.StatusUnauthorized, apigwInvoke(t, apiID, http.MethodGet, "/v1/shop/pets/3", "", nil).status)
	assert.Equal(t, http.StatusForbidden, apigwInvoke(t, apiID, http.MethodPost, "/v1/shop/pets", "{}", nil).status)
	assert.Equal(t, "/elsewhere", apigwv2Echo(t, apigwInvoke(t, apiID, http.MethodGet, "/elsewhere", "", nil))["path"])

	exported, err := c.ExportApi(ctx, &apigatewayv2.ExportApiInput{ApiId: aws.String(apiID), Specification: aws.String("OAS30"), OutputType: aws.String("YAML")})
	require.NoError(t, err)
	var definition map[string]any
	require.NoError(t, yaml.Unmarshal(exported.Body, &definition))
	assert.Equal(t, "1.0", definition["x-amazon-apigateway-importexport-version"])
	copied, err := c.ImportApi(ctx, &apigatewayv2.ImportApiInput{Body: aws.String(string(exported.Body))})
	require.NoError(t, err)
	copyID := aws.ToString(copied.ApiId)
	t.Cleanup(func() { _, _ = c.DeleteApi(ctx, &apigatewayv2.DeleteApiInput{ApiId: aws.String(copyID)}) })
	copiedRoutes := apigwv2RouteKeys(t, c, copyID)
	keys := func(m map[string]apigwv2types.Route) []string {
		out := make([]string, 0, len(m))
		for k, rt := range m {
			out = append(out, k+" "+string(rt.AuthorizationType)+" "+strings.Join(rt.AuthorizationScopes, ","))
		}
		sort.Strings(out)
		return out
	}
	assert.Equal(t, keys(routes), keys(copiedRoutes), "importing an export builds an identical API")
	assert.Equal(t, imported.CorsConfiguration, copied.CorsConfiguration)

	plain, err := c.ExportApi(ctx, &apigatewayv2.ExportApiInput{ApiId: aws.String(apiID), Specification: aws.String("OAS30"), OutputType: aws.String("JSON"), IncludeExtensions: aws.Bool(false)})
	require.NoError(t, err)
	assert.NotContains(t, string(plain.Body), "x-amazon-apigateway")
	var plainDoc struct {
		Paths map[string]map[string]any `json:"paths"`
	}
	require.NoError(t, json.Unmarshal(plain.Body, &plainDoc))
	assert.Contains(t, plainDoc.Paths, "/v1/shop/pets/{petId}")

	_, err = c.ReimportApi(ctx, &apigatewayv2.ReimportApiInput{ApiId: aws.String(apiID), Body: aws.String(`{
  "openapi": "3.0.1", "info": {"title": "Smaller", "version": "2"},
  "paths": {"/only": {"get": {"x-amazon-apigateway-integration": {"type": "HTTP_PROXY", "httpMethod": "GET", "uri": "` + backend + `/only", "payloadFormatVersion": "1.0"}}}}
}`)})
	require.NoError(t, err)
	assert.Equal(t, []string{"GET /only"}, func() []string {
		var out []string
		for k := range apigwv2RouteKeys(t, c, apiID) {
			out = append(out, k)
		}
		return out
	}(), "a reimport replaces the definition")
	assert.Equal(t, "/only", apigwv2Echo(t, apigwInvoke(t, apiID, http.MethodGet, "/only", "", nil))["path"],
		"the automatic stage redeploys the reimported definition")
	assert.Equal(t, http.StatusNotFound, apigwInvoke(t, apiID, http.MethodGet, "/v1/shop/pets", "", nil).status)
}

// TestAPIGatewayV2_ImportRefusesWhatHTTPAPIsCannotServe covers the import's
// errors and warnings: an OpenAPI 2.0 document, an operation with two
// security requirements, and an integration type HTTP APIs lack, which only
// failOnWarnings turns into a refusal.
func TestAPIGatewayV2_ImportRefusesWhatHTTPAPIsCannotServe(t *testing.T) {
	t.Parallel()
	c := apigwv2Client()
	var badRequest *apigwv2types.BadRequestException

	_, err := c.ImportApi(ctx, &apigatewayv2.ImportApiInput{Body: aws.String(`{"swagger": "2.0", "info": {"title": "My API", "version": "1.0"}, "paths": {}}`)})
	require.ErrorAs(t, err, &badRequest, "HTTP APIs support only OpenAPI 3.0")

	_, err = c.ImportApi(ctx, &apigatewayv2.ImportApiInput{Body: aws.String(`{
  "openapi": "3.0.1", "info": {"title": "two", "version": "1"},
  "paths": {"/x": {"get": {"security": [{"a": []}, {"b": []}]}}},
  "components": {"securitySchemes": {
    "a": {"type": "apiKey", "name": "Authorization", "in": "header", "x-amazon-apigateway-authtype": "awsSigv4"},
    "b": {"type": "apiKey", "name": "Authorization", "in": "header", "x-amazon-apigateway-authtype": "awsSigv4"}}}
}`)})
	require.ErrorAs(t, err, &badRequest, "an operation has one security requirement at most")

	unsupported := `{
  "openapi": "3.0.1", "info": {"title": "warned", "version": "1"},
  "paths": {"/x": {"get": {"x-amazon-apigateway-integration": {"type": "AWS", "httpMethod": "POST", "uri": "arn:aws:lambda:us-east-1:123456789012:function:HelloWorld", "payloadFormatVersion": "1.0"}}}}
}`
	_, err = c.ImportApi(ctx, &apigatewayv2.ImportApiInput{Body: aws.String(unsupported), FailOnWarnings: aws.Bool(true)})
	require.ErrorAs(t, err, &badRequest, "failOnWarnings rolls the import back")
	warned, err := c.ImportApi(ctx, &apigatewayv2.ImportApiInput{Body: aws.String(unsupported)})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = c.DeleteApi(ctx, &apigatewayv2.DeleteApiInput{ApiId: warned.ApiId}) })
	require.Len(t, warned.Warnings, 1)
	assert.Contains(t, warned.Warnings[0], "AWS")
	routes := apigwv2RouteKeys(t, c, aws.ToString(warned.ApiId))
	require.Contains(t, routes, "GET /x")
	assert.Empty(t, aws.ToString(routes["GET /x"].Target), "the route keeps no integration it cannot serve")
}
