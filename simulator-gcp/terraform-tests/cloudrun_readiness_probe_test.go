package gcp_tf_test

import (
	"fmt"
	"net/http"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestTerraformCloudRunV2ReadinessProbe applies a google_cloud_run_v2_service
// whose container carries template.containers.readiness_probe: once the probe
// fails, the next request waits until it passes twice in a row. The container
// answers /unready only after its second failing probe, which Cloud Run sends
// once it has acted on the first, and counts the probes it passed since.
func TestTerraformCloudRunV2ReadinessProbe(t *testing.T) {
	image := buildProbeImage(t)
	fixtureDir := filepath.Join("fixtures", "cloudrun-readiness-probe")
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
	assert.Equal(t, "/ready", outputs.must(t, "readiness_probe_path"))
	uri, token := outputs.must(t, "readiness_uri"), outputs.must(t, "readiness_id_token")
	status, body := invokeWithIDToken(t, uri, "/unready", token)
	require.Equal(t, http.StatusOK, status, "body=%q", body)
	status, body = invokeWithIDToken(t, uri, "/after", token)
	require.Equal(t, http.StatusOK, status, "body=%q", body)
	var passes int
	_, err = fmt.Sscanf(body, "passes=%d", &passes)
	require.NoError(t, err, "body=%q", body)
	assert.GreaterOrEqual(t, passes, 2, "the request waits for two passing probes in a row")
}
