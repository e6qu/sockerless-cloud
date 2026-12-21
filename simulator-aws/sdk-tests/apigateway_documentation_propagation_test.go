package aws_sdk_test

import (
	"encoding/json"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/apigateway"
	apigwtypes "github.com/aws/aws-sdk-go-v2/service/apigateway/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const apigwDocPropagationAPI = `{
  "openapi": "3.0.1",
  "info": {"title": "doc-propagation", "version": "1"},
  "paths": {
    "/pets": {"get": {
      "parameters": [{"name": "limit", "in": "query", "schema": {"type": "string"}}],
      "responses": {"200": {"description": "ok", "headers": {"X-Page": {"schema": {"type": "string"}}},
        "content": {"application/json": {"schema": {"$ref": "#/components/schemas/Pet"}}}}},
      "x-amazon-apigateway-integration": {"type": "mock", "responses": {"default": {"statusCode": "200"}}}}},
    "/pets/{petId}": {"get": {
      "parameters": [{"name": "petId", "in": "path", "required": true, "schema": {"type": "string"}}],
      "responses": {"404": {"description": "missing"}},
      "x-amazon-apigateway-integration": {"type": "mock", "responses": {"default": {"statusCode": "404"}}}}}
  },
  "components": {"schemas": {"Pet": {"type": "object"}}}
}`

// apigwDocPropagationParts documents the API with general parts that the
// export injects into every matching entity and specific parts that win
// over them.
var apigwDocPropagationParts = []struct {
	location   apigwtypes.DocumentationPartLocation
	properties string
}{
	{apigwtypes.DocumentationPartLocation{Type: apigwtypes.DocumentationPartTypeApi},
		`{"info":{"description":"The pet store"},"x-owner":"pets-team","my-info":"not OpenAPI"}`},
	{apigwtypes.DocumentationPartLocation{Type: apigwtypes.DocumentationPartTypeResource, Path: aws.String("/pets")},
		`{"summary":"Pets","description":"The collection of pets"}`},
	{apigwtypes.DocumentationPartLocation{Type: apigwtypes.DocumentationPartTypeMethod},
		`{"summary":"Any method","tags":["pets"]}`},
	{apigwtypes.DocumentationPartLocation{Type: apigwtypes.DocumentationPartTypeMethod, Path: aws.String("/pets/{petId}"), Method: aws.String("GET")},
		`{"summary":"Get one pet"}`},
	{apigwtypes.DocumentationPartLocation{Type: apigwtypes.DocumentationPartTypeQueryParameter, Path: aws.String("/pets"), Method: aws.String("GET"), Name: aws.String("limit")},
		`{"description":"Page size","colour":"not OpenAPI"}`},
	{apigwtypes.DocumentationPartLocation{Type: apigwtypes.DocumentationPartTypePathParameter, Path: aws.String("/pets"), Method: aws.String("GET"), Name: aws.String("petId")},
		`{"description":"The pet's identifier"}`},
	{apigwtypes.DocumentationPartLocation{Type: apigwtypes.DocumentationPartTypeResponse},
		`{"description":"Any response"}`},
	{apigwtypes.DocumentationPartLocation{Type: apigwtypes.DocumentationPartTypeResponse, Path: aws.String("/pets"), StatusCode: aws.String("200")},
		`{"description":"A page of pets"}`},
	{apigwtypes.DocumentationPartLocation{Type: apigwtypes.DocumentationPartTypeResponseHeader, Path: aws.String("/pets"), Method: aws.String("GET"), StatusCode: aws.String("200"), Name: aws.String("X-Page")},
		`{"description":"The page number"}`},
	{apigwtypes.DocumentationPartLocation{Type: apigwtypes.DocumentationPartTypeModel, Name: aws.String("Pet")},
		`{"title":"Pet","description":"A pet for sale"}`},
}

type apigwDocPropagationExport struct {
	Info struct {
		Description string `json:"description"`
	} `json:"info"`
	Owner string          `json:"x-owner"`
	Mine  json.RawMessage `json:"my-info"`
	Paths map[string]struct {
		Summary     string `json:"summary"`
		Description string `json:"description"`
		Get         struct {
			Summary    string           `json:"summary"`
			Tags       []string         `json:"tags"`
			Parameters []map[string]any `json:"parameters"`
			Responses  map[string]struct {
				Description string                    `json:"description"`
				Headers     map[string]map[string]any `json:"headers"`
			} `json:"responses"`
		} `json:"get"`
	} `json:"paths"`
	Components struct {
		Schemas map[string]map[string]any `json:"schemas"`
	} `json:"components"`
	Definitions map[string]map[string]any `json:"definitions"`
}

// TestAPIGateway_DocumentationPropagation exports a stage whose
// documentation version holds general and specific parts, and reads the
// OpenAPI-compliant attributes back on the entities each part documents or
// passes its content down to.
func TestAPIGateway_DocumentationPropagation(t *testing.T) {
	t.Parallel()
	c := apigwClient()
	api, err := c.ImportRestApi(ctx, &apigateway.ImportRestApiInput{Body: []byte(apigwDocPropagationAPI)})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = c.DeleteRestApi(ctx, &apigateway.DeleteRestApiInput{RestApiId: api.Id}) })
	for _, p := range apigwDocPropagationParts {
		_, err := c.CreateDocumentationPart(ctx, &apigateway.CreateDocumentationPartInput{
			RestApiId: api.Id, Location: &p.location, Properties: aws.String(p.properties),
		})
		require.NoError(t, err, "part %s", p.location.Type)
	}
	_, err = c.CreateDeployment(ctx, &apigateway.CreateDeploymentInput{RestApiId: api.Id, StageName: aws.String("docs")})
	require.NoError(t, err)
	_, err = c.CreateDocumentationVersion(ctx, &apigateway.CreateDocumentationVersionInput{
		RestApiId: api.Id, DocumentationVersion: aws.String("1.0"), StageName: aws.String("docs"),
	})
	require.NoError(t, err)

	_, body := apigwExportDoc(t, ctx, c, api.Id, "docs", "oas30", "")
	var doc apigwDocPropagationExport
	require.NoError(t, json.Unmarshal(body, &doc))
	assert.Equal(t, "The pet store", doc.Info.Description, "the API part's info merges into the document's")
	assert.Equal(t, "pets-team", doc.Owner, "an x- extension propagates")
	assert.Nil(t, doc.Mine, "an attribute OpenAPI does not recognize stays out")

	pets := doc.Paths["/pets"]
	assert.Equal(t, "Pets", pets.Summary)
	assert.Equal(t, "The collection of pets", pets.Description)
	assert.Equal(t, "Any method", pets.Get.Summary, "a method without its own part inherits the root's")
	assert.Equal(t, []string{"pets"}, pets.Get.Tags)
	require.Len(t, pets.Get.Parameters, 1)
	assert.Equal(t, "Page size", pets.Get.Parameters[0]["description"])
	assert.NotContains(t, pets.Get.Parameters[0], "colour")
	assert.Equal(t, "A page of pets", pets.Get.Responses["200"].Description, "the more specific path wins")
	assert.Equal(t, "The page number", pets.Get.Responses["200"].Headers["X-Page"]["description"])

	pet := doc.Paths["/pets/{petId}"]
	assert.Empty(t, pet.Summary, "resource content is not inherited")
	assert.Equal(t, "Get one pet", pet.Get.Summary, "a method's own part wins over the general one")
	assert.Empty(t, pet.Get.Tags)
	require.Len(t, pet.Get.Parameters, 1)
	assert.Equal(t, "The pet's identifier", pet.Get.Parameters[0]["description"], "a parameter inherits by path prefix")
	assert.Equal(t, "Any response", pet.Get.Responses["404"].Description)

	assert.Equal(t, "Pet", doc.Components.Schemas["Pet"]["title"])
	assert.Equal(t, "A pet for sale", doc.Components.Schemas["Pet"]["description"])

	_, body = apigwExportDoc(t, ctx, c, api.Id, "docs", "swagger", "")
	var swagger apigwDocPropagationExport
	require.NoError(t, json.Unmarshal(body, &swagger))
	assert.Empty(t, swagger.Paths["/pets"].Summary, "a Swagger 2.0 path item has no summary")
	assert.Equal(t, "Any method", swagger.Paths["/pets"].Get.Summary)
	assert.Equal(t, "A pet for sale", swagger.Definitions["Pet"]["description"])
}
