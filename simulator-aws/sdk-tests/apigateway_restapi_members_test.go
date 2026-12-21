package aws_sdk_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/apigateway"
	apigwtypes "github.com/aws/aws-sdk-go-v2/service/apigateway/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAPIGateway_RestApiKeepsItsMembers(t *testing.T) {
	t.Parallel()
	c := apigwClient()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	plain, err := c.CreateRestApi(ctx, &apigateway.CreateRestApiInput{Name: aws.String("sdk-members-default")})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = c.DeleteRestApi(context.Background(), &apigateway.DeleteRestApiInput{RestApiId: plain.Id})
	})
	assert.Equal(t, apigwtypes.ApiKeySourceTypeHeader, plain.ApiKeySource, "the API key source defaults to HEADER")
	require.NotNil(t, plain.EndpointConfiguration)
	assert.Equal(t, []apigwtypes.EndpointType{apigwtypes.EndpointTypeEdge}, plain.EndpointConfiguration.Types, "an API is edge-optimized unless told otherwise")
	assert.Equal(t, apigwtypes.IpAddressTypeIpv4, plain.EndpointConfiguration.IpAddressType)
	assert.False(t, plain.DisableExecuteApiEndpoint)

	policy := `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":"*","Action":"execute-api:Invoke","Resource":"*"}]}`
	created, err := c.CreateRestApi(ctx, &apigateway.CreateRestApiInput{
		Name:                      aws.String("sdk-members"),
		Version:                   aws.String("1.0"),
		BinaryMediaTypes:          []string{"image/png"},
		MinimumCompressionSize:    aws.Int32(1024),
		ApiKeySource:              apigwtypes.ApiKeySourceTypeAuthorizer,
		EndpointConfiguration:     &apigwtypes.EndpointConfiguration{Types: []apigwtypes.EndpointType{apigwtypes.EndpointTypeRegional}},
		Policy:                    aws.String(policy),
		DisableExecuteApiEndpoint: true,
	})
	require.NoError(t, err)
	id := created.Id
	t.Cleanup(func() { _, _ = c.DeleteRestApi(context.Background(), &apigateway.DeleteRestApiInput{RestApiId: id}) })

	got, err := c.GetRestApi(ctx, &apigateway.GetRestApiInput{RestApiId: id})
	require.NoError(t, err)
	assert.Equal(t, "1.0", aws.ToString(got.Version))
	assert.Equal(t, []string{"image/png"}, got.BinaryMediaTypes)
	assert.Equal(t, int32(1024), aws.ToInt32(got.MinimumCompressionSize))
	assert.Equal(t, apigwtypes.ApiKeySourceTypeAuthorizer, got.ApiKeySource)
	assert.Equal(t, []apigwtypes.EndpointType{apigwtypes.EndpointTypeRegional}, got.EndpointConfiguration.Types)
	assert.Equal(t, apigwtypes.IpAddressTypeIpv4, got.EndpointConfiguration.IpAddressType)
	assert.Equal(t, strings.ReplaceAll(policy, `"`, `\"`), aws.ToString(got.Policy), "API Gateway escapes the policy's quotes")
	assert.True(t, got.DisableExecuteApiEndpoint)

	updated, err := c.UpdateRestApi(ctx, &apigateway.UpdateRestApiInput{RestApiId: id, PatchOperations: []apigwtypes.PatchOperation{
		{Op: apigwtypes.OpAdd, Path: aws.String("/binaryMediaTypes/application~1octet-stream")},
		{Op: apigwtypes.OpRemove, Path: aws.String("/binaryMediaTypes/image~1png")},
		{Op: apigwtypes.OpReplace, Path: aws.String("/endpointConfiguration/types/REGIONAL"), Value: aws.String("PRIVATE")},
		{Op: apigwtypes.OpAdd, Path: aws.String("/endpointConfiguration/vpcEndpointIds"), Value: aws.String("vpce-0123456789abcdef0")},
		{Op: apigwtypes.OpReplace, Path: aws.String("/minimumCompressionSize")},
		{Op: apigwtypes.OpReplace, Path: aws.String("/apiKeySource"), Value: aws.String("HEADER")},
		{Op: apigwtypes.OpReplace, Path: aws.String("/disableExecuteApiEndpoint"), Value: aws.String("false")},
		{Op: apigwtypes.OpRemove, Path: aws.String("/description")},
	}})
	require.NoError(t, err)
	assert.Equal(t, []string{"application/octet-stream"}, updated.BinaryMediaTypes)
	assert.Equal(t, []apigwtypes.EndpointType{apigwtypes.EndpointTypePrivate}, updated.EndpointConfiguration.Types)
	assert.Equal(t, apigwtypes.IpAddressTypeDualstack, updated.EndpointConfiguration.IpAddressType, "a private API is dualstack")
	assert.Equal(t, []string{"vpce-0123456789abcdef0"}, updated.EndpointConfiguration.VpcEndpointIds)
	assert.Nil(t, updated.MinimumCompressionSize, "a replace without a value turns compression off")
	assert.Equal(t, apigwtypes.ApiKeySourceTypeHeader, updated.ApiKeySource)
	assert.False(t, updated.DisableExecuteApiEndpoint)

	var bad *apigwtypes.BadRequestException
	_, err = c.UpdateRestApi(ctx, &apigateway.UpdateRestApiInput{RestApiId: id, PatchOperations: []apigwtypes.PatchOperation{
		{Op: apigwtypes.OpReplace, Path: aws.String("/endpointConfiguration/ipAddressType"), Value: aws.String("ipv4")},
	}})
	require.True(t, errors.As(err, &bad), "a private API refuses IPv4 alone: %v", err)
	_, err = c.UpdateRestApi(ctx, &apigateway.UpdateRestApiInput{RestApiId: id, PatchOperations: []apigwtypes.PatchOperation{
		{Op: apigwtypes.OpReplace, Path: aws.String("/rootResourceId"), Value: aws.String("x")},
	}})
	require.True(t, errors.As(err, &bad), "a path the patch table omits is refused: %v", err)
	_, err = c.CreateRestApi(ctx, &apigateway.CreateRestApiInput{
		Name:                  aws.String("sdk-members-private-ipv4"),
		EndpointConfiguration: &apigwtypes.EndpointConfiguration{Types: []apigwtypes.EndpointType{apigwtypes.EndpointTypePrivate}, IpAddressType: apigwtypes.IpAddressTypeIpv4},
	})
	require.True(t, errors.As(err, &bad), "a private API created for IPv4 alone is refused: %v", err)
}

