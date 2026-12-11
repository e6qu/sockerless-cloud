package gcp_tf_test

import (
	"net/http"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestTerraformCloudRunV2LivenessProbe applies a google_cloud_run_v2_service
// whose container carries template.containers.liveness_probe: once the probe
// fails, Cloud Run shuts the container down with SIGKILL, the request it was
// serving ends with 503 rather than the answer the container gives on
// SIGTERM, and the next request reaches a new instance.
func TestTerraformCloudRunV2LivenessProbe(t *testing.T) {
	image := buildProbeImage(t)
	fixtureDir := filepath.Join("fixtures", "cloudrun-liveness-probe")
	cleanTerraformFixture(t, fixtureDir)

	withImage := func(cmd *exec.Cmd) *exec.Cmd {
		cmd.Env = append(cmd.Env, "TF_VAR_image="+image)
		return cmd
	}
	out, err := runTimed(t, "terraform init", terraformCmdInDir(fixtureDir, "init"))
	require.NoError(t, err, "terraform init failed:\n%s", out)
	t.Cleanup(func() {
		out, err := runTimed(t, "terraform destroy", withImage(terraformCmdInDir(fixtureDir, "destroy", "-auto-approve")))
		require.NoError(t, err, "terraform destroy failed:\n%s", out)
	})
	out, err = runTimed(t, "terraform apply", withImage(terraformCmdInDir(fixtureDir, "apply", "-auto-approve")))
	require.NoError(t, err, "terraform apply failed:\n%s", out)

	outputs := readOutputsInDir(t, fixtureDir)
	assert.Equal(t, "/healthz", outputs.must(t, "liveness_probe_path"))
	uri, token := outputs.must(t, "liveness_uri"), outputs.must(t, "liveness_id_token")
	status, first := invokeWithIDToken(t, uri, "/id", token)
	require.Equal(t, http.StatusOK, status, "body=%q", first)
	status, body := invokeWithIDToken(t, uri, "/wedge", token)
	assert.Equal(t, http.StatusServiceUnavailable, status, "body=%q", body)
	assert.NotContains(t, body, "terminated", "a failed liveness probe sends SIGKILL, not SIGTERM")
	status, second := invokeWithIDToken(t, uri, "/id", token)
	require.Equal(t, http.StatusOK, status, "body=%q", second)
	assert.NotEqual(t, first, second, "the next request reaches a new instance")
}
