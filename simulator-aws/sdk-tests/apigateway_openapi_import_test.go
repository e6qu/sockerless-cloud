package aws_sdk_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/apigateway"
	apigwtypes "github.com/aws/aws-sdk-go-v2/service/apigateway/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const apigwPetStoreYAML = `openapi: 3.0.1
info:
  title: sdk-petstore
  description: Imported from YAML
  version: "2024-05-01"
servers:
  - url: https://{restapi}.execute-api.us-east-1.amazonaws.com/{basePath}
    variables:
      restapi:
        default: example
      basePath:
        default: v1/store
x-amazon-apigateway-api-key-source: AUTHORIZER
x-amazon-apigateway-binary-media-types:
  - image/png
x-amazon-apigateway-minimum-compression-size: 2048
x-amazon-apigateway-policy:
  Version: "2012-10-17"
  Statement:
    - Effect: Allow
      Principal: "*"
      Action: execute-api:Invoke
      Resource: "*"
x-amazon-apigateway-request-validators:
  all:
    validateRequestBody: true
    validateRequestParameters: true
  params:
    validateRequestBody: false
    validateRequestParameters: true
x-amazon-apigateway-request-validator: params
x-amazon-apigateway-gateway-responses:
  DEFAULT_4XX:
    statusCode: "400"
    responseTemplates:
      application/json: '{"message":$context.error.messageString}'
paths:
  /pets:
    get:
      operationId: ListPets
      security:
        - api_key: []
      parameters:
        - name: limit
          in: query
          required: false
          schema:
            type: integer
      responses:
        200:
          description: the pets
          headers:
            X-Next:
              schema:
                type: string
          content:
            application/json:
              schema:
                $ref: "#/components/schemas/Pets"
      x-amazon-apigateway-integration:
        type: http
        httpMethod: GET
        uri: https://pets.example.com/pets
        passthroughBehavior: when_no_templates
        requestParameters:
          integration.request.querystring.limit: method.request.querystring.limit
        responses:
          default:
            statusCode: "200"
            responseParameters:
              method.response.header.X-Next: integration.response.header.X-Next
    post:
      operationId: CreatePet
      x-amazon-apigateway-request-validator: all
      requestBody:
        content:
          application/json:
            schema:
              $ref: "#/components/schemas/Pet"
      responses:
        "201":
          description: created
      x-amazon-apigateway-integration:
        type: mock
        requestTemplates:
          application/json: '{"statusCode": 201}'
        responses:
          default:
            statusCode: "201"
  /pets/{petId}:
    parameters:
      - name: petId
        in: path
        required: true
        schema:
          type: string
    get:
      operationId: GetPet
      security:
        - cognito:
            - pets/read
      responses:
        "200":
          description: a pet
      x-amazon-apigateway-integration:
        type: aws_proxy
        httpMethod: POST
        uri: arn:aws:apigateway:us-east-1:lambda:path/2015-03-31/functions/arn:aws:lambda:us-east-1:000000000000:function:pets/invocations
        timeoutInMillis: 5000
components:
  schemas:
    Pet:
      type: object
      properties:
        name:
          type: string
    Pets:
      type: array
      items:
        $ref: "#/components/schemas/Pet"
  securitySchemes:
    api_key:
      type: apiKey
      name: x-api-key
      in: header
    cognito:
      type: apiKey
      name: Authorization
      in: header
      x-amazon-apigateway-authtype: cognito_user_pools
      x-amazon-apigateway-authorizer:
        type: cognito_user_pools
        providerARNs:
          - arn:aws:cognito-idp:us-east-1:000000000000:userpool/us-east-1_pets
