package aws_sdk_test

import (
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/apigateway"
	apigwtypes "github.com/aws/aws-sdk-go-v2/service/apigateway/types"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/aws/smithy-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The refusals below are the ones AWS answered in the LocalStack snapshots
// recorded against the service (specs/cloud-api/aws/localstack-apigateway-*-snapshot.json.gz).

func apigwRefused(t *testing.T, err error, code, message string) {
	t.Helper()
	var apiErr smithy.APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, code, apiErr.ErrorCode())
	assert.Equal(t, message, apiErr.ErrorMessage())
}

func apigwRefusalAPI(t *testing.T, c *apigateway.Client, name string) *apigateway.CreateRestApiOutput {
	t.Helper()
	api, err := c.CreateRestApi(ctx, &apigateway.CreateRestApiInput{Name: aws.String(name)})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = c.DeleteRestApi(ctx, &apigateway.DeleteRestApiInput{RestApiId: api.Id}) })
	return api
}

const apigwOpEnum = "Member must satisfy enum value set: [add, remove, move, test, replace, copy]"

func TestAPIGateway_InputValidationPrecedesEveryCheck(t *testing.T) {
	t.Parallel()
	c := apigwClient()
	api := apigwRefusalAPI(t, c, "sdk-refusal-validation")

	_, err := c.CreateRestApi(ctx, &apigateway.CreateRestApiInput{
		Name: aws.String("sdk-refusal-invalid"), Description: aws.String(""), MinimumCompressionSize: aws.Int32(-1),
		EndpointConfiguration: &apigwtypes.EndpointConfiguration{
			Types: []apigwtypes.EndpointType{"wrong"}, IpAddressType: "wrong",
		},
	})
	apigwRefused(t, err, "ValidationException", "2 validation errors detected: "+
		"Value '[wrong]' at 'createRestApiInput.endpointConfiguration.types' failed to satisfy constraint: Member must satisfy constraint: [Member must satisfy enum value set: [PRIVATE, EDGE, REGIONAL]]; "+
		"Value 'wrong' at 'createRestApiInput.endpointConfiguration.ipAddressType' failed to satisfy constraint: Member must satisfy enum value set: [ipv4, dualstack]")

	_, err = c.UpdateRestApi(ctx, &apigateway.UpdateRestApiInput{RestApiId: api.Id, PatchOperations: []apigwtypes.PatchOperation{
		apigwPatchOp("wrong", "/endpointConfiguration/ipAddressType", "dualstack"),
		apigwPatchOp(apigwtypes.OpRemove, "/description", ""),
		apigwPatchOp("wrong", "/binaryMediaTypes", "image/gif"),
	}})
	apigwRefused(t, err, "ValidationException", "2 validation errors detected: "+
		"Value 'wrong' at 'updateRestApiInput.patchOperations.1.member.op' failed to satisfy constraint: "+apigwOpEnum+"; "+
		"Value 'wrong' at 'updateRestApiInput.patchOperations.3.member.op' failed to satisfy constraint: "+apigwOpEnum)

	// The status code check comes after the patch operations, ahead of the
	// lookup of a method that does not exist.
	_, err = c.UpdateMethodResponse(ctx, &apigateway.UpdateMethodResponseInput{
		RestApiId: api.Id, ResourceId: api.RootResourceId, HttpMethod: aws.String("GET"), StatusCode: aws.String("wrong"),
		PatchOperations: []apigwtypes.PatchOperation{apigwPatchOp("wrong_op", "/responseParameters/method.response.header.my-header", "true")},
	})
	apigwRefused(t, err, "ValidationException", "2 validation errors detected: "+
		"Value 'wrong_op' at 'updateMethodResponseInput.patchOperations.1.member.op' failed to satisfy constraint: "+apigwOpEnum+"; "+
		`Value 'wrong' at 'statusCode' failed to satisfy constraint: Member must satisfy regular expression pattern: [1-5]\d\d`)

	_, err = c.PutIntegration(ctx, &apigateway.PutIntegrationInput{
		RestApiId: api.Id, ResourceId: api.RootResourceId, HttpMethod: aws.String("GET"), Type: "HTTPS_PROXY",
	})
	apigwRefused(t, err, "ValidationException", "1 validation error detected: Value 'HTTPS_PROXY' at 'putIntegrationInput.type' "+
		"failed to satisfy constraint: Member must satisfy enum value set: [HTTP, MOCK, AWS_PROXY, HTTP_PROXY, AWS]")

	_, err = c.GetIntegrationResponse(ctx, &apigateway.GetIntegrationResponseInput{
		RestApiId: api.Id, ResourceId: api.RootResourceId, HttpMethod: aws.String("GET"), StatusCode: aws.String("wrong"),
	})
	apigwRefused(t, err, "ValidationException", `1 validation error detected: Value 'wrong' at 'statusCode' failed to satisfy constraint: Member must satisfy regular expression pattern: [1-5]\d\d`)

	_, err = c.CreateDocumentationPart(ctx, &apigateway.CreateDocumentationPartInput{
		RestApiId: api.Id, Location: &apigwtypes.DocumentationPartLocation{Type: "INVALID"}, Properties: aws.String(`{"description":"x"}`),
	})
	apigwRefused(t, err, "ValidationException", "1 validation error detected: Value 'INVALID' at 'createDocumentationPartInput.location.type' "+
		"failed to satisfy constraint: Member must satisfy enum value set: [RESPONSE_BODY, RESPONSE, METHOD, MODEL, AUTHORIZER, RESPONSE_HEADER, RESOURCE, PATH_PARAMETER, REQUEST_BODY, QUERY_PARAMETER, API, REQUEST_HEADER]")

	_, err = c.DeleteGatewayResponse(ctx, &apigateway.DeleteGatewayResponseInput{RestApiId: api.Id, ResponseType: "FAKE_RESPONSE_TYPE"})
	apigwRefused(t, err, "ValidationException", "1 validation error detected: Value 'FAKE_RESPONSE_TYPE' at 'responseType' failed to satisfy constraint: "+
		"Member must satisfy enum value set: [REQUEST_TOO_LARGE, RESOURCE_NOT_FOUND, AUTHORIZER_CONFIGURATION_ERROR, MISSING_AUTHENTICATION_TOKEN, "+
		"BAD_REQUEST_BODY, INVALID_SIGNATURE, INVALID_API_KEY, BAD_REQUEST_PARAMETERS, AUTHORIZER_FAILURE, UNAUTHORIZED, INTEGRATION_TIMEOUT, "+
		"ACCESS_DENIED, DEFAULT_4XX, DEFAULT_5XX, WAF_FILTERED, QUOTA_EXCEEDED, THROTTLED, API_CONFIGURATION_ERROR, UNSUPPORTED_MEDIA_TYPE, "+
		"INTEGRATION_FAILURE, EXPIRED_TOKEN]")
}

