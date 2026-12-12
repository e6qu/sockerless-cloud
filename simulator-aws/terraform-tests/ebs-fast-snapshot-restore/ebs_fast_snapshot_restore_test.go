package ebsfastsnapshotrestore_test

import (
	"encoding/json"
	"testing"

	"github.com/e6qu/sockerless-cloud/simulator-aws/terraform-tests/internal/tfsim"
	"github.com/stretchr/testify/require"
)

// TestEBSFastSnapshotRestoreTerraform enables fast snapshot restore through
// aws_ebs_fast_snapshot_restore, which waits for it to reach enabled, plans
// no drift, and destroys it, which waits for disabled.
func TestEBSFastSnapshotRestoreTerraform(t *testing.T) {
	env := tfsim.Start(t, ".")
	env.Terraform(t, "init")
	env.Terraform(t, "apply", "-auto-approve")

	var outputs map[string]struct {
		Value string `json:"value"`
	}
	require.NoError(t, json.Unmarshal(env.Terraform(t, "output", "-json"), &outputs))
	require.Contains(t, outputs["snapshot_id"].Value, "snap-")
	require.Equal(t, "enabled", outputs["state"].Value)

	env.Terraform(t, "plan", "-detailed-exitcode")
	env.Terraform(t, "destroy", "-auto-approve")
}
