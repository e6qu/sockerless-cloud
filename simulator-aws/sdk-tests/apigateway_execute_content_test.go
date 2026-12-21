package aws_sdk_test

import (
	"encoding/base64"
	"io"
	"net"
	"net/http"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/apigateway"
	apigwtypes "github.com/aws/aws-sdk-go-v2/service/apigateway/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAPIGateway_ExecuteContentHandling covers the conversions
// api-gateway-payload-encodings-workflow tabulates for non-proxy
// integrations: an integration's contentHandling converts the request
// payload, and an integration response's contentHandling, or else the
// request's Accept header against binaryMediaTypes, converts the response.
func TestAPIGateway_ExecuteContentHandling(t *testing.T) {
	t.Parallel()
	png := []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0xff}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/echo":
			body, _ := io.ReadAll(r.Body)
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write(body)
		case "/png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(png)
		case "/b64":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte(base64.StdEncoding.EncodeToString(png)))
		}
	})}
	go func() { _ = server.Serve(ln) }()
	t.Cleanup(func() { _ = server.Close() })
	backend := "http://" + ln.Addr().String()

	c := apigwClient()
	apiID, ids := apigwRestAPI(t, c, "execute-content", "/decode", "/encode", "/png", "/b64")
	_, err = c.UpdateRestApi(ctx, &apigateway.UpdateRestApiInput{RestApiId: aws.String(apiID), PatchOperations: []apigwtypes.PatchOperation{
		{Op: apigwtypes.OpAdd, Path: aws.String("/binaryMediaTypes/image~1png")},
	}})
	require.NoError(t, err)
	route := func(path, method, upstream string, request, response apigwtypes.ContentHandlingStrategy) {
		t.Helper()
		_, err := c.PutMethod(ctx, &apigateway.PutMethodInput{
			RestApiId: aws.String(apiID), ResourceId: aws.String(ids[path]), HttpMethod: aws.String(method), AuthorizationType: aws.String("NONE"),
		})
		require.NoError(t, err)
		_, err = c.PutIntegration(ctx, &apigateway.PutIntegrationInput{
			RestApiId: aws.String(apiID), ResourceId: aws.String(ids[path]), HttpMethod: aws.String(method),
			Type: apigwtypes.IntegrationTypeHttp, IntegrationHttpMethod: aws.String(method), Uri: aws.String(backend + upstream),
			ContentHandling: request,
		})
		require.NoError(t, err)
		_, err = c.PutMethodResponse(ctx, &apigateway.PutMethodResponseInput{
			RestApiId: aws.String(apiID), ResourceId: aws.String(ids[path]), HttpMethod: aws.String(method), StatusCode: aws.String("200"),
		})
		require.NoError(t, err)
		_, err = c.PutIntegrationResponse(ctx, &apigateway.PutIntegrationResponseInput{
			RestApiId: aws.String(apiID), ResourceId: aws.String(ids[path]), HttpMethod: aws.String(method), StatusCode: aws.String("200"),
			ContentHandling: response,
		})
		require.NoError(t, err)
	}
	route("/decode", "POST", "/echo", apigwtypes.ContentHandlingStrategyConvertToBinary, "")
	route("/encode", "POST", "/echo", apigwtypes.ContentHandlingStrategyConvertToText, "")
	route("/png", "GET", "/png", "", "")
	route("/b64", "GET", "/b64", "", apigwtypes.ContentHandlingStrategyConvertToBinary)
	apigwDeploy(t, c, apiID, "prod", nil)

	decoded := apigwInvoke(t, apiID, http.MethodPost, "/prod/decode", base64.StdEncoding.EncodeToString([]byte("hello")), map[string]string{"Content-Type": "text/plain"})
	require.Equal(t, http.StatusOK, decoded.status, decoded.body)
	assert.Equal(t, "hello", decoded.body, "CONVERT_TO_BINARY base64-decodes a text request")
	broken := apigwInvoke(t, apiID, http.MethodPost, "/prod/decode", "not base64!", map[string]string{"Content-Type": "text/plain"})
	assert.Equal(t, http.StatusInternalServerError, broken.status, "a payload that does not decode is a configuration error")

	encoded := apigwInvoke(t, apiID, http.MethodPost, "/prod/encode", string(png), map[string]string{"Content-Type": "image/png"})
	require.Equal(t, http.StatusOK, encoded.status, encoded.body)
	assert.Equal(t, base64.StdEncoding.EncodeToString(png), encoded.body, "CONVERT_TO_TEXT base64-encodes a binary request")

	asText := apigwInvoke(t, apiID, http.MethodGet, "/prod/png", "", map[string]string{"Accept": "application/json"})
	require.Equal(t, http.StatusOK, asText.status, asText.body)
	assert.Equal(t, base64.StdEncoding.EncodeToString(png), asText.body, "a binary response to a text Accept is base64-encoded")
	asBinary := apigwInvoke(t, apiID, http.MethodGet, "/prod/png", "", map[string]string{"Accept": "image/png, application/json"})
	require.Equal(t, http.StatusOK, asBinary.status)
	assert.Equal(t, string(png), asBinary.body, "a binary response to a binary first Accept passes through")
	assert.Equal(t, "image/png", asBinary.header.Get("Content-Type"))

	blob := apigwInvoke(t, apiID, http.MethodGet, "/prod/b64", "", map[string]string{"Accept": "application/json"})
	require.Equal(t, http.StatusOK, blob.status)
	assert.Equal(t, string(png), blob.body, "the integration response's CONVERT_TO_BINARY base64-decodes a text response")
}