func TestAPIGateway_RestApiRefusals(t *testing.T) {
	t.Parallel()
	c := apigwClient()
	identity, err := stsClient().GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
	require.NoError(t, err)

	_, err = c.GetRestApi(ctx, &apigateway.GetRestApiInput{RestApiId: aws.String("abcde0")})
	apigwRefused(t, err, "NotFoundException", "Invalid API identifier specified "+aws.ToString(identity.Account)+":abcde0")

	for _, tc := range []struct {
		input   apigateway.CreateRestApiInput
		message string
	}{
		{apigateway.CreateRestApiInput{Description: aws.String(""),
			EndpointConfiguration: &apigwtypes.EndpointConfiguration{Types: []apigwtypes.EndpointType{apigwtypes.EndpointTypePrivate}, IpAddressType: apigwtypes.IpAddressTypeIpv4}},
			"Description cannot be an empty string"},
		{apigateway.CreateRestApiInput{EndpointConfiguration: &apigwtypes.EndpointConfiguration{Types: []apigwtypes.EndpointType{}}},
			"REGIONAL Configuration and EDGE Configuration cannot be both DISABLED."},
		{apigateway.CreateRestApiInput{EndpointConfiguration: &apigwtypes.EndpointConfiguration{Types: []apigwtypes.EndpointType{apigwtypes.EndpointTypeEdge, apigwtypes.EndpointTypeRegional}}},
			"Cannot create an api with multiple Endpoint Types."},
		{apigateway.CreateRestApiInput{EndpointConfiguration: &apigwtypes.EndpointConfiguration{Types: []apigwtypes.EndpointType{apigwtypes.EndpointTypePrivate}, IpAddressType: apigwtypes.IpAddressTypeIpv4}},
			"Only dualstack ipAddressType is supported for Private APIs."},
	} {
		tc.input.Name = aws.String("sdk-refusal-create")
		_, err := c.CreateRestApi(ctx, &tc.input)
		apigwRefused(t, err, "BadRequestException", tc.message)
	}

	api := apigwRefusalAPI(t, c, "sdk-refusal-restapi")
	update := func(ops ...apigwtypes.PatchOperation) (*apigateway.UpdateRestApiOutput, error) {
		return c.UpdateRestApi(ctx, &apigateway.UpdateRestApiInput{RestApiId: api.Id, PatchOperations: ops})
	}
	for _, value := range []string{"REGIONAL", "PRIVATE"} {
		_, err := update(apigwPatchOp(apigwtypes.OpReplace, "/endpointConfiguration/types/0", value))
		require.NoError(t, err)
	}
	got, err := c.GetRestApi(ctx, &apigateway.GetRestApiInput{RestApiId: api.Id})
	require.NoError(t, err)
	assert.Equal(t, []apigwtypes.EndpointType{apigwtypes.EndpointTypePrivate}, got.EndpointConfiguration.Types)
	assert.Equal(t, apigwtypes.IpAddressTypeDualstack, got.EndpointConfiguration.IpAddressType)

	for _, tc := range []struct {
		op      apigwtypes.PatchOperation
		message string
	}{
		{apigwPatchOp(apigwtypes.OpReplace, "/endpointConfiguration/ipAddressType", "ipv4"), "Only dualstack ipAddressType is supported for Private APIs."},
		{apigwPatchOp(apigwtypes.OpReplace, "/endpointConfiguration/ipAddressType", "wrong"), "ipAddressType must be either ipv4 or dualstack."},
		{apigwPatchOp(apigwtypes.OpReplace, "/endpointConfiguration/types/0", "wrong"), "Invalid EndpointTypes specified. Valid options are REGIONAL,EDGE,PRIVATE"},
		{apigwPatchOp(apigwtypes.OpRemove, "/endpointConfiguration/ipAddressType", "dualstack"), "Invalid patch operation specified. Must be one of: [replace]"},
		{apigwPatchOp(apigwtypes.OpAdd, "/minimumCompressionSize", "10"), "Invalid patch operation specified. Must be one of: [replace]"},
		{apigwPatchOp(apigwtypes.OpRemove, "/endpointConfiguration/types/0", "EDGE"), "Invalid patch operation specified. Must be 'add'|'remove'|'replace'"},
		{apigwPatchOp(apigwtypes.OpReplace, "/minimumCompressionSize", "test"), "Invalid minimum compression size, must be between 0 and 10485760"},
		{apigwPatchOp(apigwtypes.OpAdd, "/binaryMediaTypes", "image/gif"), "Invalid patch path /binaryMediaTypes"},
		{apigwPatchOp(apigwtypes.OpRemove, "/binaryMediaTypes", ""), "Invalid patch path /binaryMediaTypes"},
	} {
		_, err := update(tc.op)
		apigwRefused(t, err, "BadRequestException", tc.message)
	}
}

