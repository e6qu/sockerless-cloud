package gcp_cli_test

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAPIGateway_CLI_GatewayServesAPrivateCloudRunService deploys an OpenAPI
// spec with `gcloud api-gateway api-configs create --openapi-spec
// --backend-auth-service-account` and `gateways create`, and calls the
// gateway's defaultHostname: the gateway reaches the private Cloud Run
// service its spec names once the backend account holds roles/run.invoker.
func TestAPIGateway_CLI_GatewayServesAPrivateCloudRunService(t *testing.T) {
	t.Parallel()
	const (
		serviceID = "cli-apigw-backend"
		accountID = "cli-apigw-backend"
		api       = "cli-apigw-api"
		config    = "cli-apigw-v1"
		gateway   = "cli-apigw-gw"
	)
	uri := createEchoService(t, serviceID, "")
	runCLI(t, gcloudCLI("iam", "service-accounts", "create", accountID, "--project="+project))
	email := fmt.Sprintf("%s@%s.iam.gserviceaccount.com", accountID, project)
	t.Cleanup(func() { _ = gcloudCLI("iam", "service-accounts", "delete", email, "--quiet").Run() })

	spec := filepath.Join(t.TempDir(), "openapi.yaml")
	require.NoError(t, os.WriteFile(spec, fmt.Appendf(nil, `swagger: "2.0"
info: {title: cli-apigw, version: "1.0.0"}
schemes: [https]
produces: [application/json]
x-google-backend:
  address: %s
paths:
  /hello:
    get:
      operationId: hello
      responses: {"200": {description: ok}}
`, uri), 0o644))

	runCLI(t, gcloudCLI("api-gateway", "apis", "create", api, "--quiet"))
	t.Cleanup(func() { _ = gcloudCLI("api-gateway", "apis", "delete", api, "--quiet").Run() })
	runCLI(t, gcloudCLI("api-gateway", "api-configs", "create", config, "--api="+api,
		"--openapi-spec="+spec, "--backend-auth-service-account="+email, "--quiet"))
	t.Cleanup(func() {
		_ = gcloudCLI("api-gateway", "api-configs", "delete", config, "--api="+api, "--quiet").Run()
	})
	runCLI(t, gcloudCLI("api-gateway", "gateways", "create", gateway, "--api="+api,
		"--api-config="+config, "--location="+location, "--quiet"))
	t.Cleanup(func() {
		_ = gcloudCLI("api-gateway", "gateways", "delete", gateway, "--location="+location, "--quiet").Run()
	})
	hostname := strings.TrimSpace(runCLI(t, gcloudCLI("api-gateway", "gateways", "describe", gateway,
		"--location="+location, "--format=value(defaultHostname)")))
	assert.Regexp(t, regexp.MustCompile(`^`+gateway+`-[0-9a-z]{18}\.uc\.gateway\.dev$`), hostname)

	status, body := requestGateway(t, hostname, "/hello")
	assert.Equal(t, http.StatusForbidden, status, "the service refuses an account it does not admit: %s", body)

	addServiceInvoker(t, serviceID, "serviceAccount:"+email)
	status, body = requestGateway(t, hostname, "/hello")
	require.Equal(t, http.StatusOK, status, "body=%q", body)
	assert.Equal(t, "GET /hello", body)

	status, body = requestGateway(t, hostname, "/elsewhere")
	assert.Equal(t, http.StatusNotFound, status)
	assert.JSONEq(t, `{"code":404,"message":"The current request is not defined by this API."}`, body)
}

// requestGateway sends a GET to https://<hostname><path>, reaching the
// simulator the way a resolver that maps the hostname to it would.
func requestGateway(t *testing.T, hostname, path string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, baseURL+path, nil)
	require.NoError(t, err)
	req.Host = hostname
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, string(body)
}

// TestAPIGateway_CLI_APIIAMPolicy grants a role on an API with `gcloud
// api-gateway apis add-iam-policy-binding` and reads it back with
// `get-iam-policy`.
func TestAPIGateway_CLI_APIIAMPolicy(t *testing.T) {
	t.Parallel()
	const api = "cli-apigw-iam"
	member := "serviceAccount:cli-apigw-viewer@" + project + ".iam.gserviceaccount.com"
	runCLI(t, gcloudCLI("api-gateway", "apis", "create", api, "--quiet"))
	t.Cleanup(func() { _ = gcloudCLI("api-gateway", "apis", "delete", api, "--quiet").Run() })

	runCLI(t, gcloudCLI("api-gateway", "apis", "add-iam-policy-binding", api,
		"--member="+member, "--role=roles/apigateway.viewer", "--format=json"))
	var policy struct {
		Etag     string `json:"etag"`
		Bindings []struct {
			Role    string   `json:"role"`
			Members []string `json:"members"`
		} `json:"bindings"`
	}
	parseJSON(t, runCLI(t, gcloudCLI("api-gateway", "apis", "get-iam-policy", api, "--format=json")), &policy)
	require.Len(t, policy.Bindings, 1)
	assert.Equal(t, "roles/apigateway.viewer", policy.Bindings[0].Role)
	assert.Equal(t, []string{member}, policy.Bindings[0].Members)
	assert.NotEmpty(t, policy.Etag)
}
