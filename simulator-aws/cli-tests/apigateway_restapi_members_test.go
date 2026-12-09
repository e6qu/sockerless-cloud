package aws_cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

type apigwCLIRestApi struct {
	Id                    string
	RootResourceId        string
	ApiKeySource          string
	BinaryMediaTypes      []string
	EndpointConfiguration struct {
		Types          []string
		IpAddressType  string
		VpcEndpointIds []string
	}
}

func TestAPIGateway_RestApiMembers_CLI(t *testing.T) {
	t.Parallel()
	var api apigwCLIRestApi
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigateway", "create-rest-api", "--name", "cli-members",
		"--endpoint-configuration", "types=REGIONAL", "--binary-media-types", "image/png", "--api-key-source", "AUTHORIZER",
		"--output", "json"))), &api))
	t.Cleanup(func() { runCLIIgnore(awsCLI("apigateway", "delete-rest-api", "--rest-api-id", api.Id)) })
	require.Equal(t, []string{"REGIONAL"}, api.EndpointConfiguration.Types)
	require.Equal(t, "ipv4", api.EndpointConfiguration.IpAddressType)
	require.Equal(t, []string{"image/png"}, api.BinaryMediaTypes)
	require.Equal(t, "AUTHORIZER", api.ApiKeySource)

	var updated apigwCLIRestApi
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigateway", "update-rest-api", "--rest-api-id", api.Id,
		"--patch-operations", "op=replace,path=/endpointConfiguration/types/REGIONAL,value=PRIVATE",
		"op=add,path=/endpointConfiguration/vpcEndpointIds,value=vpce-0123456789abcdef0",
		"--output", "json"))), &updated))
	require.Equal(t, []string{"PRIVATE"}, updated.EndpointConfiguration.Types)
	require.Equal(t, "dualstack", updated.EndpointConfiguration.IpAddressType)
	require.Equal(t, []string{"vpce-0123456789abcdef0"}, updated.EndpointConfiguration.VpcEndpointIds)

	refused := runCLIExpectError(t, awsCLI("apigateway", "update-rest-api", "--rest-api-id", api.Id,
		"--patch-operations", "op=replace,path=/endpointConfiguration/ipAddressType,value=ipv4"))
	require.Contains(t, refused, "BadRequestException")

	var resource struct{ Id string }
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigateway", "create-resource", "--rest-api-id", api.Id,
		"--parent-id", api.RootResourceId, "--path-part", "orders", "--output", "json"))), &resource))
	var clone apigwCLIRestApi
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigateway", "create-rest-api", "--name", "cli-members-clone",
		"--clone-from", api.Id, "--output", "json"))), &clone))
	t.Cleanup(func() { runCLIIgnore(awsCLI("apigateway", "delete-rest-api", "--rest-api-id", clone.Id)) })
	var resources struct{ Items []struct{ Id, Path string } }
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigateway", "get-resources", "--rest-api-id", clone.Id, "--output", "json"))), &resources))
	paths := map[string]string{}
	for _, item := range resources.Items {
		paths[item.Path] = item.Id
	}
	require.Contains(t, paths, "/orders", "the clone carries the source's resources")
	require.NotEqual(t, resource.Id, paths["/orders"])
}