func TestAPIGateway_ResourceMovesAndPlacementRefusals(t *testing.T) {
	t.Parallel()
	c := apigwClient()
	api := apigwRefusalAPI(t, c, "sdk-refusal-resources")
	create := func(parent, part string) (*apigateway.CreateResourceOutput, error) {
		return c.CreateResource(ctx, &apigateway.CreateResourceInput{RestApiId: api.Id, ParentId: aws.String(parent), PathPart: aws.String(part)})
	}
	update := func(id string, op apigwtypes.PatchOperation) (*apigateway.UpdateResourceOutput, error) {
		return c.UpdateResource(ctx, &apigateway.UpdateResourceInput{RestApiId: api.Id, ResourceId: aws.String(id), PatchOperations: []apigwtypes.PatchOperation{op}})
	}
	root := aws.ToString(api.RootResourceId)
	pets, err := create(root, "pets")
	require.NoError(t, err)
	subpets, err := create(aws.ToString(pets.Id), "subpets")
	require.NoError(t, err)
	leaf, err := create(aws.ToString(subpets.Id), "pets")
	require.NoError(t, err)

	_, err = update(aws.ToString(leaf.Id), apigwPatchOp(apigwtypes.OpReplace, "/parentId", root))
	apigwRefused(t, err, "ConflictException", "Another resource with the same parent already has this name: pets")
	_, err = update(aws.ToString(pets.Id), apigwPatchOp(apigwtypes.OpReplace, "/parentId", aws.ToString(subpets.Id)))
	apigwRefused(t, err, "BadRequestException", "Resources cannot be cyclical.")
	_, err = update(aws.ToString(pets.Id), apigwPatchOp(apigwtypes.OpReplace, "/parentId", "fake-parent-id"))
	apigwRefused(t, err, "NotFoundException", "Invalid Resource identifier specified")
	_, err = update(aws.ToString(pets.Id), apigwPatchOp(apigwtypes.OpReplace, "/invalid", "dogs"))
	apigwRefused(t, err, "BadRequestException", "Invalid patch path  '/invalid' specified for op 'replace'. Must be one of: [/parentId, /pathPart]")
	_, err = update(aws.ToString(pets.Id), apigwPatchOp(apigwtypes.OpAdd, "/pathPart", "added-pets"))
	apigwRefused(t, err, "BadRequestException", "Invalid patch path  '/pathPart' specified for op 'add'. Please choose supported operations")
	_, err = update(root, apigwPatchOp(apigwtypes.OpReplace, "/pathPart", "dogs"))
	apigwRefused(t, err, "BadRequestException", "Root resource cannot update its pathPart.")
	_, err = update(root, apigwPatchOp(apigwtypes.OpReplace, "/parentId", root))
	apigwRefused(t, err, "BadRequestException", "Root resource cannot update its parentId.")

	moved, err := update(aws.ToString(subpets.Id), apigwPatchOp(apigwtypes.OpReplace, "/parentId", root))
	require.NoError(t, err)
	assert.Equal(t, "/subpets", aws.ToString(moved.Path))
	child, err := c.GetResource(ctx, &apigateway.GetResourceInput{RestApiId: api.Id, ResourceId: leaf.Id})
	require.NoError(t, err)
	assert.Equal(t, "/subpets/pets", aws.ToString(child.Path), "a move re-paths the moved resource's descendants")
	_, err = update(aws.ToString(subpets.Id), apigwPatchOp(apigwtypes.OpReplace, "/pathPart", "pets"))
	apigwRefused(t, err, "ConflictException", "Another resource with the same parent already has this name: pets")

	proxy, err := create(root, "{proxy+}")
	require.NoError(t, err)
	_, err = create(root, "{dynamic}")
	apigwRefused(t, err, "BadRequestException", "A sibling ({proxy+}) of this resource already has a variable path part -- only one is allowed")
	_, err = create(aws.ToString(proxy.Id), "child")
	apigwRefused(t, err, "BadRequestException", "Cannot create a child of a resource with a greedy path variable: {proxy+}")
}

