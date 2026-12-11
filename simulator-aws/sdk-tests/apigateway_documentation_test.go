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

const apigwDocImport = `{
  "openapi": "3.0.0",
  "info": {"title": "doc", "version": "1"},
  "paths": {"/": {"get": {"responses": {"200": {"description": "200 response"}}}}},
  "x-amazon-apigateway-documentation": {
    "version": "1.0.3",
    "documentationParts": [
      {"location": {"type": "API"}, "properties": {"description": "API description", "info": {"description": "API info description 4"}}},
      {"location": {"type": "METHOD", "method": "GET"}, "properties": {"description": "Method description."}},
      {"location": {"type": "RESPONSE", "method": "GET", "statusCode": "200"}, "properties": {"description": "200 response"}}
    ]
  }
}`

type apigwDocPartView struct {
	Location   apigwtypes.DocumentationPartLocation
	Properties map[string]any
}

func apigwDocParts(t *testing.T, c *apigateway.Client, apiID string) map[apigwtypes.DocumentationPartType]apigwDocPartView {
	t.Helper()
	out, err := c.GetDocumentationParts(ctx, &apigateway.GetDocumentationPartsInput{RestApiId: aws.String(apiID)})
	require.NoError(t, err)
	parts := map[apigwtypes.DocumentationPartType]apigwDocPartView{}
	for _, p := range out.Items {
		v := apigwDocPartView{Location: *p.Location}
		require.NoError(t, json.Unmarshal([]byte(aws.ToString(p.Properties)), &v.Properties))
		parts[p.Location.Type] = v
	}
	return parts
}