func TestAPIGateway_MethodMembers_CLI(t *testing.T) {
	t.Parallel()
	var api apigwCLIRestApi
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigateway", "create-rest-api", "--name", "cli-method-members",
		"--output", "json"))), &api))
	t.Cleanup(func() { runCLIIgnore(awsCLI("apigateway", "delete-rest-api", "--rest-api-id", api.Id)) })
	var resource struct{ Id string }
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigateway", "create-resource", "--rest-api-id", api.Id,
		"--parent-id", api.RootResourceId, "--path-part", "orders", "--output", "json"))), &resource))
	var authorizer struct{ Id, Name string }
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigateway", "create-authorizer", "--rest-api-id", api.Id,
		"--name", "orders-auth", "--type", "TOKEN", "--identity-source", "method.request.header.Authorization",
		"--authorizer-uri", "arn:aws:apigateway:us-east-1:lambda:path/2015-03-31/functions/arn:aws:lambda:us-east-1:000000000000:function:auth/invocations",
		"--output", "json"))), &authorizer))
	runCLI(t, awsCLI("apigateway", "put-method", "--rest-api-id", api.Id, "--resource-id", resource.Id, "--http-method", "POST",
		"--authorization-type", "CUSTOM", "--authorizer-id", authorizer.Id, "--operation-name", "CreateOrder"))
	runCLI(t, awsCLI("apigateway", "put-integration", "--rest-api-id", api.Id, "--resource-id", resource.Id, "--http-method", "POST",
		"--type", "MOCK", "--request-templates", `{"application/json":"{\"statusCode\":200}"}`))
	runCLI(t, awsCLI("apigateway", "put-method-response", "--rest-api-id", api.Id, "--resource-id", resource.Id, "--http-method", "POST",
		"--status-code", "201"))
	runCLI(t, awsCLI("apigateway", "put-integration-response", "--rest-api-id", api.Id, "--resource-id", resource.Id, "--http-method", "POST",
		"--status-code", "201", "--selection-pattern", ""))

	var response struct{ StatusCode, SelectionPattern string }
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigateway", "update-integration-response", "--rest-api-id", api.Id,
		"--resource-id", resource.Id, "--http-method", "POST", "--status-code", "201",
		"--patch-operations", "op=replace,path=/selectionPattern,value=201", "--output", "json"))), &response))
	require.Equal(t, "201", response.SelectionPattern)

	var renamed struct{ Name string }
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigateway", "update-authorizer", "--rest-api-id", api.Id,
		"--authorizer-id", authorizer.Id, "--patch-operations", "op=replace,path=/name,value=orders-token", "--output", "json"))), &renamed))
	require.Equal(t, "orders-token", renamed.Name)

	var method struct {
		OperationName     string
		AuthorizerId      string
		MethodResponses   map[string]struct{ StatusCode string }
		MethodIntegration struct {
			Type                 string
			CacheNamespace       string
			IntegrationResponses map[string]struct{ SelectionPattern string }
		}
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigateway", "get-method", "--rest-api-id", api.Id,
		"--resource-id", resource.Id, "--http-method", "POST", "--output", "json"))), &method))
	require.Equal(t, "CreateOrder", method.OperationName)
	require.Equal(t, authorizer.Id, method.AuthorizerId)
	require.Contains(t, method.MethodResponses, "201")
	require.Equal(t, "MOCK", method.MethodIntegration.Type)
	require.Equal(t, resource.Id, method.MethodIntegration.CacheNamespace)
	require.Equal(t, "201", method.MethodIntegration.IntegrationResponses["201"].SelectionPattern)

	var resources struct {
		Items []struct {
			Path            string
			ResourceMethods map[string]struct{ OperationName string }
		}
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigateway", "get-resources", "--rest-api-id", api.Id,
		"--embed", "methods", "--output", "json"))), &resources))
	embedded := map[string]string{}
	for _, item := range resources.Items {
		for verb, m := range item.ResourceMethods {
			embedded[item.Path+" "+verb] = m.OperationName
		}
	}
	require.Equal(t, map[string]string{"/orders POST": "CreateOrder"}, embedded)
}

func TestAPIGateway_ImportRestApiYAML_CLI(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	doc := filepath.Join(dir, "orders.yaml")
	require.NoError(t, os.WriteFile(doc, []byte(`swagger: "2.0"
info:
  title: cli-orders
  version: "1"
basePath: /api
x-amazon-apigateway-binary-media-types: [application/pdf]
definitions:
  Order:
    type: object
paths:
  /orders/{orderId}/items:
    get:
      operationId: ListItems
      parameters:
        - name: orderId
          in: path
          required: true
          type: string
      responses:
        200:
          description: items
          schema:
            $ref: "#/definitions/Order"
      x-amazon-apigateway-integration:
        type: mock
        responses:
          default:
            statusCode: "200"
`), 0o644))
	var api struct {
		Id               string
		Name             string
		BinaryMediaTypes []string
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigateway", "import-rest-api", "--body", "fileb://"+doc,
		"--parameters", "basepath=prepend,endpointConfigurationTypes=REGIONAL", "--output", "json"))), &api))
	t.Cleanup(func() { runCLIIgnore(awsCLI("apigateway", "delete-rest-api", "--rest-api-id", api.Id)) })
	require.Equal(t, "cli-orders", api.Name)
	require.Equal(t, []string{"application/pdf"}, api.BinaryMediaTypes)

	var resources struct {
		Items []struct {
			Path            string
			ResourceMethods map[string]struct {
				OperationName   string
				MethodResponses map[string]struct{ ResponseModels map[string]string }
			}
		}
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigateway", "get-resources", "--rest-api-id", api.Id,
		"--embed", "methods", "--output", "json"))), &resources))
	paths := map[string]string{}
	for _, item := range resources.Items {
		paths[item.Path] = ""
		if m, ok := item.ResourceMethods["GET"]; ok {
			paths[item.Path] = m.OperationName + " " + m.MethodResponses["200"].ResponseModels["application/json"]
		}
	}
	require.Equal(t, map[string]string{"/": "", "/api": "", "/api/orders": "", "/api/orders/{orderId}": "",
		"/api/orders/{orderId}/items": "ListItems Order"}, paths)

	unparseable := filepath.Join(dir, "broken.yaml")
	require.NoError(t, os.WriteFile(unparseable, []byte("swagger: [2.0\n  paths: {"), 0o644))
	require.Contains(t, runCLIExpectError(t, awsCLI("apigateway", "put-rest-api", "--rest-api-id", api.Id, "--mode", "merge",
		"--body", "fileb://"+unparseable)), "BadRequestException")
}
