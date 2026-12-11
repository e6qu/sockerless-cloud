package aws_sdk_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/apigateway"
	apigwtypes "github.com/aws/aws-sdk-go-v2/service/apigateway/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func apigwPatchOp(op apigwtypes.Op, path, value string) apigwtypes.PatchOperation {
	p := apigwtypes.PatchOperation{Op: op, Path: aws.String(path)}
	if value != "" {
		p.Value = aws.String(value)
	}
	return p
}

func requireAPIGWError[E error](t *testing.T, err error) {
	t.Helper()
	var target E
	require.Error(t, err)
	require.True(t, errors.As(err, &target), "want %T, got %v", target, err)
}

func TestAPIGateway_MethodAndIntegrationKeepTheirMembers(t *testing.T) {
	t.Parallel()
	c := apigwClient()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	api, err := c.CreateRestApi(ctx, &apigateway.CreateRestApiInput{
		Name:                  aws.String("sdk-method-members"),
		EndpointConfiguration: &apigwtypes.EndpointConfiguration{Types: []apigwtypes.EndpointType{apigwtypes.EndpointTypeRegional}},
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = c.DeleteRestApi(context.Background(), &apigateway.DeleteRestApiInput{RestApiId: api.Id})
	})
	pets, err := c.CreateResource(ctx, &apigateway.CreateResourceInput{RestApiId: api.Id, ParentId: api.RootResourceId, PathPart: aws.String("pets")})
	require.NoError(t, err)
	pet, err := c.CreateResource(ctx, &apigateway.CreateResourceInput{RestApiId: api.Id, ParentId: pets.Id, PathPart: aws.String("{id}")})
	require.NoError(t, err)

	validator, err := c.CreateRequestValidator(ctx, &apigateway.CreateRequestValidatorInput{RestApiId: api.Id, Name: aws.String("params"), ValidateRequestParameters: true})
	require.NoError(t, err)
	pool, err := c.CreateAuthorizer(ctx, &apigateway.CreateAuthorizerInput{
		RestApiId: api.Id, Name: aws.String("pool"), Type: apigwtypes.AuthorizerTypeCognitoUserPools,
		ProviderARNs:   []string{"arn:aws:cognito-idp:us-east-1:000000000000:userpool/us-east-1_example"},
		IdentitySource: aws.String("method.request.header.Authorization"),
	})
	require.NoError(t, err)
	_, err = c.CreateAuthorizer(ctx, &apigateway.CreateAuthorizerInput{RestApiId: api.Id, Name: aws.String("no-uri"), Type: apigwtypes.AuthorizerTypeToken,
		IdentitySource: aws.String("method.request.header.Authorization")})
	requireAPIGWError[*apigwtypes.BadRequestException](t, err)

	_, err = c.PutMethod(ctx, &apigateway.PutMethodInput{RestApiId: api.Id, ResourceId: pet.Id, HttpMethod: aws.String("GET"),
		AuthorizationType: aws.String("CUSTOM"), AuthorizerId: pool.Id})
	requireAPIGWError[*apigwtypes.BadRequestException](t, err)
	_, err = c.PutMethod(ctx, &apigateway.PutMethodInput{RestApiId: api.Id, ResourceId: pet.Id, HttpMethod: aws.String("GET"),
		AuthorizationType: aws.String("NONE"), AuthorizationScopes: []string{"pets/read"}})
	requireAPIGWError[*apigwtypes.BadRequestException](t, err)

	method, err := c.PutMethod(ctx, &apigateway.PutMethodInput{
		RestApiId: api.Id, ResourceId: pet.Id, HttpMethod: aws.String("GET"),
		AuthorizationType:   aws.String("COGNITO_USER_POOLS"),
		AuthorizerId:        pool.Id,
		AuthorizationScopes: []string{"pets/read", "pets/admin"},
		ApiKeyRequired:      true,
		OperationName:       aws.String("GetPet"),
		RequestValidatorId:  validator.Id,
		RequestParameters:   map[string]bool{"method.request.path.id": true},
	})
	require.NoError(t, err)
	assert.Equal(t, pool.Id, method.AuthorizerId)
	assert.Equal(t, "GetPet", aws.ToString(method.OperationName))
	assert.Equal(t, validator.Id, method.RequestValidatorId)
	assert.True(t, aws.ToBool(method.ApiKeyRequired))
	_, err = c.PutMethod(ctx, &apigateway.PutMethodInput{RestApiId: api.Id, ResourceId: pet.Id, HttpMethod: aws.String("GET"), AuthorizationType: aws.String("NONE")})
	requireAPIGWError[*apigwtypes.ConflictException](t, err)

	_, err = c.PutIntegration(ctx, &apigateway.PutIntegrationInput{RestApiId: api.Id, ResourceId: pet.Id, HttpMethod: aws.String("GET"),
		Type: apigwtypes.IntegrationTypeHttp, Uri: aws.String("https://pets.example.com/{id}")})
	requireAPIGWError[*apigwtypes.BadRequestException](t, err)
	_, err = c.PutIntegration(ctx, &apigateway.PutIntegrationInput{RestApiId: api.Id, ResourceId: pet.Id, HttpMethod: aws.String("GET"),
		Type: apigwtypes.IntegrationTypeHttp, IntegrationHttpMethod: aws.String("GET"), Uri: aws.String("https://pets.example.com/{id}"),
		CacheKeyParameters: []string{"method.request.querystring.page"}})
	requireAPIGWError[*apigwtypes.BadRequestException](t, err)

	integration, err := c.PutIntegration(ctx, &apigateway.PutIntegrationInput{
		RestApiId: api.Id, ResourceId: pet.Id, HttpMethod: aws.String("GET"),
		Type:                  apigwtypes.IntegrationTypeHttp,
		IntegrationHttpMethod: aws.String("GET"),
		Uri:                   aws.String("https://pets.example.com/{id}"),
		Credentials:           aws.String("arn:aws:iam::000000000000:role/apigw-pets"),
		RequestParameters:     map[string]string{"integration.request.path.id": "method.request.path.id"},
		CacheKeyParameters:    []string{"method.request.path.id"},
		TimeoutInMillis:       aws.Int32(45000),
		TlsConfig:             &apigwtypes.TlsConfig{InsecureSkipVerification: true},
	})
	require.NoError(t, err, "a regional API may raise the timeout past 29 seconds")
	assert.Equal(t, "GET", aws.ToString(integration.HttpMethod))
	assert.Equal(t, apigwtypes.ConnectionTypeInternet, integration.ConnectionType, "the connection type defaults to INTERNET")
	assert.Equal(t, "WHEN_NO_MATCH", aws.ToString(integration.PassthroughBehavior))
	assert.Equal(t, aws.ToString(pet.Id), aws.ToString(integration.CacheNamespace), "the cache namespace defaults to the resource ID")
	assert.Equal(t, []string{"method.request.path.id"}, integration.CacheKeyParameters)
	assert.Equal(t, int32(45000), integration.TimeoutInMillis)
	assert.Equal(t, "arn:aws:iam::000000000000:role/apigw-pets", aws.ToString(integration.Credentials))
	require.NotNil(t, integration.TlsConfig)
	assert.True(t, integration.TlsConfig.InsecureSkipVerification)

	_, err = c.PutMethodResponse(ctx, &apigateway.PutMethodResponseInput{RestApiId: api.Id, ResourceId: pet.Id, HttpMethod: aws.String("GET"),
		StatusCode: aws.String("200"), ResponseParameters: map[string]bool{"method.response.header.ETag": false}})
	require.NoError(t, err)
	_, err = c.PutIntegrationResponse(ctx, &apigateway.PutIntegrationResponseInput{RestApiId: api.Id, ResourceId: pet.Id, HttpMethod: aws.String("GET"),
		StatusCode: aws.String("200"), ResponseParameters: map[string]string{"method.response.header.ETag": "integration.response.header.ETag"}})
	require.NoError(t, err)

	got, err := c.GetMethod(ctx, &apigateway.GetMethodInput{RestApiId: api.Id, ResourceId: pet.Id, HttpMethod: aws.String("GET")})
	require.NoError(t, err)
	assert.Equal(t, []string{"pets/read", "pets/admin"}, got.AuthorizationScopes)
	require.Contains(t, got.MethodResponses, "200", "GetMethod carries the method responses")
	assert.Equal(t, map[string]bool{"method.response.header.ETag": false}, got.MethodResponses["200"].ResponseParameters)
	require.NotNil(t, got.MethodIntegration)
	require.Contains(t, got.MethodIntegration.IntegrationResponses, "200", "the integration carries its integration responses")

	updated, err := c.UpdateMethod(ctx, &apigateway.UpdateMethodInput{RestApiId: api.Id, ResourceId: pet.Id, HttpMethod: aws.String("GET"),
		PatchOperations: []apigwtypes.PatchOperation{
			apigwPatchOp(apigwtypes.OpReplace, "/operationName", "ReadPet"),
			apigwPatchOp(apigwtypes.OpAdd, "/requestParameters/method.request.querystring.fields", "false"),
			apigwPatchOp(apigwtypes.OpRemove, "/authorizationScopes", "pets/admin"),
		}})
	require.NoError(t, err)
	assert.Equal(t, "ReadPet", aws.ToString(updated.OperationName))
	assert.Equal(t, map[string]bool{"method.request.path.id": true, "method.request.querystring.fields": false}, updated.RequestParameters)
	assert.Equal(t, []string{"pets/read"}, updated.AuthorizationScopes)
	_, err = c.UpdateMethod(ctx, &apigateway.UpdateMethodInput{RestApiId: api.Id, ResourceId: pet.Id, HttpMethod: aws.String("GET"),
		PatchOperations: []apigwtypes.PatchOperation{apigwPatchOp(apigwtypes.OpAdd, "/operationName", "Nope")}})
	requireAPIGWError[*apigwtypes.BadRequestException](t, err)

	patched, err := c.UpdateIntegration(ctx, &apigateway.UpdateIntegrationInput{RestApiId: api.Id, ResourceId: pet.Id, HttpMethod: aws.String("GET"),
		PatchOperations: []apigwtypes.PatchOperation{
			apigwPatchOp(apigwtypes.OpAdd, "/requestTemplates/application~1json", `{"id":"$input.params('id')"}`),
			apigwPatchOp(apigwtypes.OpReplace, "/tlsConfig/insecureSkipVerification", "false"),
			apigwPatchOp(apigwtypes.OpReplace, "/connectionType", "VPC_LINK"),
			apigwPatchOp(apigwtypes.OpReplace, "/connectionId", "vpclink1"),
		}})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"application/json": `{"id":"$input.params('id')"}`}, patched.RequestTemplates)
	assert.False(t, patched.TlsConfig.InsecureSkipVerification)
	assert.Equal(t, apigwtypes.ConnectionTypeVpcLink, patched.ConnectionType)
	assert.Equal(t, "vpclink1", aws.ToString(patched.ConnectionId))
	_, err = c.UpdateIntegration(ctx, &apigateway.UpdateIntegrationInput{RestApiId: api.Id, ResourceId: pet.Id, HttpMethod: aws.String("GET"),
		PatchOperations: []apigwtypes.PatchOperation{apigwPatchOp(apigwtypes.OpReplace, "/type", "MOCK")}})
	requireAPIGWError[*apigwtypes.BadRequestException](t, err)

	response, err := c.UpdateIntegrationResponse(ctx, &apigateway.UpdateIntegrationResponseInput{RestApiId: api.Id, ResourceId: pet.Id,
		HttpMethod: aws.String("GET"), StatusCode: aws.String("200"),
		PatchOperations: []apigwtypes.PatchOperation{
			apigwPatchOp(apigwtypes.OpReplace, "/selectionPattern", "2\\d{2}"),
			apigwPatchOp(apigwtypes.OpAdd, "/responseTemplates/application~1json", "$input.json('$')"),
			apigwPatchOp(apigwtypes.OpRemove, "/responseParameters/method.response.header.ETag", ""),
		}})
	require.NoError(t, err)
	assert.Equal(t, "2\\d{2}", aws.ToString(response.SelectionPattern))
	assert.Equal(t, map[string]string{"application/json": "$input.json('$')"}, response.ResponseTemplates)
	assert.Empty(t, response.ResponseParameters)

	authorizer, err := c.UpdateAuthorizer(ctx, &apigateway.UpdateAuthorizerInput{RestApiId: api.Id, AuthorizerId: pool.Id,
		PatchOperations: []apigwtypes.PatchOperation{
			apigwPatchOp(apigwtypes.OpReplace, "/name", "users"),
			apigwPatchOp(apigwtypes.OpReplace, "/authorizerResultTtlInSeconds", "120"),
			apigwPatchOp(apigwtypes.OpAdd, "/providerARNs", "arn:aws:cognito-idp:us-east-1:000000000000:userpool/us-east-1_second"),
		}})
	require.NoError(t, err)
	assert.Equal(t, "users", aws.ToString(authorizer.Name))
	assert.Equal(t, int32(120), aws.ToInt32(authorizer.AuthorizerResultTtlInSeconds))
	assert.Len(t, authorizer.ProviderARNs, 2)
	_, err = c.UpdateAuthorizer(ctx, &apigateway.UpdateAuthorizerInput{RestApiId: api.Id, AuthorizerId: pool.Id,
		PatchOperations: []apigwtypes.PatchOperation{apigwPatchOp(apigwtypes.OpReplace, "/providerARNs", "arn:aws:cognito-idp:us-east-1:000000000000:userpool/x")}})
	requireAPIGWError[*apigwtypes.BadRequestException](t, err)

	listed, err := c.GetResources(ctx, &apigateway.GetResourcesInput{RestApiId: api.Id})
	require.NoError(t, err)
	byPath := map[string]apigwtypes.Resource{}
	for _, item := range listed.Items {
		byPath[aws.ToString(item.Path)] = item
	}
	require.Contains(t, byPath, "/pets/{id}", "a nested resource lists under its full path")
	require.Contains(t, byPath["/pets/{id}"].ResourceMethods, "GET")
	assert.Nil(t, byPath["/pets/{id}"].ResourceMethods["GET"].OperationName, "without embed only the method names list")
	embedded, err := c.GetResource(ctx, &apigateway.GetResourceInput{RestApiId: api.Id, ResourceId: pet.Id, Embed: []string{"methods"}})
	require.NoError(t, err)
	assert.Equal(t, "ReadPet", aws.ToString(embedded.ResourceMethods["GET"].OperationName), "embed=methods carries each whole method")

	_, err = c.DeleteResource(ctx, &apigateway.DeleteResourceInput{RestApiId: api.Id, ResourceId: pets.Id})
	require.NoError(t, err)
	_, err = c.GetResource(ctx, &apigateway.GetResourceInput{RestApiId: api.Id, ResourceId: pet.Id})
	requireAPIGWError[*apigwtypes.NotFoundException](t, err)
	_, err = c.GetMethod(ctx, &apigateway.GetMethodInput{RestApiId: api.Id, ResourceId: pet.Id, HttpMethod: aws.String("GET")})
	requireAPIGWError[*apigwtypes.NotFoundException](t, err)
}
