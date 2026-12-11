package aws_sdk_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/apigateway"
	apigwtypes "github.com/aws/aws-sdk-go-v2/service/apigateway/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type apigwExportedDoc struct {
	OpenAPI  string `json:"openapi"`
	Swagger  string `json:"swagger"`
	BasePath string `json:"basePath"`
	Servers  []struct {
		URL       string `json:"url"`
		Variables map[string]struct {
			Default string `json:"default"`
		} `json:"variables"`
	} `json:"servers"`
	Paths       map[string]map[string]json.RawMessage `json:"paths"`
	Definitions map[string]json.RawMessage            `json:"definitions"`
	Components  struct {
		Schemas         map[string]json.RawMessage            `json:"schemas"`
		SecuritySchemes map[string]map[string]json.RawMessage `json:"securitySchemes"`
	} `json:"components"`
	RequestValidators json.RawMessage `json:"x-amazon-apigateway-request-validators"`
}

type apigwExportedOperation struct {
	OperationId string           `json:"operationId"`
	Parameters  []map[string]any `json:"parameters"`
	Security    []map[string][]string
	Integration json.RawMessage `json:"x-amazon-apigateway-integration"`
}

func apigwExportDoc(t *testing.T, ctx context.Context, c *apigateway.Client, apiId *string, stage, exportType, extensions string) (apigwExportedDoc, []byte) {
	t.Helper()
	in := &apigateway.GetExportInput{RestApiId: apiId, StageName: aws.String(stage), ExportType: aws.String(exportType)}
	if extensions != "" {
		in.Parameters = map[string]string{"extensions": extensions}
	}
	out, err := c.GetExport(ctx, in)
	require.NoError(t, err)
	assert.Equal(t, "application/json", aws.ToString(out.ContentType))
	var doc apigwExportedDoc
	require.NoError(t, json.Unmarshal(out.Body, &doc))
	return doc, out.Body
}

func apigwExportedOp(t *testing.T, doc apigwExportedDoc, path, verb string) apigwExportedOperation {
	t.Helper()
	require.Contains(t, doc.Paths, path)
	require.Contains(t, doc.Paths[path], verb)
	var op apigwExportedOperation
	require.NoError(t, json.Unmarshal(doc.Paths[path][verb], &op))
	return op
}