func TestAPIGateway_MethodRefusals(t *testing.T) {
	t.Parallel()
	c := apigwClient()
	api := apigwRefusalAPI(t, c, "sdk-refusal-methods")
	put := func(method string, in apigateway.PutMethodInput) error {
		in.RestApiId, in.ResourceId, in.HttpMethod = api.Id, api.RootResourceId, aws.String(method)
		if in.AuthorizationType == nil {
			in.AuthorizationType = aws.String("NONE")
		}
		_, err := c.PutMethod(ctx, &in)
		return err
	}
	apigwRefused(t, put("WRONG", apigateway.PutMethodInput{}), "BadRequestException",
		"Invalid HttpMethod specified. Valid options are GET,PUT,POST,DELETE,PATCH,OPTIONS,HEAD,ANY")
	apigwRefused(t, put("ANY", apigateway.PutMethodInput{AuthorizationType: aws.String("CUSTOM")}), "BadRequestException",
		"Invalid authorizer ID specified. Setting the authorization type to CUSTOM or COGNITO_USER_POOLS requires a valid authorizer.")
	apigwRefused(t, put("GET", apigateway.PutMethodInput{RequestParameters: map[string]bool{
		"method.request.querystring.optional": false, "method.request.header.optional": false,
	}}), "BadRequestException", "Parameter names must be unique across querystring, header and path")
	apigwRefused(t, put("POST", apigateway.PutMethodInput{RequestParameters: map[string]bool{
		"method.request.path.testPath": true, "true": true,
	}}), "BadRequestException", "Invalid mapping expression specified: Validation Result: warnings : [], errors : [Invalid mapping expression specified: true]")

	require.NoError(t, put("GET", apigateway.PutMethodInput{}))
	patch := func(ops ...apigwtypes.PatchOperation) (*apigateway.UpdateMethodOutput, error) {
		return c.UpdateMethod(ctx, &apigateway.UpdateMethodInput{RestApiId: api.Id, ResourceId: api.RootResourceId, HttpMethod: aws.String("GET"), PatchOperations: ops})
	}
	for _, tc := range []struct {
		ops     []apigwtypes.PatchOperation
		message string
	}{
		{[]apigwtypes.PatchOperation{apigwPatchOp(apigwtypes.OpAdd, "/operationName", "operationName")}, "Invalid patch operation specified. Must be one of: [replace]"},
		{[]apigwtypes.PatchOperation{apigwPatchOp(apigwtypes.OpAdd, "/httpMethod", "PUT")}, "Invalid patch path /httpMethod"},
		{[]apigwtypes.PatchOperation{apigwPatchOp(apigwtypes.OpReplace, "/requestParameters", "method.request.querystring.optional=false")}, "Invalid patch path /requestParameters"},
		{[]apigwtypes.PatchOperation{apigwPatchOp(apigwtypes.OpAdd, "/requestModels/application/json", "Empty")}, "Invalid patch path /requestModels/application/json"},
		{[]apigwtypes.PatchOperation{apigwPatchOp(apigwtypes.OpReplace, "/authorizationType", "CUSTOM"), apigwPatchOp(apigwtypes.OpReplace, "/authorizerId", "abc123")},
			"Invalid authorizer ID specified. Setting the authorization type to CUSTOM or COGNITO_USER_POOLS requires a valid authorizer."},
		{[]apigwtypes.PatchOperation{apigwPatchOp(apigwtypes.OpReplace, "/requestValidatorId", "wrong-id")}, "Invalid Request Validator identifier specified"},
	} {
		_, err := patch(tc.ops...)
		apigwRefused(t, err, "BadRequestException", tc.message)
	}
	updated, err := patch(apigwPatchOp(apigwtypes.OpReplace, "/apiKeyRequired", "whatever"))
	require.NoError(t, err, "API Gateway reads a flag it cannot parse as false")
	assert.False(t, aws.ToBool(updated.ApiKeyRequired))

	_, err = c.UpdateMethod(ctx, &apigateway.UpdateMethodInput{RestApiId: api.Id, ResourceId: aws.String("wrong"), HttpMethod: aws.String("GET"),
		PatchOperations: []apigwtypes.PatchOperation{apigwPatchOp(apigwtypes.OpReplace, "/operationName", "x")}})
	apigwRefused(t, err, "NotFoundException", "Invalid Resource identifier specified")
	_, err = c.GetIntegration(ctx, &apigateway.GetIntegrationInput{RestApiId: api.Id, ResourceId: api.RootResourceId, HttpMethod: aws.String("POST")})
	apigwRefused(t, err, "NotFoundException", "Invalid Method identifier specified")
	_, err = c.GetIntegration(ctx, &apigateway.GetIntegrationInput{RestApiId: api.Id, ResourceId: api.RootResourceId, HttpMethod: aws.String("GET")})
	apigwRefused(t, err, "NotFoundException", "Invalid Integration identifier specified")
}

