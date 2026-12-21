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
// the request through templates and a stage variable and whose answers the
// stage's cache cluster holds by path parameter, with a customized gateway
// response, and a POST method whose request validator checks the body
// against a model and whose stage method settings throttle it, then calls
// the stage's invoke_url and destroys the stack.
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

	var greeting struct {
		Greeting string `json:"greeting"`
		Request  string `json:"request"`
	}
	status, header, body := get("/Ada")
	require.Equal(t, http.StatusOK, status, body)
	require.NoError(t, json.Unmarshal([]byte(body), &greeting))
	require.Equal(t, "Hello, Ada!", greeting.Greeting)
	require.NotEmpty(t, greeting.Request)
	require.Equal(t, "Ada", header.Get("X-Name"))
	_, _, cached := get("/Ada")
	require.Equal(t, body, cached, "the stage cache answers the method its settings cache")
	_, _, other := get("/Bob")
	require.NotEqual(t, body, other, "the path parameter is the method's cache key")
	require.Contains(t, other, "Hello, Bob!")

	status, _, body = get("/a/b")
	require.Equal(t, http.StatusNotFound, status, body)
	require.JSONEq(t, `{"missing":"/live/a/b"}`, body)

	post := func(body string) (int, string) {
		response, err := client.Post(strings.Replace(invokeURL, "https://", "http://", 1)+"/Ada", "application/json", strings.NewReader(body))
		require.NoError(t, err)
		defer response.Body.Close()
		payload, err := io.ReadAll(response.Body)
		require.NoError(t, err)
		return response.StatusCode, string(payload)
	}
	status, body = post(`{"salutation": "Hi"}`)
	require.Equal(t, http.StatusOK, status, body)
	require.JSONEq(t, `{"saved": true}`, body)
	status, body = post(`{"salutation": "Salutations to you"}`)
	require.Equal(t, http.StatusBadRequest, status, "the request validator checks the body against its model")
	require.JSONEq(t, `{"message": "Invalid request body"}`, body)
	status, _ = post(`{"salutation": "Hey"}`)
	require.Equal(t, http.StatusTooManyRequests, status, "the method's stage throttle bursts to 2")

	env.Terraform(t, "plan", "-detailed-exitcode")
	env.Terraform(t, "destroy", "-auto-approve")
}
