package gcp_cli_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGcloudComputeDisks_CRUD(t *testing.T) {
	t.Parallel()
	zone := "us-central1-a"
	name := "sim-disk-cli-1"

	out, err := gcloudCLI("compute", "disks", "create", name,
		"--zone="+zone,
		"--size=10",
		"--type=pd-balanced",
		"--format=value(name)").CombinedOutput()
	require.NoError(t, err, "create: %s", out)

	described := computeDiskJSON(t, name, zone)
	assert.Equal(t, name, described.Name)
	assert.Equal(t, "10", described.SizeGb)
	assert.True(t, strings.HasSuffix(described.Type, "/diskTypes/pd-balanced"),
		"the disk is the type the create asked for: %q", described.Type)
	assert.Equal(t, "READY", described.Status)

	out, err = gcloudCLI("compute", "disks", "list",
		"--filter=zone:("+zone+")",
		"--format=value(name)").CombinedOutput()
	require.NoError(t, err, "list: %s", out)
	assert.Contains(t, string(out), name)

	// Read the size back so a resize that answered DONE without growing the disk
	// fails.
	out, err = gcloudCLI("compute", "disks", "resize", name,
		"--zone="+zone,
		"--size=20",
		"--quiet").CombinedOutput()
	require.NoError(t, err, "resize: %s", out)
	assert.Equal(t, "20", computeDiskJSON(t, name, zone).SizeGb,
		"the resize moved the disk's size")

	out, err = gcloudCLI("compute", "disks", "delete", name,
		"--zone="+zone,
		"--quiet").CombinedOutput()
	require.NoError(t, err, "delete: %s", out)

	out, err = gcloudCLI("compute", "disks", "describe", name,
		"--zone="+zone, "--format=json").CombinedOutput()
	require.Error(t, err, "describing a deleted disk must fail: %s", out)
}

// sizeGb is an int64 the Compute Engine Discovery document encodes as a string.
type computeDisk struct {
	Name   string `json:"name"`
	SizeGb string `json:"sizeGb"`
	Type   string `json:"type"`
	Status string `json:"status"`
}

func computeDiskJSON(t *testing.T, name, zone string) computeDisk {
	t.Helper()
	out, err := gcloudCLI("compute", "disks", "describe", name,
		"--zone="+zone,
		"--format=json").CombinedOutput()
	require.NoError(t, err, "describe: %s", out)
	var disk computeDisk
	parseJSONObject(t, string(out), &disk)
	return disk
}

// gcloud reads each disk type's default and valid size, a disk created with
// no size takes its type's default, and one outside its type's range fails.
func TestGcloudComputeDiskTypes_Sizes(t *testing.T) {
	t.Parallel()
	zone := "us-central1-a"

	out, err := gcloudCLI("compute", "disk-types", "describe", "pd-extreme",
		"--zone="+zone, "--format=value(defaultDiskSizeGb,validDiskSize)").CombinedOutput()
	require.NoError(t, err, "describe disk type: %s", out)
	assert.Equal(t, "1024\t500GB-64TB", strings.TrimSpace(string(out)))

	out, err = gcloudCLI("compute", "disk-types", "list",
		"--filter=zone:("+zone+")", "--format=value(name)").CombinedOutput()
	require.NoError(t, err, "list disk types: %s", out)
	for _, name := range []string{"pd-standard", "pd-balanced", "pd-ssd", "pd-extreme", "hyperdisk-balanced", "hyperdisk-throughput", "local-ssd"} {
		assert.Contains(t, strings.Fields(string(out)), name)
	}

	out, err = gcloudCLI("compute", "disks", "create", "sim-disk-cli-throughput",
		"--zone="+zone, "--type=hyperdisk-throughput", "--format=value(name)").CombinedOutput()
	require.NoError(t, err, "create: %s", out)
	assert.Equal(t, "2048", computeDiskJSON(t, "sim-disk-cli-throughput", zone).SizeGb,
		"a Hyperdisk Throughput volume that names no size takes 2 TiB")
	out, err = gcloudCLI("compute", "disks", "delete", "sim-disk-cli-throughput",
		"--zone="+zone, "--quiet").CombinedOutput()
	require.NoError(t, err, "delete: %s", out)

	out, err = gcloudCLI("compute", "disks", "create", "sim-disk-cli-small-extreme",
		"--zone="+zone, "--type=pd-extreme", "--size=100GB").CombinedOutput()
	require.Error(t, err, "a 100 GiB Extreme Persistent Disk must be refused: %s", out)
	assert.Contains(t, string(out), "500GB-64TB")
}

// gcloud reads the processors a zone carries.
func TestGcloudComputeZones_CPUPlatforms(t *testing.T) {
	t.Parallel()
	out, err := gcloudCLI("compute", "zones", "describe", "us-central1-a",
		"--format=value(availableCpuPlatforms.list(separator=';'))").CombinedOutput()
	require.NoError(t, err, "describe zone: %s", out)
	platforms := strings.Split(strings.TrimSpace(string(out)), ";")
	assert.Contains(t, platforms, "Intel Ivy Bridge")
	assert.Contains(t, platforms, "AMD Turin")
	assert.Contains(t, platforms, "NVIDIA Grace")
}

// gcloud lists a zone's machine types: only those whose series runs on a
// processor the zone carries.
func TestGcloudComputeMachineTypes_FollowTheZoneProcessors(t *testing.T) {
	t.Parallel()
	out, err := gcloudCLI("compute", "machine-types", "list", "--zones=asia-southeast3-a",
		"--format=value(name)").CombinedOutput()
	require.NoError(t, err, "list machine types: %s", out)
	names := strings.Fields(string(out))
	assert.Contains(t, names, "e2-standard-2", "the zone carries AMD Milan, an E2 processor")
	assert.NotContains(t, names, "n1-standard-1", "the zone carries none of N1's Intel processors")
	assert.NotContains(t, names, "t2a-standard-1", "the zone carries no Ampere Altra")

	out, err = gcloudCLI("compute", "machine-types", "describe", "t2a-standard-1",
		"--zone=southamerica-west1-c").CombinedOutput()
	require.Error(t, err, "Santiago offers no Tau T2A machine type: %s", out)
	assert.Contains(t, string(out), "was not found")
}