func TestAPIGateway_MethodResponsePatchesNeedHeldEntries(t *testing.T) {
	t.Parallel()
	c := apigwClient()
	api := apigwRefusalAPI(t, c, "sdk-refusal-method-responses")
	_, err := c.PutMethod(ctx, &apigateway.PutMethodInput{RestApiId: api.Id, ResourceId: api.RootResourceId, HttpMethod: aws.String("GET"), AuthorizationType: aws.String("NONE")})
	require.NoError(t, err)
	_, err = c.PutMethodResponse(ctx, &apigateway.PutMethodResponseInput{RestApiId: api.Id, ResourceId: api.RootResourceId, HttpMethod: aws.String("GET"), StatusCode: aws.String("200")})
	require.NoError(t, err)
	patch := func(op apigwtypes.PatchOperation) error {
		_, err := c.UpdateMethodResponse(ctx, &apigateway.UpdateMethodResponseInput{RestApiId: api.Id, ResourceId: api.RootResourceId,
			HttpMethod: aws.String("GET"), StatusCode: aws.String("200"), PatchOperations: []apigwtypes.PatchOperation{op}})
		return err
	}
	apigwRefused(t, patch(apigwPatchOp(apigwtypes.OpRemove, "/responseParameters/method.response.header.my-header", "true")), "NotFoundException", "Invalid parameter name specified")
	apigwRefused(t, patch(apigwPatchOp(apigwtypes.OpReplace, "/responseParameters/wrong", "true")), "NotFoundException", "Invalid parameter name specified")
	apigwRefused(t, patch(apigwPatchOp(apigwtypes.OpRemove, "/responseModels/application~1json", "Empty")), "NotFoundException", "Content-Type specified was not found")
	apigwRefused(t, patch(apigwPatchOp(apigwtypes.OpRemove, "/wrong/method.response.header.my-header", "true")), "BadRequestException", "Invalid patch path /wrong/method.response.header.my-header")

	require.NoError(t, patch(apigwPatchOp(apigwtypes.OpAdd, "/responseParameters/method.response.header.my-header", "true")))
	require.NoError(t, patch(apigwPatchOp(apigwtypes.OpRemove, "/responseParameters/method.response.header.my-header", "")))

	_, err = c.UpdateMethodResponse(ctx, &apigateway.UpdateMethodResponseInput{RestApiId: api.Id, ResourceId: api.RootResourceId, HttpMethod: aws.String("POST"),
		StatusCode: aws.String("200"), PatchOperations: []apigwtypes.PatchOperation{apigwPatchOp(apigwtypes.OpAdd, "/responseModels/application~1json", "Empty")}})
	apigwRefused(t, err, "NotFoundException", "Invalid Method identifier specified")

	_, err = c.PutIntegrationResponse(ctx, &apigateway.PutIntegrationResponseInput{RestApiId: api.Id, ResourceId: aws.String("wrong"),
		HttpMethod: aws.String("GET"), StatusCode: aws.String("200")})
	apigwRefused(t, err, "NotFoundException", "Invalid Resource identifier specified")
	_, err = c.PutIntegration(ctx, &apigateway.PutIntegrationInput{RestApiId: api.Id, ResourceId: api.RootResourceId, HttpMethod: aws.String("GET"),
		Type: apigwtypes.IntegrationTypeMock, RequestTemplates: map[string]string{"application/json": `{"statusCode": 200}`}})
	require.NoError(t, err)
	_, err = c.PutIntegrationResponse(ctx, &apigateway.PutIntegrationResponseInput{RestApiId: api.Id, ResourceId: api.RootResourceId,
		HttpMethod: aws.String("GET"), StatusCode: aws.String("200"), ResponseTemplates: map[string]string{"123": `{"statusCode": 200}`}})
	apigwRefused(t, err, "BadRequestException", "Validation Result: warnings : [], errors : [Invalid content type specified: 123]")
	_, err = c.DeleteIntegrationResponse(ctx, &apigateway.DeleteIntegrationResponseInput{RestApiId: api.Id, ResourceId: api.RootResourceId,
		HttpMethod: aws.String("POST"), StatusCode: aws.String("200")})
	apigwRefused(t, err, "NotFoundException", "Invalid Integration identifier specified")
}