func TestAPIGateway_CreateRestApiClonesFrom(t *testing.T) {
	t.Parallel()
	c := apigwClient()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	src, err := c.CreateRestApi(ctx, &apigateway.CreateRestApiInput{Name: aws.String("sdk-clone-source")})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = c.DeleteRestApi(context.Background(), &apigateway.DeleteRestApiInput{RestApiId: src.Id})
	})
	pets, err := c.CreateResource(ctx, &apigateway.CreateResourceInput{RestApiId: src.Id, ParentId: src.RootResourceId, PathPart: aws.String("pets")})
	require.NoError(t, err)
	pet, err := c.CreateResource(ctx, &apigateway.CreateResourceInput{RestApiId: src.Id, ParentId: pets.Id, PathPart: aws.String("{petId}")})
	require.NoError(t, err)
	_, err = c.PutMethod(ctx, &apigateway.PutMethodInput{RestApiId: src.Id, ResourceId: pet.Id, HttpMethod: aws.String("GET"), AuthorizationType: aws.String("NONE")})
	require.NoError(t, err)
	_, err = c.PutIntegration(ctx, &apigateway.PutIntegrationInput{RestApiId: src.Id, ResourceId: pet.Id, HttpMethod: aws.String("GET"), Type: apigwtypes.IntegrationTypeMock})
	require.NoError(t, err)
	_, err = c.CreateModel(ctx, &apigateway.CreateModelInput{RestApiId: src.Id, Name: aws.String("Pet"), ContentType: aws.String("application/json"), Schema: aws.String(`{"type":"object"}`)})
	require.NoError(t, err)

	clone, err := c.CreateRestApi(ctx, &apigateway.CreateRestApiInput{Name: aws.String("sdk-clone"), CloneFrom: src.Id})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = c.DeleteRestApi(context.Background(), &apigateway.DeleteRestApiInput{RestApiId: clone.Id})
	})
	assert.NotEqual(t, aws.ToString(src.RootResourceId), aws.ToString(clone.RootResourceId))

	resources, err := c.GetResources(ctx, &apigateway.GetResourcesInput{RestApiId: clone.Id})
	require.NoError(t, err)
	byPath := map[string]apigwtypes.Resource{}
	for _, r := range resources.Items {
		byPath[aws.ToString(r.Path)] = r
	}
	require.Contains(t, byPath, "/pets/{petId}", "the clone carries the source's resource tree")
	clonedPet := byPath["/pets/{petId}"]
	assert.NotEqual(t, aws.ToString(pet.Id), aws.ToString(clonedPet.Id), "a cloned resource takes its own ID")
	assert.Equal(t, aws.ToString(byPath["/pets"].Id), aws.ToString(clonedPet.ParentId))

	method, err := c.GetMethod(ctx, &apigateway.GetMethodInput{RestApiId: clone.Id, ResourceId: clonedPet.Id, HttpMethod: aws.String("GET")})
	require.NoError(t, err)
	require.NotNil(t, method.MethodIntegration)
	assert.Equal(t, apigwtypes.IntegrationTypeMock, method.MethodIntegration.Type)
	_, err = c.GetModel(ctx, &apigateway.GetModelInput{RestApiId: clone.Id, ModelName: aws.String("Pet")})
	require.NoError(t, err, "the clone carries the source's models")

	_, err = c.CreateRestApi(ctx, &apigateway.CreateRestApiInput{Name: aws.String("sdk-clone-missing"), CloneFrom: aws.String("nosuchapi1")})
	var notFound *apigwtypes.NotFoundException
	require.True(t, errors.As(err, &notFound), "cloning a missing API answered %v", err)
}
