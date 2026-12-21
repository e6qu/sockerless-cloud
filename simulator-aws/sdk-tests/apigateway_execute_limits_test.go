package aws_sdk_test

import (
	"net/http"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/apigateway"
	apigwtypes "github.com/aws/aws-sdk-go-v2/service/apigateway/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// apigwMockMethod puts a MOCK method answering 200 with body on the
// resource.
func apigwMockMethod(t *testing.T, c *apigateway.Client, apiID, resourceID, method string, in apigateway.PutMethodInput, body string) {
	t.Helper()
	in.RestApiId, in.ResourceId, in.HttpMethod = aws.String(apiID), aws.String(resourceID), aws.String(method)
	if in.AuthorizationType == nil {
		in.AuthorizationType = aws.String("NONE")
	}
	_, err := c.PutMethod(ctx, &in)
	require.NoError(t, err)
	_, err = c.PutIntegration(ctx, &apigateway.PutIntegrationInput{
		RestApiId: aws.String(apiID), ResourceId: aws.String(resourceID), HttpMethod: aws.String(method), Type: apigwtypes.IntegrationTypeMock,
		RequestTemplates: map[string]string{"application/json": `{"statusCode": 200}`},
	})
	require.NoError(t, err)
	_, err = c.PutMethodResponse(ctx, &apigateway.PutMethodResponseInput{
		RestApiId: aws.String(apiID), ResourceId: aws.String(resourceID), HttpMethod: aws.String(method), StatusCode: aws.String("200"),
	})
	require.NoError(t, err)
	_, err = c.PutIntegrationResponse(ctx, &apigateway.PutIntegrationResponseInput{
		RestApiId: aws.String(apiID), ResourceId: aws.String(resourceID), HttpMethod: aws.String(method), StatusCode: aws.String("200"),
		ResponseTemplates: map[string]string{"application/json": body},
	})
	require.NoError(t, err)
}

// TestAPIGateway_ExecuteStageThrottles covers a stage's own throttles: a
// method's setting throttles that method, the stage's */* default every
// other method, each in its own bucket, without an API key.
func TestAPIGateway_ExecuteStageThrottles(t *testing.T) {
	t.Parallel()
	c := apigwClient()
	apiID, ids := apigwRestAPI(t, c, "execute-stage-throttle", "/limited", "/open", "/other")
	for _, path := range []string{"/limited", "/open", "/other"} {
		apigwMockMethod(t, c, apiID, ids[path], "GET", apigateway.PutMethodInput{}, `{"ok": true}`)
	}
	apigwDeploy(t, c, apiID, "prod", nil)
	_, err := c.UpdateStage(ctx, &apigateway.UpdateStageInput{
		RestApiId: aws.String(apiID), StageName: aws.String("prod"),
		PatchOperations: []apigwtypes.PatchOperation{
			apigwPatch("/~1limited/GET/throttling/burstLimit", "1"),
			apigwPatch("/~1limited/GET/throttling/rateLimit", "0.001"),
			apigwPatch("/*/*/throttling/burstLimit", "2"),
			apigwPatch("/*/*/throttling/rateLimit", "0.001"),
		},
	})
	require.NoError(t, err)

	require.Equal(t, http.StatusOK, apigwInvoke(t, apiID, http.MethodGet, "/prod/limited", "", nil).status)
	throttled := apigwInvoke(t, apiID, http.MethodGet, "/prod/limited", "", nil)
	assert.Equal(t, http.StatusTooManyRequests, throttled.status, "the method's burst of 1 admits one request")
	assert.JSONEq(t, `{"message":"Too Many Requests"}`, throttled.body)

	for _, path := range []string{"/prod/open", "/prod/other"} {
		require.Equal(t, http.StatusOK, apigwInvoke(t, apiID, http.MethodGet, path, "", nil).status)
		require.Equal(t, http.StatusOK, apigwInvoke(t, apiID, http.MethodGet, path, "", nil).status, "each method has its own bucket of 2")
		assert.Equal(t, http.StatusTooManyRequests, apigwInvoke(t, apiID, http.MethodGet, path, "", nil).status)
	}
}

// TestAPIGateway_ExecuteRequestBodyValidation covers a request validator
// checking the body against the method's model for the request's content
// type, a model another model's $ref names, and a content type no model
// covers.
func TestAPIGateway_ExecuteRequestBodyValidation(t *testing.T) {
	t.Parallel()
	c := apigwClient()
	apiID, ids := apigwRestAPI(t, c, "execute-body-validation", "/pets")
	_, err := c.CreateModel(ctx, &apigateway.CreateModelInput{
		RestApiId: aws.String(apiID), Name: aws.String("Price"), ContentType: aws.String("application/json"),
		Schema: aws.String(`{"type": "number", "minimum": 25, "maximum": 500}`),
	})
	require.NoError(t, err)
	_, err = c.CreateModel(ctx, &apigateway.CreateModelInput{
		RestApiId: aws.String(apiID), Name: aws.String("Pet"), ContentType: aws.String("application/json"),
		Schema: aws.String(`{"$schema": "http://json-schema.org/draft-04/schema#", "type": "object", "required": ["type", "price"],
			"properties": {"type": {"type": "string", "enum": ["dog", "cat"]},
			"price": {"$ref": "https://apigateway.amazonaws.com/restapis/` + apiID + `/models/Price"}}}`),
	})
	require.NoError(t, err)
	validator, err := c.CreateRequestValidator(ctx, &apigateway.CreateRequestValidatorInput{
		RestApiId: aws.String(apiID), Name: aws.String("body"), ValidateRequestBody: true,
	})
	require.NoError(t, err)
	apigwMockMethod(t, c, apiID, ids["/pets"], "POST", apigateway.PutMethodInput{
		RequestValidatorId: validator.Id, RequestModels: map[string]string{"application/json": "Pet"},
	}, `{"created": true}`)
	_, err = c.PutGatewayResponse(ctx, &apigateway.PutGatewayResponseInput{
		RestApiId: aws.String(apiID), ResponseType: apigwtypes.GatewayResponseTypeBadRequestBody,
		ResponseTemplates: map[string]string{"application/json": `{"message": $context.error.messageString, "reason": "$context.error.validationErrorString"}`},
	})
	require.NoError(t, err)
	apigwDeploy(t, c, apiID, "prod", nil)
	jsonType := map[string]string{"Content-Type": "application/json"}

	ok := apigwInvoke(t, apiID, http.MethodPost, "/prod/pets", `{"type": "dog", "price": 400}`, jsonType)
	require.Equal(t, http.StatusOK, ok.status, ok.body)
	assert.JSONEq(t, `{"created": true}`, ok.body)

	for _, body := range []string{`{"type": "dog", "price": 4000}`, `{"type": "fish", "price": 30}`, `{"type": "dog"}`, `not json`} {
		refused := apigwInvoke(t, apiID, http.MethodPost, "/prod/pets", body, jsonType)
		assert.Equal(t, http.StatusBadRequest, refused.status, body)
		assert.Equal(t, "BadRequestException", refused.header.Get("X-Amzn-Errortype"), body)
		assert.Contains(t, refused.body, `"message": "Invalid request body"`, body)
		assert.NotContains(t, refused.body, `"reason": ""`, "the gateway response reads why the body failed")
	}

	unmodelled := apigwInvoke(t, apiID, http.MethodPost, "/prod/pets", `not json`, map[string]string{"Content-Type": "text/plain"})
	assert.NotEqual(t, http.StatusBadRequest, unmodelled.status, "a content type no model covers is not validated")
}