func TestAPIGateway_ModelValidatorAndDocumentationRefusals(t *testing.T) {
	t.Parallel()
	c := apigwClient()
	identity, err := stsClient().GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
	require.NoError(t, err)
	api := apigwRefusalAPI(t, c, "sdk-refusal-models")

	_, err = c.CreateModel(ctx, &apigateway.CreateModelInput{RestApiId: aws.String("abcde0"), Name: aws.String("MySchema"), ContentType: aws.String("application/json"), Schema: aws.String(`{"type":"object"}`)})
	apigwRefused(t, err, "NotFoundException", "Invalid API identifier specified "+aws.ToString(identity.Account)+":abcde0")
	_, err = c.GetModel(ctx, &apigateway.GetModelInput{RestApiId: aws.String("abcde0"), ModelName: aws.String("MySchema")})
	apigwRefused(t, err, "NotFoundException", "Invalid model name specified: MySchema")
	_, err = c.CreateModel(ctx, &apigateway.CreateModelInput{RestApiId: api.Id, Name: aws.String(""), ContentType: aws.String("application/json"), Schema: aws.String(`{"type":"object"}`)})
	apigwRefused(t, err, "BadRequestException", "Model name must be non-empty")
	_, err = c.CreateModel(ctx, &apigateway.CreateModelInput{RestApiId: api.Id, Name: aws.String("MyEmptySchema"), ContentType: aws.String("application/json")})
	apigwRefused(t, err, "BadRequestException", "Model schema must have at least 1 property or array items defined")

	updateModel := func(op apigwtypes.PatchOperation) error {
		_, err := c.UpdateModel(ctx, &apigateway.UpdateModelInput{RestApiId: api.Id, ModelName: aws.String("Empty"), PatchOperations: []apigwtypes.PatchOperation{op}})
		return err
	}
	apigwRefused(t, updateModel(apigwPatchOp(apigwtypes.OpAdd, "/wrong-path", "not supported op")), "BadRequestException",
		"Invalid patch path  '/wrong-path' specified for op 'add'. Please choose supported operations")
	apigwRefused(t, updateModel(apigwPatchOp(apigwtypes.OpReplace, "/name", "invalid")), "BadRequestException",
		"Invalid patch path  '/name' specified for op 'replace'. Must be one of: [/description, /schema]")
	apigwRefused(t, updateModel(apigwPatchOp(apigwtypes.OpReplace, "/schema", "")), "BadRequestException",
		"Model schema must have at least 1 property or array items defined")

	_, err = c.CreateRequestValidator(ctx, &apigateway.CreateRequestValidatorInput{RestApiId: aws.String("abcde0"), Name: aws.String("v")})
	apigwRefused(t, err, "NotFoundException", "Invalid REST API identifier specified")
	validator, err := c.CreateRequestValidator(ctx, &apigateway.CreateRequestValidatorInput{RestApiId: api.Id, Name: aws.String("v")})
	require.NoError(t, err)
	updateValidator := func(op apigwtypes.PatchOperation) error {
		_, err := c.UpdateRequestValidator(ctx, &apigateway.UpdateRequestValidatorInput{RestApiId: api.Id, RequestValidatorId: validator.Id, PatchOperations: []apigwtypes.PatchOperation{op}})
		return err
	}
	apigwRefused(t, updateValidator(apigwPatchOp(apigwtypes.OpAdd, "/validateRequestBody", "true")), "BadRequestException",
		"Invalid patch path  '/validateRequestBody' specified for op 'add'. Please choose supported operations")
	apigwRefused(t, updateValidator(apigwPatchOp(apigwtypes.OpReplace, "/invalidPath", "true")), "BadRequestException",
		"Invalid patch path  '/invalidPath' specified for op 'replace'. Must be one of: [/name, /validateRequestParameters, /validateRequestBody]")
	apigwRefused(t, updateValidator(apigwPatchOp(apigwtypes.OpReplace, "/name", "")), "BadRequestException", "Request Validator name cannot be blank")
	_, err = c.GetRequestValidator(ctx, &apigateway.GetRequestValidatorInput{RestApiId: aws.String("abcde0"), RequestValidatorId: validator.Id})
	apigwRefused(t, err, "NotFoundException", "Invalid Request Validator identifier specified")

	part, err := c.CreateDocumentationPart(ctx, &apigateway.CreateDocumentationPartInput{RestApiId: api.Id,
		Location: &apigwtypes.DocumentationPartLocation{Type: apigwtypes.DocumentationPartTypeApi}, Properties: aws.String(`{"description":"x"}`)})
	require.NoError(t, err)
	updatePart := func(op apigwtypes.PatchOperation) error {
		_, err := c.UpdateDocumentationPart(ctx, &apigateway.UpdateDocumentationPartInput{RestApiId: api.Id, DocumentationPartId: part.Id, PatchOperations: []apigwtypes.PatchOperation{op}})
		return err
	}
	apigwRefused(t, updatePart(apigwPatchOp(apigwtypes.OpAdd, "/properties", `{"description":"y"}`)), "BadRequestException",
		"Invalid patch path  '/properties' specified for op 'add'. Please choose supported operations")
	apigwRefused(t, updatePart(apigwPatchOp(apigwtypes.OpReplace, "/invalidPath", `{"description":"y"}`)), "BadRequestException",
		"Invalid patch path  '/invalidPath' specified for op 'replace'. Must be one of: [/properties]")
	_, err = c.ImportDocumentationParts(ctx, &apigateway.ImportDocumentationPartsInput{RestApiId: api.Id, Mode: apigwtypes.PutModeOverwrite, Body: []byte(`{'key:value}`)})
	apigwRefused(t, err, "BadRequestException", "Unable to build importer with provided input.")
	_, err = c.DeleteDocumentationPart(ctx, &apigateway.DeleteDocumentationPartInput{RestApiId: aws.String("api_id"), DocumentationPartId: part.Id})
	apigwRefused(t, err, "NotFoundException", "Invalid API identifier specified "+aws.ToString(identity.Account)+":api_id")

	_, err = c.CreateAuthorizer(ctx, &apigateway.CreateAuthorizerInput{RestApiId: aws.String("test-fake-rest-id"), Name: aws.String("fake-auth-name"), Type: apigwtypes.AuthorizerTypeToken,
		AuthorizerUri:  aws.String("arn:aws:apigateway:us-east-1:lambda:path/2015-03-31/functions/arn:aws:lambda:us-east-1:123456789012:function:myApiAuthorizer/invocations"),
		IdentitySource: aws.String("method.request.header.Authorization")})
	apigwRefused(t, err, "ConflictException", "Unable to complete operation due to concurrent modification. Please try again later.")
}