// TestAPIGateway_DocumentationImportExport_SDK imports documentation parts
// from the x-amazon-apigateway-documentation extension in merge and overwrite
// modes, snapshots them in a version associated with a stage, and reads the
// version back from the stage's export.
func TestAPIGateway_DocumentationImportExport_SDK(t *testing.T) {
	t.Parallel()
	c := apigwClient()
	apiID, stage := apigwNewRestAPIWithStage(t, c, "doc-import-api")

	existing, err := c.CreateDocumentationPart(ctx, &apigateway.CreateDocumentationPartInput{
		RestApiId:  aws.String(apiID),
		Location:   &apigwtypes.DocumentationPartLocation{Type: apigwtypes.DocumentationPartTypeApi},
		Properties: aws.String(`{"description":"old","x-owner":"team"}`),
	})
	require.NoError(t, err)
	_, err = c.CreateDocumentationPart(ctx, &apigateway.CreateDocumentationPartInput{
		RestApiId:  aws.String(apiID),
		Location:   &apigwtypes.DocumentationPartLocation{Type: apigwtypes.DocumentationPartTypeApi},
		Properties: aws.String(`{"description":"again"}`),
	})
	var conflict *apigwtypes.ConflictException
	require.ErrorAs(t, err, &conflict, "a second part at one location conflicts")
	_, err = c.CreateDocumentationPart(ctx, &apigateway.CreateDocumentationPartInput{
		RestApiId:  aws.String(apiID),
		Location:   &apigwtypes.DocumentationPartLocation{Type: apigwtypes.DocumentationPartTypeResource, StatusCode: aws.String("200")},
		Properties: aws.String(`{}`),
	})
	var badRequest *apigwtypes.BadRequestException
	require.ErrorAs(t, err, &badRequest, "a RESOURCE location takes no status code")

	merged, err := c.ImportDocumentationParts(ctx, &apigateway.ImportDocumentationPartsInput{
		RestApiId: aws.String(apiID), Body: []byte(apigwDocImport),
	})
	require.NoError(t, err)
	require.Len(t, merged.Ids, 3)
	assert.Equal(t, aws.ToString(existing.Id), merged.Ids[0], "the imported API part merges into the existing one")
	parts := apigwDocParts(t, c, apiID)
	require.Len(t, parts, 3)
	api := parts[apigwtypes.DocumentationPartTypeApi]
	assert.Equal(t, "API description", api.Properties["description"], "an imported attribute replaces the existing one")
	assert.Equal(t, "team", api.Properties["x-owner"], "an attribute the import leaves out stays")
	method := parts[apigwtypes.DocumentationPartTypeMethod]
	assert.Equal(t, "/", aws.ToString(method.Location.Path), "an omitted path defaults to the root resource")
	assert.Equal(t, "GET", aws.ToString(method.Location.Method))
	response := parts[apigwtypes.DocumentationPartTypeResponse]
	assert.Equal(t, "200", aws.ToString(response.Location.StatusCode))

	overwritten, err := c.ImportDocumentationParts(ctx, &apigateway.ImportDocumentationPartsInput{
		RestApiId: aws.String(apiID), Mode: apigwtypes.PutModeOverwrite,
		Body: []byte(`{"swagger":"2.0","info":{"title":"doc"},"paths":{},"x-amazon-apigateway-documentation":{"documentationParts":[{"location":{"type":"MODEL","name":"Empty"},"properties":{"title":"Empty Schema"}}]}}`),
	})
	require.NoError(t, err)
	require.Len(t, overwritten.Ids, 1)
	parts = apigwDocParts(t, c, apiID)
	require.Len(t, parts, 1, "overwrite replaces the whole collection")
	assert.Equal(t, "Empty", aws.ToString(parts[apigwtypes.DocumentationPartTypeModel].Location.Name))

	_, err = c.ImportDocumentationParts(ctx, &apigateway.ImportDocumentationPartsInput{
		RestApiId: aws.String(apiID),
		Body:      []byte(`{"openapi":"3.0.1","info":{"title":"x"},"x-amazon-apigateway-documentation":{"documentationParts":[{"location":{"type":"HEADER"},"properties":{}}]}}`),
	})
	require.ErrorAs(t, err, &badRequest, "an unknown location type fails the import")
	assert.Len(t, apigwDocParts(t, c, apiID), 1, "a failed import leaves the collection as it was")

	_, err = c.CreateDocumentationVersion(ctx, &apigateway.CreateDocumentationVersionInput{
		RestApiId: aws.String(apiID), DocumentationVersion: aws.String("v1"), StageName: aws.String(stage),
	})
	require.NoError(t, err)
	_, err = c.CreateDocumentationVersion(ctx, &apigateway.CreateDocumentationVersionInput{
		RestApiId: aws.String(apiID), DocumentationVersion: aws.String("v1"),
	})
	require.ErrorAs(t, err, &conflict, "a version identifier is taken once")
	got, err := c.GetStage(ctx, &apigateway.GetStageInput{RestApiId: aws.String(apiID), StageName: aws.String(stage)})
	require.NoError(t, err)
	assert.Equal(t, "v1", aws.ToString(got.DocumentationVersion), "the version is associated with the stage")

	_, err = c.CreateDocumentationPart(ctx, &apigateway.CreateDocumentationPartInput{
		RestApiId:  aws.String(apiID),
		Location:   &apigwtypes.DocumentationPartLocation{Type: apigwtypes.DocumentationPartTypeApi},
		Properties: aws.String(`{"description":"after the snapshot"}`),
	})
	require.NoError(t, err)

	_, body := apigwExportDoc(t, ctx, c, aws.String(apiID), stage, "oas30", "")
	var exported struct {
		Documentation struct {
			Version            string
			DocumentationParts []apigwDocPartView
		} `json:"x-amazon-apigateway-documentation"`
	}
	require.NoError(t, json.Unmarshal(body, &exported))
	assert.Equal(t, "v1", exported.Documentation.Version)
	require.Len(t, exported.Documentation.DocumentationParts, 1, "the export carries the version's snapshot, not later parts")
	assert.Equal(t, apigwtypes.DocumentationPartTypeModel, exported.Documentation.DocumentationParts[0].Location.Type)
	assert.Equal(t, "Empty Schema", exported.Documentation.DocumentationParts[0].Properties["title"])

	imported, err := c.ImportRestApi(ctx, &apigateway.ImportRestApiInput{Body: []byte(apigwDocImport)})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = c.DeleteRestApi(ctx, &apigateway.DeleteRestApiInput{RestApiId: imported.Id}) })
	assert.Len(t, apigwDocParts(t, c, aws.ToString(imported.Id)), 3, "ImportRestApi imports the documentation parts")

	ignored, err := c.ImportRestApi(ctx, &apigateway.ImportRestApiInput{
		Body: []byte(apigwDocImport), Parameters: map[string]string{"ignore": "documentation"},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = c.DeleteRestApi(ctx, &apigateway.DeleteRestApiInput{RestApiId: ignored.Id}) })
	assert.Empty(t, apigwDocParts(t, c, aws.ToString(ignored.Id)), "ignore=documentation leaves the parts out")
}
