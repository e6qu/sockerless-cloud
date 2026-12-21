package aws_cli_test

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAPIGatewayExecuteContentHandlingCLI declares a binary media type with
// update-rest-api and converts a deployed method's request and response
// payloads with update-integration and update-integration-response.
func TestAPIGatewayExecuteContentHandlingCLI(t *testing.T) {
	t.Parallel()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write(body)
	})}
	go func() { _ = server.Serve(ln) }()
	t.Cleanup(func() { _ = server.Close() })

	var api struct {
		ID             string `json:"id"`
		RootResourceID string `json:"rootResourceId"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigateway", "create-rest-api", "--name", uniquename.New("cli-content")))), &api))
	t.Cleanup(func() { runCLIIgnore(awsCLI("apigateway", "delete-rest-api", "--rest-api-id", api.ID)) })
	runCLI(t, awsCLI("apigateway", "update-rest-api", "--rest-api-id", api.ID, "--patch-operations", "op=add,path=/binaryMediaTypes/application~1octet-stream"))
	var res struct {
		ID string `json:"id"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigateway", "create-resource", "--rest-api-id", api.ID,
		"--parent-id", api.RootResourceID, "--path-part", "blobs"))), &res))
	runCLI(t, awsCLI("apigateway", "put-method", "--rest-api-id", api.ID, "--resource-id", res.ID, "--http-method", "POST",
		"--authorization-type", "NONE"))
	runCLI(t, awsCLI("apigateway", "put-integration", "--rest-api-id", api.ID, "--resource-id", res.ID, "--http-method", "POST",
		"--type", "HTTP", "--integration-http-method", "POST", "--uri", "http://"+ln.Addr().String()+"/blobs"))
	runCLI(t, awsCLI("apigateway", "put-method-response", "--rest-api-id", api.ID, "--resource-id", res.ID,
		"--http-method", "POST", "--status-code", "200"))
	runCLI(t, awsCLI("apigateway", "put-integration-response", "--rest-api-id", api.ID, "--resource-id", res.ID,
		"--http-method", "POST", "--status-code", "200"))
	runCLI(t, awsCLI("apigateway", "update-integration", "--rest-api-id", api.ID, "--resource-id", res.ID, "--http-method", "POST",
		"--patch-operations", "op=replace,path=/contentHandling,value=CONVERT_TO_TEXT"))
	runCLI(t, awsCLI("apigateway", "create-deployment", "--rest-api-id", api.ID, "--stage-name", "prod"))

	proxy, err := url.Parse(baseURL)
	require.NoError(t, err)
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxy)}}
	blob := []byte{0x00, 0xff, 0x10, 0x80}
	post := func() string {
		t.Helper()
		request, err := http.NewRequest(http.MethodPost, "http://"+api.ID+".execute-api.us-east-1.amazonaws.com/prod/blobs", strings.NewReader(string(blob)))
		require.NoError(t, err)
		request.Header.Set("Content-Type", "application/octet-stream")
		response, err := client.Do(request)
		require.NoError(t, err)
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, response.StatusCode, string(body))
		return string(body)
	}
	assert.Equal(t, base64.StdEncoding.EncodeToString(blob), post(), "CONVERT_TO_TEXT base64-encodes the binary request")

	runCLI(t, awsCLI("apigateway", "update-integration-response", "--rest-api-id", api.ID, "--resource-id", res.ID, "--http-method", "POST",
		"--status-code", "200", "--patch-operations", "op=replace,path=/contentHandling,value=CONVERT_TO_BINARY"))
	runCLI(t, awsCLI("apigateway", "create-deployment", "--rest-api-id", api.ID, "--stage-name", "prod"))
	assert.Equal(t, string(blob), post(), "the integration response's CONVERT_TO_BINARY decodes the echoed text")
}
