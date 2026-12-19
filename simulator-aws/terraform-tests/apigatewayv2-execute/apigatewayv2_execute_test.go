package apigatewayv2execute_test

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/e6qu/sockerless-cloud/simulator-aws/terraform-tests/internal/tfsim"
	"github.com/stretchr/testify/require"
)

// TestAPIGatewayV2ExecuteTerraform applies an HTTP API whose HTTP proxy
// integration maps a stage variable into the backend's query and a header
// into the answer, under CORS and route throttling settings, then calls the
// stage's invoke_url and destroys the stack.
func TestAPIGatewayV2ExecuteTerraform(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	backend := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Backend", "yes")
		_ = json.NewEncoder(w).Encode(map[string]string{"path": r.URL.Path, "query": r.URL.RawQuery})
	})}
	go func() { _ = backend.Serve(ln) }()
	t.Cleanup(func() { _ = backend.Close() })
	backendVar := "backend=http://" + ln.Addr().String()

	env := tfsim.Start(t, ".")
	env.Terraform(t, "init")
	env.Terraform(t, "apply", "-auto-approve", "-var", backendVar)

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
	get := func(path string, header map[string]string) (int, http.Header, string) {
		request, err := http.NewRequest(http.MethodGet, strings.Replace(invokeURL, "https://", "http://", 1)+path, nil)
		require.NoError(t, err)
		for k, v := range header {
			request.Header.Set(k, v)
		}
		response, err := client.Do(request)
		require.NoError(t, err)
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		require.NoError(t, err)
		return response.StatusCode, response.Header, string(body)
	}

	status, header, body := get("/pets/9", map[string]string{"Origin": "https://app.example.com"})
	require.Equal(t, http.StatusOK, status, body)
	require.JSONEq(t, `{"path":"/pets/9","query":"flavor=mint"}`, body)
	require.Equal(t, "GET /pets/{petId}", header.Get("X-Route"))
	require.Equal(t, "https://app.example.com", header.Get("Access-Control-Allow-Origin"))
	require.Equal(t, "x-backend", header.Get("Access-Control-Expose-Headers"))

	status, _, body = get("/signed", nil)
	require.Equal(t, http.StatusForbidden, status, "an IAM route refuses an unsigned request: %s", body)

	status, _, body = get("/nowhere", nil)
	require.Equal(t, http.StatusNotFound, status, body)
	require.JSONEq(t, `{"message":"Not Found"}`, body)

	env.Terraform(t, "plan", "-detailed-exitcode", "-var", backendVar)
	env.Terraform(t, "destroy", "-auto-approve", "-var", backendVar)
}