func TestAPIGateway_GatewayResponseAndStagePatchRefusals(t *testing.T) {
	t.Parallel()
	c := apigwClient()
	api := apigwRefusalAPI(t, c, "sdk-refusal-gateway-responses")

	_, err := c.DeleteGatewayResponse(ctx, &apigateway.DeleteGatewayResponseInput{RestApiId: api.Id, ResponseType: apigwtypes.GatewayResponseTypeDefault4xx})
	apigwRefused(t, err, "NotFoundException", "Gateway response type not defined on api")
	updateResponse := func(responseType apigwtypes.GatewayResponseType, op apigwtypes.PatchOperation) error {
		_, err := c.UpdateGatewayResponse(ctx, &apigateway.UpdateGatewayResponseInput{RestApiId: api.Id, ResponseType: responseType, PatchOperations: []apigwtypes.PatchOperation{op}})
		return err
	}
	require.NoError(t, updateResponse(apigwtypes.GatewayResponseTypeDefault4xx, apigwPatchOp(apigwtypes.OpAdd, "/responseTemplates/application~1xml", "<message>$context.error.messageString</message>")))
	got, err := c.GetGatewayResponse(ctx, &apigateway.GetGatewayResponseInput{RestApiId: api.Id, ResponseType: apigwtypes.GatewayResponseTypeDefault4xx})
	require.NoError(t, err)
	assert.Contains(t, got.ResponseTemplates, "application/xml", "the patch path's ~1 decodes to /")
	for _, tc := range []struct {
		responseType apigwtypes.GatewayResponseType
		op           apigwtypes.PatchOperation
		code         string
		message      string
	}{
		{apigwtypes.GatewayResponseTypeDefault4xx, apigwPatchOp(apigwtypes.OpAdd, "/statusCode", "444"), "BadRequestException", "Invalid patch path /statusCode"},
		{apigwtypes.GatewayResponseTypeDefault4xx, apigwPatchOp(apigwtypes.OpAdd, "/wrongPath", "'example.com'"), "BadRequestException", "Invalid patch path /wrongPath"},
		{apigwtypes.GatewayResponseTypeDefault4xx, apigwPatchOp(apigwtypes.OpReplace, "/responseTemplates/application~1xml", ""), "BadRequestException", "Invalid null or empty value in responseTemplates"},
		{apigwtypes.GatewayResponseTypeDefault5xx, apigwPatchOp(apigwtypes.OpReplace, "/responseParameters/gatewayresponse.header.Access-Control-Allow-Origin", "'example.com'"),
			"NotFoundException", "Invalid parameter name specified"},
	} {
		apigwRefused(t, updateResponse(tc.responseType, tc.op), tc.code, tc.message)
	}

	_, err = c.PutMethod(ctx, &apigateway.PutMethodInput{RestApiId: api.Id, ResourceId: api.RootResourceId, HttpMethod: aws.String("GET"), AuthorizationType: aws.String("NONE")})
	require.NoError(t, err)
	_, err = c.PutIntegration(ctx, &apigateway.PutIntegrationInput{RestApiId: api.Id, ResourceId: api.RootResourceId, HttpMethod: aws.String("GET"), Type: apigwtypes.IntegrationTypeMock})
	require.NoError(t, err)
	deployment, err := c.CreateDeployment(ctx, &apigateway.CreateDeploymentInput{RestApiId: api.Id})
	require.NoError(t, err)
	_, err = c.CreateStage(ctx, &apigateway.CreateStageInput{RestApiId: api.Id, StageName: aws.String("dev"), DeploymentId: deployment.Id})
	require.NoError(t, err)
	updateStage := func(op apigwtypes.PatchOperation) error {
		_, err := c.UpdateStage(ctx, &apigateway.UpdateStageInput{RestApiId: api.Id, StageName: aws.String("dev"), PatchOperations: []apigwtypes.PatchOperation{op}})
		return err
	}
	for _, tc := range []struct {
		op      apigwtypes.PatchOperation
		message string
	}{
		{apigwPatchOp(apigwtypes.OpReplace, "/accessLogSettings/randomValue", "updated"), "Invalid accessLogSettings path. Must be one of : [/accessLogSettings/destinationArn, /accessLogSettings/format]"},
		{apigwPatchOp(apigwtypes.OpAdd, "/accessLogSettings", "test"), "Invalid accessLogSettings path. Must be one of : [/accessLogSettings/destinationArn, /accessLogSettings/format]"},
		{apigwPatchOp(apigwtypes.OpRemove, "/accessLogSettings/randomValue", "updated"), "Cannot remove method setting accessLogSettings/randomValue because there is no method setting for this method "},
		{apigwPatchOp(apigwtypes.OpReplace, "/accessLogSettings/format", ""), "Access Log value must not be empty"},
		{apigwPatchOp(apigwtypes.OpRemove, "/*/*", ""), "Cannot remove method setting */* because there is no method setting for this method "},
	} {
		apigwRefused(t, updateStage(tc.op), "BadRequestException", tc.message)
	}
	err = updateStage(apigwPatchOp(apigwtypes.OpReplace, "/tags/tag1", "value1"))
	var badRequest *apigwtypes.BadRequestException
	require.ErrorAs(t, err, &badRequest)
	assert.Contains(t, badRequest.ErrorMessage(), "Invalid method setting path: /tags/tag1. Must be one of: [/deploymentId, /description, ")

	_, err = c.CreateVpcLink(ctx, &apigateway.CreateVpcLinkInput{Name: aws.String("sdk-refusal-link"), TargetArns: []string{"invalid-arn"}})
	apigwRefused(t, err, "BadRequestException", "Invalid ARN. ARN is not well formed invalid-arn")
	_, err = c.GetVpcLink(ctx, &apigateway.GetVpcLinkInput{VpcLinkId: aws.String("invalid-id")})
	apigwRefused(t, err, "NotFoundException", "Invalid Vpc Link identifier specified")
}
