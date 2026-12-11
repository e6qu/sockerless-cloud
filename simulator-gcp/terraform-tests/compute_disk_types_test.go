package gcp_tf_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A google_compute_disk and a google_compute_region_disk that name no size
// take their type's default, read back without drift, and a disk below its
// type's minimum fails to apply. The machine types a zone offers follow the
// processors it carries.
func TestTerraformComputeDiskTypeSizes(t *testing.T) {
	fixtureDir := filepath.Join("fixtures", "compute-disk-types")
	cleanTerraformFixture(t, fixtureDir)

	out, err := runTimed(t, "terraform init", terraformCmdInDir(fixtureDir, "init"))
	require.NoError(t, err, "terraform init failed:\n%s", out)
	out, err = runTimed(t, "terraform apply", terraformCmdInDir(fixtureDir, "apply", "-auto-approve"))
	require.NoError(t, err, "terraform apply failed:\n%s", out)
	t.Cleanup(func() {
		out, err := runTimed(t, "terraform destroy", terraformCmdInDir(fixtureDir, "destroy", "-auto-approve"))
		assert.NoError(t, err, "terraform destroy failed:\n%s", out)
	})
	outputs := readOutputsInDir(t, fixtureDir)
	assert.Equal(t, float64(1024), outputs.mustNumber(t, "extreme_size"), "an Extreme Persistent Disk defaults to 1 TiB")
	assert.Equal(t, float64(100), outputs.mustNumber(t, "regional_size"), "a regional Balanced Persistent Disk defaults to 100 GiB")
	seoul := strings.Split(outputs.must(t, "seoul_machine_types"), ",")
	assert.Contains(t, seoul, "e2-standard-2", "Seoul carries AMD Milan, an E2 processor")
	assert.NotContains(t, seoul, "n1-standard-1", "Seoul carries none of N1's Intel processors")

	out, err = runTimed(t, "terraform plan", terraformCmdInDir(fixtureDir, "plan", "-detailed-exitcode"))
	require.NoError(t, err, "the defaulted disks plan no change:\n%s", out)

	out, err = runTimed(t, "terraform apply (undersized)", terraformCmdInDir(fixtureDir, "apply", "-auto-approve", "-var", "undersized_extreme=true"))
	require.Error(t, err, "a 100 GiB Extreme Persistent Disk must not apply:\n%s", out)
	assert.Contains(t, string(out), "500GB-64TB")
}
