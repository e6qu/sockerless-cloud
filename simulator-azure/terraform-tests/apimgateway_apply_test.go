package azure_tf_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os/exec"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestTerraformAPIManagementGateway applies an API Management service with
// global, API and operation policies and a subscription to its API, then
// calls the service's gateway_url with the subscription's key: the gateway
// runs the policies and forwards to the API's service_url.
func TestTerraformAPIManagementGateway(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"path": r.URL.Path, "query": r.URL.RawQuery, "greeting": r.Header.Get("X-Greeting"),
		})
	}))
	t.Cleanup(backend.Close)
	terraform := func(dir string, args ...string) *exec.Cmd {
		cmd := terraformCmd(dir, args...)
		cmd.Env = append(cmd.Env, "TF_VAR_backend_url="+backend.URL)
		return cmd
	}

	dir := tfWorkspaceFrom(t, mustAbs("apimgateway"))
	out, err := runTimed(t, "terraform init", terraform(dir, "init"))
	require.NoError(t, err, "terraform init failed:\n%s", out)
	t.Cleanup(func() {
		out, err := runTimed(t, "terraform destroy", terraform(dir, "destroy", "-auto-approve"))
		require.NoError(t, err, "terraform destroy failed:\n%s", out)
	})
	out, err = runTimed(t, "terraform apply", terraform(dir, "apply", "-auto-approve"))
	require.NoError(t, err, "terraform apply failed:\n%s", out)
	outputs := readOutputs(t, dir)
	gateway := outputs.must(t, "gateway_url")
	key := outputs.must(t, "primary_key")

	client, err := trustedHTTPClient(caCertFile)
	require.NoError(t, err)
	call := func(path, key string) (*http.Response, []byte) {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, gateway+path, nil)
		require.NoError(t, err)
		if key != "" {
			req.Header.Set("Ocp-Apim-Subscription-Key", key)
		}
		resp, err := client.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		return resp, body
	}

	resp, body := call("/items/sku-7?color=red", key)
	require.Equal(t, http.StatusOK, resp.StatusCode, "%s", body)
	var echo map[string]string
	require.NoError(t, json.Unmarshal(body, &echo), "%s", body)
	assert.Equal(t, "/store/catalog/sku-7", echo["path"])
	query, err := url.ParseQuery(echo["query"])
	require.NoError(t, err)
	assert.Equal(t, "red", query.Get("color"))
	assert.Equal(t, "terraform", query.Get("source"))
	assert.Equal(t, "hello", echo["greeting"])
	assert.Equal(t, "Items", resp.Header.Get("X-Api"), "context.Api.Name is the display name")

	resp, body = call("/items/sku-7", "")
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode, "%s", body)
	resp, body = call("/items/sku-7", "not-"+key)
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode, "%s", body)
}
