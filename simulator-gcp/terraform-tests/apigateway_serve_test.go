package gcp_tf_test

import (
	"encoding/json"
	"io"
	"net/http"
	"os/exec"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestTerraformAPIGatewayServesACloudRunService deploys a gateway with
// google_api_gateway_api_config's gateway_config.backend_config naming the
// account the gateway authenticates to its backend as, and calls the
// gateway's default_hostname: the private Cloud Run service its spec names
// answers once google_cloud_run_v2_service_iam_member grants that account
// roles/run.invoker, and refuses it once the member is gone.
func TestTerraformAPIGatewayServesACloudRunService(t *testing.T) {
	image := buildProbeImage(t)
	fixtureDir := filepath.Join("fixtures", "api-gateway-serve")
	cleanTerraformFixture(t, fixtureDir)

	withVars := func(cmd *exec.Cmd, grant bool) *exec.Cmd {
		cmd.Env = append(cmd.Env, "TF_VAR_image="+image)
		if !grant {
			cmd.Env = append(cmd.Env, "TF_VAR_grant_invoker=false")
		}
		return cmd
	}
	out, err := runTimed(t, "terraform init", terraformCmdInDir(fixtureDir, "init"))
	require.NoError(t, err, "terraform init failed:\n%s", out)
	t.Cleanup(func() {
		out, err := runTimed(t, "terraform destroy", withVars(terraformCmdInDir(fixtureDir, "destroy", "-auto-approve"), true))
		require.NoError(t, err, "terraform destroy failed:\n%s", out)
	})
	out, err = runTimed(t, "terraform apply", withVars(terraformCmdInDir(fixtureDir, "apply", "-auto-approve"), true))
	require.NoError(t, err, "terraform apply failed:\n%s", out)

	outputs := readOutputsInDir(t, fixtureDir)
	hostname := outputs.must(t, "default_hostname")
	assert.Contains(t, apiViewers(t, "tf-apigw-serve"), outputs.must(t, "viewer_member"),
		"the API's policy carries the member google_api_gateway_api_iam_member granted")
	assert.Regexp(t, regexp.MustCompile(`^tf-apigw-serve-[0-9a-z]{18}\.uc\.gateway\.dev$`), hostname)

	status, body := callGatewayHost(t, hostname, "/items/42")
	require.Equal(t, http.StatusOK, status, "body=%q", body)
	assert.Equal(t, "GET /items/42", body, "a top-level backend appends the request path to its address")

	status, body = callGatewayHost(t, hostname, "/items")
	assert.Equal(t, http.StatusNotFound, status)
	assert.JSONEq(t, `{"code":404,"message":"The current request is not defined by this API."}`, body)

	out, err = runTimed(t, "terraform apply", withVars(terraformCmdInDir(fixtureDir, "apply", "-auto-approve"), false))
	require.NoError(t, err, "terraform apply without the member failed:\n%s", out)
	status, body = callGatewayHost(t, hostname, "/items/42")
	assert.Equal(t, http.StatusForbidden, status, "body=%q", body)
}

// apiViewers reads the members bound to roles/apigateway.viewer on the API
// through the API Gateway v1 getIamPolicy method.
func apiViewers(t *testing.T, apiID string) []string {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet,
		baseURL+"/v1/projects/test-project/locations/global/apis/"+apiID+":getIamPolicy", nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+accessToken)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var policy struct {
		Bindings []struct {
			Role    string   `json:"role"`
			Members []string `json:"members"`
		} `json:"bindings"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&policy))
	var members []string
	for _, binding := range policy.Bindings {
		if binding.Role == "roles/apigateway.viewer" {
			members = append(members, binding.Members...)
		}
	}
	return members
}

// callGatewayHost sends a GET to https://<hostname><path>, reaching the
// simulator the way a resolver that maps the hostname to it would.
func callGatewayHost(t *testing.T, hostname, path string) (int, string) {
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