func TestAPIGateway_DeploymentSnapshotAndExport(t *testing.T) {
	t.Parallel()
	c := apigwClient()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	empty, err := c.CreateRestApi(ctx, &apigateway.CreateRestApiInput{Name: aws.String("sdk-export-empty")})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = c.DeleteRestApi(context.Background(), &apigateway.DeleteRestApiInput{RestApiId: empty.Id})
	})
	_, err = c.CreateDeployment(ctx, &apigateway.CreateDeploymentInput{RestApiId: empty.Id, StageName: aws.String("v1")})
	requireAPIGWError[*apigwtypes.BadRequestException](t, err)
	assert.Contains(t, err.Error(), "The REST API doesn't contain any methods")

	api, err := c.ImportRestApi(ctx, &apigateway.ImportRestApiInput{Body: []byte(apigwPetStoreYAML)})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = c.DeleteRestApi(context.Background(), &apigateway.DeleteRestApiInput{RestApiId: api.Id})
	})
	deployment, err := c.CreateDeployment(ctx, &apigateway.CreateDeploymentInput{RestApiId: api.Id, StageName: aws.String("v1")})
	require.NoError(t, err)

	summary, err := c.GetDeployment(ctx, &apigateway.GetDeploymentInput{RestApiId: api.Id, DeploymentId: deployment.Id, Embed: []string{"apisummary"}})
	require.NoError(t, err)
	require.Contains(t, summary.ApiSummary, "/pets")
	assert.True(t, summary.ApiSummary["/pets"]["GET"].ApiKeyRequired)
	assert.Equal(t, "COGNITO_USER_POOLS", aws.ToString(summary.ApiSummary["/pets/{petId}"]["GET"].AuthorizationType))
	plain, err := c.GetDeployment(ctx, &apigateway.GetDeploymentInput{RestApiId: api.Id, DeploymentId: deployment.Id})
	require.NoError(t, err)
	assert.Nil(t, plain.ApiSummary, "the summary comes only under embed=apisummary")

	doc, _ := apigwExportDoc(t, ctx, c, api.Id, "v1", "oas30", "")
	assert.Equal(t, "3.0.1", doc.OpenAPI)
	require.Len(t, doc.Servers, 1)
	assert.Equal(t, "v1", doc.Servers[0].Variables["basePath"].Default)
	list := apigwExportedOp(t, doc, "/pets", "get")
	assert.Equal(t, "ListPets", list.OperationId)
	assert.Equal(t, []map[string][]string{{"api_key": {}}}, list.Security)
	assert.Empty(t, list.Integration, "integrations export only when asked for")
	get := apigwExportedOp(t, doc, "/pets/{petId}", "get")
	assert.Equal(t, []map[string][]string{{"cognito": {"pets/read"}}}, get.Security)
	require.Len(t, get.Parameters, 1)
	assert.Equal(t, map[string]any{"name": "petId", "in": "path", "required": true, "schema": map[string]any{"type": "string"}}, get.Parameters[0])
	assert.JSONEq(t, `{"type":"array","items":{"$ref":"#/components/schemas/Pet"}}`, string(doc.Components.Schemas["Pets"]),
		"a model's references point back into the document")
	assert.NotContains(t, doc.Components.SecuritySchemes["cognito"], "x-amazon-apigateway-authorizer")
	assert.Empty(t, doc.RequestValidators)

	full, body := apigwExportDoc(t, ctx, c, api.Id, "v1", "oas30", "apigateway")
	assert.NotEmpty(t, apigwExportedOp(t, full, "/pets", "get").Integration)
	assert.Contains(t, full.Components.SecuritySchemes["cognito"], "x-amazon-apigateway-authorizer")
	assert.NotEmpty(t, full.RequestValidators)

	swagger, _ := apigwExportDoc(t, ctx, c, api.Id, "v1", "swagger", "")
	assert.Equal(t, "2.0", swagger.Swagger)
	assert.Equal(t, "/v1", swagger.BasePath)
	assert.JSONEq(t, `{"type":"array","items":{"$ref":"#/definitions/Pet"}}`, string(swagger.Definitions["Pets"]))
	create := apigwExportedOp(t, swagger, "/pets", "post")
	require.Len(t, create.Parameters, 1)
	assert.Equal(t, "body", create.Parameters[0]["in"])

	_, err = c.PutRestApi(ctx, &apigateway.PutRestApiInput{RestApiId: api.Id, Mode: apigwtypes.PutModeMerge,
		Body: []byte(`{"openapi":"3.0.1","info":{"title":"sdk-petstore"},"paths":{"/owners":{"get":{"responses":{"200":{"description":"ok"}},
		"x-amazon-apigateway-integration":{"type":"mock","responses":{"default":{"statusCode":"200"}}}}}}}`)})
	require.NoError(t, err)
	stale, _ := apigwExportDoc(t, ctx, c, api.Id, "v1", "oas30", "")
	assert.NotContains(t, stale.Paths, "/owners", "a stage serves what its deployment froze")
	_, err = c.CreateDeployment(ctx, &apigateway.CreateDeploymentInput{RestApiId: api.Id, StageName: aws.String("v1")})
	require.NoError(t, err)
	fresh, _ := apigwExportDoc(t, ctx, c, api.Id, "v1", "oas30", "")
	assert.Contains(t, fresh.Paths, "/owners")

	reimported, err := c.ImportRestApi(ctx, &apigateway.ImportRestApiInput{Body: body})
	require.NoError(t, err, "an export with the API Gateway extensions imports again")
	t.Cleanup(func() {
		_, _ = c.DeleteRestApi(context.Background(), &apigateway.DeleteRestApiInput{RestApiId: reimported.Id})
	})
	assert.Empty(t, reimported.Warnings)
	paths := apigwResourcePaths(t, ctx, c, reimported.Id)
	again := paths["/pets/{petId}"].ResourceMethods["GET"]
	assert.Equal(t, "GetPet", aws.ToString(again.OperationName))
	assert.Equal(t, []string{"pets/read"}, again.AuthorizationScopes)
	require.NotNil(t, again.MethodIntegration)
	assert.Equal(t, apigwtypes.IntegrationTypeAwsProxy, again.MethodIntegration.Type)
}