`

func apigwResourcePaths(t *testing.T, ctx context.Context, c *apigateway.Client, apiId *string) map[string]apigwtypes.Resource {
	t.Helper()
	out, err := c.GetResources(ctx, &apigateway.GetResourcesInput{RestApiId: apiId, Embed: []string{"methods"}})
	require.NoError(t, err)
	paths := map[string]apigwtypes.Resource{}
	for _, item := range out.Items {
		paths[aws.ToString(item.Path)] = item
	}
	return paths
}

func TestAPIGateway_ImportRestApiBuildsTheDocumentedApi(t *testing.T) {
	t.Parallel()
	c := apigwClient()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	api, err := c.ImportRestApi(ctx, &apigateway.ImportRestApiInput{
		Body:       []byte(apigwPetStoreYAML),
		Parameters: map[string]string{"endpointConfigurationTypes": "REGIONAL"},
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = c.DeleteRestApi(context.Background(), &apigateway.DeleteRestApiInput{RestApiId: api.Id})
	})
	assert.Equal(t, "sdk-petstore", aws.ToString(api.Name))
	assert.Equal(t, "Imported from YAML", aws.ToString(api.Description))
	assert.Equal(t, "2024-05-01", aws.ToString(api.Version))
	assert.Equal(t, apigwtypes.ApiKeySourceTypeAuthorizer, api.ApiKeySource)
	assert.Equal(t, []string{"image/png"}, api.BinaryMediaTypes)
	assert.Equal(t, int32(2048), aws.ToInt32(api.MinimumCompressionSize))
	assert.Contains(t, aws.ToString(api.Policy), "execute-api:Invoke")
	assert.Equal(t, []apigwtypes.EndpointType{apigwtypes.EndpointTypeRegional}, api.EndpointConfiguration.Types)
	assert.Empty(t, api.Warnings)

	paths := apigwResourcePaths(t, ctx, c, api.Id)
	require.Contains(t, paths, "/pets/{petId}", "basepath=ignore drops the servers' base path and nests each segment")
	assert.Equal(t, aws.ToString(paths["/pets"].Id), aws.ToString(paths["/pets/{petId}"].ParentId))
	assert.Equal(t, "{petId}", aws.ToString(paths["/pets/{petId}"].PathPart))

	validators, err := c.GetRequestValidators(ctx, &apigateway.GetRequestValidatorsInput{RestApiId: api.Id})
	require.NoError(t, err)
	validatorIDs := map[string]string{}
	for _, v := range validators.Items {
		validatorIDs[aws.ToString(v.Name)] = aws.ToString(v.Id)
	}
	require.Len(t, validatorIDs, 2)

	list := paths["/pets"].ResourceMethods["GET"]
	assert.Equal(t, "ListPets", aws.ToString(list.OperationName))
	assert.Equal(t, "NONE", aws.ToString(list.AuthorizationType))
	assert.True(t, aws.ToBool(list.ApiKeyRequired), "an x-api-key security requirement requires an API key")
	assert.Equal(t, map[string]bool{"method.request.querystring.limit": false}, list.RequestParameters)
	assert.Equal(t, validatorIDs["params"], aws.ToString(list.RequestValidatorId), "the document-level validator applies")
	require.Contains(t, list.MethodResponses, "200")
	assert.Equal(t, map[string]string{"application/json": "Pets"}, list.MethodResponses["200"].ResponseModels)
	assert.Equal(t, map[string]bool{"method.response.header.X-Next": false}, list.MethodResponses["200"].ResponseParameters)
	require.NotNil(t, list.MethodIntegration)
	assert.Equal(t, apigwtypes.IntegrationTypeHttp, list.MethodIntegration.Type)
	assert.Equal(t, "WHEN_NO_TEMPLATES", aws.ToString(list.MethodIntegration.PassthroughBehavior))
	require.Contains(t, list.MethodIntegration.IntegrationResponses, "200")
	assert.Equal(t, "", aws.ToString(list.MethodIntegration.IntegrationResponses["200"].SelectionPattern), "the default response has no selection pattern")

	create := paths["/pets"].ResourceMethods["POST"]
	assert.Equal(t, map[string]string{"application/json": "Pet"}, create.RequestModels)
	assert.Equal(t, validatorIDs["all"], aws.ToString(create.RequestValidatorId), "an operation's validator overrides the document's")

	get := paths["/pets/{petId}"].ResourceMethods["GET"]
	assert.Equal(t, "COGNITO_USER_POOLS", aws.ToString(get.AuthorizationType))
	assert.Equal(t, []string{"pets/read"}, get.AuthorizationScopes)
	assert.Equal(t, map[string]bool{"method.request.path.petId": true}, get.RequestParameters, "path-level parameters apply to each operation")
	require.NotNil(t, get.MethodIntegration)
	assert.Equal(t, apigwtypes.IntegrationTypeAwsProxy, get.MethodIntegration.Type)
	assert.Equal(t, int32(5000), get.MethodIntegration.TimeoutInMillis)

	authorizer, err := c.GetAuthorizer(ctx, &apigateway.GetAuthorizerInput{RestApiId: api.Id, AuthorizerId: get.AuthorizerId})
	require.NoError(t, err)
	assert.Equal(t, "cognito", aws.ToString(authorizer.Name))
	assert.Equal(t, apigwtypes.AuthorizerTypeCognitoUserPools, authorizer.Type)
	assert.Equal(t, "method.request.header.Authorization", aws.ToString(authorizer.IdentitySource))

	pets, err := c.GetModel(ctx, &apigateway.GetModelInput{RestApiId: api.Id, ModelName: aws.String("Pets")})
	require.NoError(t, err)
	assert.Contains(t, aws.ToString(pets.Schema), "https://apigateway.amazonaws.com/restapis/"+aws.ToString(api.Id)+"/models/Pet",
		"a model's local references point at the API's model")
	response, err := c.GetGatewayResponse(ctx, &apigateway.GetGatewayResponseInput{RestApiId: api.Id, ResponseType: apigwtypes.GatewayResponseTypeDefault4xx})
	require.NoError(t, err)
	assert.Equal(t, "400", aws.ToString(response.StatusCode))
	assert.False(t, response.DefaultResponse)

	prepended, err := c.ImportRestApi(ctx, &apigateway.ImportRestApiInput{Body: []byte(apigwPetStoreYAML), Parameters: map[string]string{"basepath": "prepend"}})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = c.DeleteRestApi(context.Background(), &apigateway.DeleteRestApiInput{RestApiId: prepended.Id})
	})
	assert.Contains(t, apigwResourcePaths(t, ctx, c, prepended.Id), "/v1/store/pets/{petId}")
	split, err := c.ImportRestApi(ctx, &apigateway.ImportRestApiInput{Body: []byte(apigwPetStoreYAML), Parameters: map[string]string{"basepath": "split"}})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = c.DeleteRestApi(context.Background(), &apigateway.DeleteRestApiInput{RestApiId: split.Id})
	})
	assert.Contains(t, apigwResourcePaths(t, ctx, c, split.Id), "/store/pets/{petId}", "split drops the base path's first segment")
}

func TestAPIGateway_ImportRestApiRefusals(t *testing.T) {
	t.Parallel()
	c := apigwClient()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	_, err := c.ImportRestApi(ctx, &apigateway.ImportRestApiInput{Body: []byte("openapi: [3.0\n  paths: {")})
	requireAPIGWError[*apigwtypes.BadRequestException](t, err)
	_, err = c.ImportRestApi(ctx, &apigateway.ImportRestApiInput{Body: []byte(`{"info":{"title":"neither"}}`)})
	requireAPIGWError[*apigwtypes.BadRequestException](t, err)

	broken := `{"openapi":"3.0.1","info":{"title":"sdk-import-broken"},"paths":{"/x":{"get":{
		"responses":{"200":{"description":"ok"}},
		"x-amazon-apigateway-integration":{"type":"http","uri":"https://x.example.com"}}}}}`
	_, err = c.ImportRestApi(ctx, &apigateway.ImportRestApiInput{Body: []byte(broken)})
	requireAPIGWError[*apigwtypes.BadRequestException](t, err)
	assert.Contains(t, err.Error(), "Errors found during import")
	assert.Contains(t, err.Error(), "Unable to put integration on 'GET' for resource at path '/x'")
	apis, err := c.GetRestApis(ctx, &apigateway.GetRestApisInput{})
	require.NoError(t, err)
	for _, a := range apis.Items {
		assert.NotEqual(t, "sdk-import-broken", aws.ToString(a.Name), "a failed import leaves no API behind")
	}

	warned := `{"openapi":"3.0.1","info":{"title":"sdk-import-warned"},"paths":{"/x":{"get":{
		"security":[{"missing":[]}],"responses":{"200":{"description":"ok"}}}}}}`
	_, err = c.ImportRestApi(ctx, &apigateway.ImportRestApiInput{Body: []byte(warned), FailOnWarnings: true})
	requireAPIGWError[*apigwtypes.BadRequestException](t, err)
	assert.Contains(t, err.Error(), "Warnings found during import")
	api, err := c.ImportRestApi(ctx, &apigateway.ImportRestApiInput{Body: []byte(warned)})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = c.DeleteRestApi(context.Background(), &apigateway.DeleteRestApiInput{RestApiId: api.Id})
	})
	require.Len(t, api.Warnings, 1)
	assert.True(t, strings.Contains(api.Warnings[0], "missing"), api.Warnings[0])
}

func TestAPIGateway_PutRestApiMergesOrOverwrites(t *testing.T) {
	t.Parallel()
	c := apigwClient()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	api, err := c.ImportRestApi(ctx, &apigateway.ImportRestApiInput{Body: []byte(apigwPetStoreYAML)})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = c.DeleteRestApi(context.Background(), &apigateway.DeleteRestApiInput{RestApiId: api.Id})
	})
	owners := []byte(`{"openapi":"3.0.1","info":{"title":"sdk-petstore"},"paths":{"/owners":{"get":{"operationId":"ListOwners",
		"responses":{"200":{"description":"ok"}},"x-amazon-apigateway-integration":{"type":"mock","responses":{"default":{"statusCode":"200"}}}}}}}`)

	_, err = c.PutRestApi(ctx, &apigateway.PutRestApiInput{RestApiId: api.Id, Body: owners, Mode: apigwtypes.PutModeMerge})
	require.NoError(t, err)
	merged := apigwResourcePaths(t, ctx, c, api.Id)
	assert.Contains(t, merged, "/pets/{petId}", "merge keeps what the document leaves out")
	assert.Contains(t, merged, "/owners")
	_, err = c.GetModel(ctx, &apigateway.GetModelInput{RestApiId: api.Id, ModelName: aws.String("Pet")})
	require.NoError(t, err)

	broken := []byte(`{"openapi":"3.0.1","info":{"title":"sdk-petstore"},"paths":{"/broken":{"get":{
		"responses":{"200":{"description":"ok"}},"x-amazon-apigateway-integration":{"type":"aws","uri":"not-an-arn","httpMethod":"POST"}}}}}`)
	_, err = c.PutRestApi(ctx, &apigateway.PutRestApiInput{RestApiId: api.Id, Body: broken, Mode: apigwtypes.PutModeOverwrite})
	requireAPIGWError[*apigwtypes.BadRequestException](t, err)
	assert.Contains(t, apigwResourcePaths(t, ctx, c, api.Id), "/pets/{petId}", "a refused overwrite leaves the API as it was")

	_, err = c.PutRestApi(ctx, &apigateway.PutRestApiInput{RestApiId: api.Id, Body: owners, Mode: apigwtypes.PutModeOverwrite})
	require.NoError(t, err)
	overwritten := apigwResourcePaths(t, ctx, c, api.Id)
	assert.NotContains(t, overwritten, "/pets")
	assert.Equal(t, "ListOwners", aws.ToString(overwritten["/owners"].ResourceMethods["GET"].OperationName))
	_, err = c.GetModel(ctx, &apigateway.GetModelInput{RestApiId: api.Id, ModelName: aws.String("Pet")})
	requireAPIGWError[*apigwtypes.NotFoundException](t, err)
}
