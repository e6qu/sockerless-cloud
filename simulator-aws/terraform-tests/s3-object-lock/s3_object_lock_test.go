package s3_object_lock_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/e6qu/sockerless-cloud/simulator-aws/terraform-tests/internal/tfsim"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestS3ObjectLockTerraform creates an Object Lock bucket with a default
// GOVERNANCE retention, an object that takes it, one under explicit GOVERNANCE
// retention, one under a legal hold, one under an event hold, and a second
// bucket whose default retention puts an event hold on its object. Destroying the GOVERNANCE-retained
// object without bypassing governance retention is refused; force_destroy
// bypasses it, lifts legal holds and destroys everything.
func TestS3ObjectLockTerraform(t *testing.T) {
	env := tfsim.Start(t, ".")
	env.Terraform(t, "init")
	env.Terraform(t, "apply", "-auto-approve")
	outputs := readOutputs(t, env)
	version := outputs["defaulted_version_id"]
	assert.NotEmpty(t, version)
	assert.NotEqual(t, "null", version, "Object Lock turns versioning on, so the write gets a version id of its own")
	assert.Equal(t, "GOVERNANCE", outputs["default_mode"], "the object takes the bucket's default retention")
	until, err := time.Parse(time.RFC3339, outputs["default_retain_until"])
	require.NoError(t, err)
	assert.WithinDuration(t, time.Now().AddDate(0, 0, 1), until, 10*time.Minute)
	assert.Equal(t, "GOVERNANCE", outputs["governed_mode"])
	assert.Equal(t, "ON", outputs["held_status"])
	assert.Equal(t, "ON", outputs["event_hold"])
	assert.Equal(t, "30", outputs["event_hold_days"])
	assert.Equal(t, "ON", outputs["default_event_hold"], "the object takes the bucket's default event hold")
	assert.Equal(t, "1", outputs["default_event_hold_years"])
	env.Terraform(t, "plan", "-detailed-exitcode", "-target=aws_s3_object.event_held")

	out := env.TerraformFails(t, "destroy", "-auto-approve", "-target=aws_s3_object.governed")
	assert.Contains(t, string(out), "AccessDenied", "GOVERNANCE retention refuses a delete that does not bypass it")

	env.Terraform(t, "apply", "-auto-approve", "-var", "force_destroy=true")
	env.Terraform(t, "destroy", "-auto-approve", "-var", "force_destroy=true")
}

func readOutputs(t *testing.T, env *tfsim.Env) map[string]string {
	t.Helper()
	var raw map[string]struct {
		Value string `json:"value"`
	}
	require.NoError(t, json.Unmarshal(env.Terraform(t, "output", "-json"), &raw))
	out := map[string]string{}
	for key, value := range raw {
		out[key] = value.Value
	}
	return out
}
