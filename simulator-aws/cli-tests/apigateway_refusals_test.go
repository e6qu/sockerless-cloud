package aws_cli_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The refusals below are the ones AWS answered in the LocalStack snapshots
// recorded against the service (specs/cloud-api/aws/localstack-apigateway-*-snapshot.json.gz).

type cliRestAPI struct {
	ID             string `json:"id"`
	RootResourceID string `json:"rootResourceId"`
}

func cliRefusalAPI(t *testing.T, name string) cliRestAPI {
	t.Helper()
	var api cliRestAPI
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigateway", "create-rest-api", "--name", name))), &api))
	t.Cleanup(func() { runCLIIgnore(awsCLI("apigateway", "delete-rest-api", "--rest-api-id", api.ID)) })
	return api
}

func requireCLIRefusal(t *testing.T, output, code, message string) {
	t.Helper()
	assert.Contains(t, output, "("+code+")")
	assert.Contains(t, output, message)
}

func TestAPIGateway_InputValidationCLI(t *testing.T) {
	t.Parallel()
	api := cliRefusalAPI(t, "cli-refusal-validation")
	requireCLIRefusal(t, runCLIExpectError(t, awsCLI("apigateway", "create-rest-api", "--name", "cli-refusal-invalid",
		"--endpoint-configuration", `{"types":["wrong"],"ipAddressType":"wrong"}`)), "ValidationException",
		"2 validation errors detected: Value '[wrong]' at 'createRestApiInput.endpointConfiguration.types' failed to satisfy constraint: "+
			"Member must satisfy constraint: [Member must satisfy enum value set: [PRIVATE, EDGE, REGIONAL]]; "+
			"Value 'wrong' at 'createRestApiInput.endpointConfiguration.ipAddressType' failed to satisfy constraint: Member must satisfy enum value set: [ipv4, dualstack]")
	requireCLIRefusal(t, runCLIExpectError(t, awsCLI("apigateway", "update-method-response", "--rest-api-id", api.ID,
		"--resource-id", api.RootResourceID, "--http-method", "GET", "--status-code", "wrong",
		"--patch-operations", `[{"op":"wrong_op","path":"/responseParameters/method.response.header.my-header","value":"true"}]`)), "ValidationException",
		"2 validation errors detected: Value 'wrong_op' at 'updateMethodResponseInput.patchOperations.1.member.op' failed to satisfy constraint: "+
			"Member must satisfy enum value set: [add, remove, move, test, replace, copy]; "+
			`Value 'wrong' at 'statusCode' failed to satisfy constraint: Member must satisfy regular expression pattern: [1-5]\d\d`)
	requireCLIRefusal(t, runCLIExpectError(t, awsCLI("apigateway", "put-integration", "--rest-api-id", api.ID,
		"--resource-id", api.RootResourceID, "--http-method", "GET", "--type", "HTTPS_PROXY")), "ValidationException",
		"1 validation error detected: Value 'HTTPS_PROXY' at 'putIntegrationInput.type' failed to satisfy constraint: Member must satisfy enum value set: [HTTP, MOCK, AWS_PROXY, HTTP_PROXY, AWS]")
	requireCLIRefusal(t, runCLIExpectError(t, awsCLI("apigateway", "get-gateway-response", "--rest-api-id", api.ID,
		"--response-type", "FAKE_RESPONSE_TYPE")), "ValidationException",
		"1 validation error detected: Value 'FAKE_RESPONSE_TYPE' at 'responseType' failed to satisfy constraint: Member must satisfy enum value set: [REQUEST_TOO_LARGE, ")
	requireCLIRefusal(t, runCLIExpectError(t, awsCLI("apigateway", "create-documentation-part", "--rest-api-id", api.ID,
		"--location", "type=INVALID", "--properties", `{"description":"x"}`)), "ValidationException",
		"1 validation error detected: Value 'INVALID' at 'createDocumentationPartInput.location.type' failed to satisfy constraint")
}

