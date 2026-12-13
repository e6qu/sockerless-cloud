package apigatewayexecute_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/e6qu/sockerless-cloud/simulator-aws/terraform-tests/internal/tfsim"
	"github.com/stretchr/testify/require"
)

// TestAPIGatewayExecuteTerraform applies a REST API whose MOCK method maps
// the request through templates and a stage variable, with a customized
// gateway response, then calls the stage's invoke_url and destroys the
// stack.
func TestAPIGatewayExecuteTerraform(t *testing.T) {
	env := tfsim.Start(t, ".")
	env.Terraform(t, "init")
	env.Terraform(t, "apply", "-auto-approve")

	var outputs map[string]struct {
		Value string `json:"value"`
	}
	require.NoError(t, json.Unmarshal(env.Terraform(t, "output", "-json"), &outputs))
	invokeURL := outputs["invoke_url"].Value
	require.True(t, strings.HasPrefix(invokeURL, "https://"), invokeURL)

	// The invoke URL's host is the API's execute-api name; the simulator is the
	// proxy coordinate that reaches it, over plain HTTP.
	proxy, err := url.Parse(env.BaseURL)
	require.NoError(t, err)
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxy)}}
	get := func(path string) (int, http.Header, string) {
		response, err := client.Get(strings.Replace(invokeURL, "https://", "http://", 1) + path)
		require.NoError(t, err)
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		require.NoError(t, err)
		return response.StatusCode, response.Header, string(body)
	}

	status, header, body := get("/Ada")
	require.Equal(t, http.StatusOK, status, body)
	require.JSONEq(t, `{"greeting":"Hello, Ada!"}`, body)
	require.Equal(t, "Ada", header.Get("X-Name"))

	status, _, body = get("/a/b")
	require.Equal(t, http.StatusNotFound, status, body)
	require.JSONEq(t, `{"missing":"/live/a/b"}`, body)

	env.Terraform(t, "plan", "-detailed-exitcode")
	env.Terraform(t, "destroy", "-auto-approve")
}