func TestAPIGateway_RestApiAndResourceRefusalsCLI(t *testing.T) {
	t.Parallel()
	account := strings.TrimSpace(runCLI(t, awsCLI("sts", "get-caller-identity", "--query", "Account", "--output", "text")))
	requireCLIRefusal(t, runCLIExpectError(t, awsCLI("apigateway", "get-rest-api", "--rest-api-id", "abcde0")),
		"NotFoundException", "Invalid API identifier specified "+account+":abcde0")
	requireCLIRefusal(t, runCLIExpectError(t, awsCLI("apigateway", "create-rest-api", "--name", "cli-refusal-two-types",
		"--endpoint-configuration", "types=EDGE,REGIONAL")), "BadRequestException", "Cannot create an api with multiple Endpoint Types.")

	api := cliRefusalAPI(t, "cli-refusal-restapi")
	runCLI(t, awsCLI("apigateway", "update-rest-api", "--rest-api-id", api.ID,
		"--patch-operations", "op=replace,path=/endpointConfiguration/types/0,value=PRIVATE"))
	assert.Equal(t, "dualstack", strings.TrimSpace(runCLI(t, awsCLI("apigateway", "get-rest-api", "--rest-api-id", api.ID,
		"--query", "endpointConfiguration.ipAddressType", "--output", "text"))))
	requireCLIRefusal(t, runCLIExpectError(t, awsCLI("apigateway", "update-rest-api", "--rest-api-id", api.ID,
		"--patch-operations", "op=replace,path=/endpointConfiguration/ipAddressType,value=ipv4")),
		"BadRequestException", "Only dualstack ipAddressType is supported for Private APIs.")
	requireCLIRefusal(t, runCLIExpectError(t, awsCLI("apigateway", "update-rest-api", "--rest-api-id", api.ID,
		"--patch-operations", "op=add,path=/binaryMediaTypes,value=image/gif")), "BadRequestException", "Invalid patch path /binaryMediaTypes")

	var pets, sub struct {
		ID string `json:"id"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigateway", "create-resource", "--rest-api-id", api.ID,
		"--parent-id", api.RootResourceID, "--path-part", "pets"))), &pets))
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigateway", "create-resource", "--rest-api-id", api.ID,
		"--parent-id", pets.ID, "--path-part", "subpets"))), &sub))
	requireCLIRefusal(t, runCLIExpectError(t, awsCLI("apigateway", "update-resource", "--rest-api-id", api.ID, "--resource-id", pets.ID,
		"--patch-operations", "op=replace,path=/parentId,value="+sub.ID)), "BadRequestException", "Resources cannot be cyclical.")
	requireCLIRefusal(t, runCLIExpectError(t, awsCLI("apigateway", "update-resource", "--rest-api-id", api.ID, "--resource-id", pets.ID,
		"--patch-operations", "op=remove,path=/pathPart")), "BadRequestException",
		"Invalid patch path  '/pathPart' specified for op 'remove'. Please choose supported operations")
	assert.Equal(t, "/subpets", strings.TrimSpace(runCLI(t, awsCLI("apigateway", "update-resource", "--rest-api-id", api.ID,
		"--resource-id", sub.ID, "--patch-operations", "op=replace,path=/parentId,value="+api.RootResourceID, "--query", "path", "--output", "text"))))
	requireCLIRefusal(t, runCLIExpectError(t, awsCLI("apigateway", "update-resource", "--rest-api-id", api.ID, "--resource-id", sub.ID,
		"--patch-operations", "op=replace,path=/pathPart,value=pets")), "ConflictException", "Another resource with the same parent already has this name: pets")
	requireCLIRefusal(t, runCLIExpectError(t, awsCLI("apigateway", "update-resource", "--rest-api-id", api.ID, "--resource-id", api.RootResourceID,
		"--patch-operations", "op=replace,path=/pathPart,value=dogs")), "BadRequestException", "Root resource cannot update its pathPart.")
}

func TestAPIGateway_MethodRefusalsCLI(t *testing.T) {
	t.Parallel()
	api := cliRefusalAPI(t, "cli-refusal-methods")
	method := func(verb string, args ...string) []string {
		return append([]string{"--rest-api-id", api.ID, "--resource-id", api.RootResourceID, "--http-method", verb}, args...)
	}
	requireCLIRefusal(t, runCLIExpectError(t, awsCLI(append([]string{"apigateway", "put-method"}, method("WRONG", "--authorization-type", "NONE")...)...)),
		"BadRequestException", "Invalid HttpMethod specified. Valid options are GET,PUT,POST,DELETE,PATCH,OPTIONS,HEAD,ANY")
	requireCLIRefusal(t, runCLIExpectError(t, awsCLI(append([]string{"apigateway", "put-method"}, method("GET", "--authorization-type", "NONE",
		"--request-parameters", "method.request.querystring.optional=false,method.request.header.optional=false")...)...)),
		"BadRequestException", "Parameter names must be unique across querystring, header and path")
	runCLI(t, awsCLI(append([]string{"apigateway", "put-method"}, method("GET", "--authorization-type", "NONE")...)...))
	requireCLIRefusal(t, runCLIExpectError(t, awsCLI(append([]string{"apigateway", "update-method"}, method("GET",
		"--patch-operations", "op=replace,path=/authorizationType,value=CUSTOM")...)...)), "BadRequestException",
		"Invalid authorizer ID specified. Setting the authorization type to CUSTOM or COGNITO_USER_POOLS requires a valid authorizer.")
	requireCLIRefusal(t, runCLIExpectError(t, awsCLI(append([]string{"apigateway", "update-method"}, method("GET",
		"--patch-operations", "op=add,path=/httpMethod,value=PUT")...)...)), "BadRequestException", "Invalid patch path /httpMethod")
	assert.Equal(t, "False", strings.TrimSpace(runCLI(t, awsCLI(append([]string{"apigateway", "update-method"}, method("GET",
		"--patch-operations", "op=replace,path=/apiKeyRequired,value=whatever", "--query", "apiKeyRequired", "--output", "text")...)...))))

	runCLI(t, awsCLI(append([]string{"apigateway", "put-method-response"}, method("GET", "--status-code", "200")...)...))
	requireCLIRefusal(t, runCLIExpectError(t, awsCLI(append([]string{"apigateway", "update-method-response"}, method("GET", "--status-code", "200",
		"--patch-operations", "op=remove,path=/responseModels/application~1json,value=Empty")...)...)), "NotFoundException", "Content-Type specified was not found")
	requireCLIRefusal(t, runCLIExpectError(t, awsCLI(append([]string{"apigateway", "get-method-response"}, method("POST", "--status-code", "200")...)...)),
		"NotFoundException", "Invalid Method identifier specified")
	runCLI(t, awsCLI(append([]string{"apigateway", "put-integration"}, method("GET", "--type", "MOCK")...)...))
	requireCLIRefusal(t, runCLIExpectError(t, awsCLI(append([]string{"apigateway", "put-integration-response"}, method("GET", "--status-code", "200",
		"--response-templates", `{"123":"{}"}`)...)...)), "BadRequestException", "Validation Result: warnings : [], errors : [Invalid content type specified: 123]")
}

func TestAPIGateway_ModelGatewayResponseAndStageRefusalsCLI(t *testing.T) {
	t.Parallel()
	api := cliRefusalAPI(t, "cli-refusal-models")
	requireCLIRefusal(t, runCLIExpectError(t, awsCLI("apigateway", "create-model", "--rest-api-id", api.ID, "--name", "MyEmptySchema",
		"--content-type", "application/json")), "BadRequestException", "Model schema must have at least 1 property or array items defined")
	requireCLIRefusal(t, runCLIExpectError(t, awsCLI("apigateway", "update-model", "--rest-api-id", api.ID, "--model-name", "Empty",
		"--patch-operations", "op=replace,path=/name,value=invalid")), "BadRequestException",
		"Invalid patch path  '/name' specified for op 'replace'. Must be one of: [/description, /schema]")
	requireCLIRefusal(t, runCLIExpectError(t, awsCLI("apigateway", "get-model", "--rest-api-id", api.ID, "--model-name", "mySchema")),
		"NotFoundException", "Invalid model name specified: mySchema")

	validatorID := strings.TrimSpace(runCLI(t, awsCLI("apigateway", "create-request-validator", "--rest-api-id", api.ID, "--name", "v",
		"--query", "id", "--output", "text")))
	requireCLIRefusal(t, runCLIExpectError(t, awsCLI("apigateway", "update-request-validator", "--rest-api-id", api.ID,
		"--request-validator-id", validatorID, "--patch-operations", "op=remove,path=/validateRequestBody,value=true")), "BadRequestException",
		"Invalid patch path  '/validateRequestBody' specified for op 'remove'. Please choose supported operations")

	partID := strings.TrimSpace(runCLI(t, awsCLI("apigateway", "create-documentation-part", "--rest-api-id", api.ID,
		"--location", "type=API", "--properties", `{"description":"x"}`, "--query", "id", "--output", "text")))
	requireCLIRefusal(t, runCLIExpectError(t, awsCLI("apigateway", "update-documentation-part", "--rest-api-id", api.ID,
		"--documentation-part-id", partID, "--patch-operations", "op=replace,path=/invalidPath,value=x")), "BadRequestException",
		"Invalid patch path  '/invalidPath' specified for op 'replace'. Must be one of: [/properties]")

	requireCLIRefusal(t, runCLIExpectError(t, awsCLI("apigateway", "delete-gateway-response", "--rest-api-id", api.ID,
		"--response-type", "DEFAULT_4XX")), "NotFoundException", "Gateway response type not defined on api")
	requireCLIRefusal(t, runCLIExpectError(t, awsCLI("apigateway", "update-gateway-response", "--rest-api-id", api.ID,
		"--response-type", "DEFAULT_4XX", "--patch-operations", "op=remove,path=/statusCode")), "BadRequestException", "Invalid patch path /statusCode")

	runCLI(t, awsCLI("apigateway", "put-method", "--rest-api-id", api.ID, "--resource-id", api.RootResourceID, "--http-method", "GET", "--authorization-type", "NONE"))
	runCLI(t, awsCLI("apigateway", "put-integration", "--rest-api-id", api.ID, "--resource-id", api.RootResourceID, "--http-method", "GET", "--type", "MOCK"))
	runCLI(t, awsCLI("apigateway", "create-deployment", "--rest-api-id", api.ID, "--stage-name", "dev"))
	requireCLIRefusal(t, runCLIExpectError(t, awsCLI("apigateway", "update-stage", "--rest-api-id", api.ID, "--stage-name", "dev",
		"--patch-operations", "op=replace,path=/accessLogSettings/randomValue,value=updated")), "BadRequestException",
		"Invalid accessLogSettings path. Must be one of : [/accessLogSettings/destinationArn, /accessLogSettings/format]")
	requireCLIRefusal(t, runCLIExpectError(t, awsCLI("apigateway", "update-stage", "--rest-api-id", api.ID, "--stage-name", "dev",
		"--patch-operations", "op=replace,path=/documentation_version,value=x")), "BadRequestException",
		"Invalid method setting path: /documentation_version. Must be one of: [/deploymentId, ")

	requireCLIRefusal(t, runCLIExpectError(t, awsCLI("apigateway", "create-vpc-link", "--name", "cli-refusal-link", "--target-arns", "invalid-arn")),
		"BadRequestException", "Invalid ARN. ARN is not well formed invalid-arn")
	requireCLIRefusal(t, runCLIExpectError(t, awsCLI("apigateway", "delete-vpc-link", "--vpc-link-id", "invalid-id")),
		"NotFoundException", "Invalid Vpc Link identifier specified")
}
