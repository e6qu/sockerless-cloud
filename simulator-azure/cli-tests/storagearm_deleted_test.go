package azure_cli_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type cliARMListed struct {
	Name                   string `json:"name"`
	Deleted                bool   `json:"deleted"`
	Version                string `json:"version"`
	DeletedTime            string `json:"deletedTime"`
	RemainingRetentionDays int    `json:"remainingRetentionDays"`
	SnapshotTime           string `json:"snapshotTime"`
}

// `az storage container-rm list --include-deleted` and
// `az storage share-rm list --include-deleted --include-snapshot` list what the
// delete-retention policies keep, and `az storage share-rm restore` brings a
// deleted share and its snapshots back through the resource provider.
func TestStorageARMListsDeletedContainersAndSharesCLI(t *testing.T) {
	t.Parallel()
	env := startAzLoginSimulator(t)
	tagCLILogin(t, env, "sockerless-arm-deleted")

	const rg, account = "cli-arm-deleted-rg", "cliarmdeleted"
	runCLI(t, env.command("group", "create", "-n", rg, "-l", "eastus", "-o", "json"))
	runCLI(t, env.command("storage", "account", "create", "-n", account, "-g", rg,
		"-l", "eastus", "--sku", "Standard_LRS", "-o", "json"))

	runCLI(t, env.command("storage", "account", "blob-service-properties", "update", "-n", account, "-g", rg,
		"--enable-container-delete-retention", "true", "--container-delete-retention-days", "4", "-o", "json"))
	for _, name := range []string{"kept", "dropped"} {
		runCLI(t, env.command("storage", "container-rm", "create", "--storage-account", account, "-g", rg,
			"-n", name, "-o", "json"))
	}
	runCLI(t, env.command("storage", "container-rm", "delete", "--storage-account", account, "-g", rg,
		"-n", "dropped", "--yes"))

	var live []cliARMListed
	parseJSON(t, runCLI(t, env.command("storage", "container-rm", "list", "--storage-account", account, "-g", rg,
		"-o", "json")), &live)
	require.Len(t, live, 1)
	assert.Equal(t, "kept", live[0].Name)

	var containers []cliARMListed
	out := runCLI(t, env.command("storage", "container-rm", "list", "--storage-account", account, "-g", rg,
		"--include-deleted", "-o", "json"))
	parseJSON(t, out, &containers)
	var droppedFound bool
	for _, c := range containers {
		if c.Name == "dropped" && c.Deleted {
			droppedFound = true
			assert.NotEmpty(t, c.Version)
			assert.NotEmpty(t, c.DeletedTime)
			assert.Equal(t, 4, c.RemainingRetentionDays)
		}
	}
	require.True(t, droppedFound, "--include-deleted lists the soft-deleted container: %s", out)

	runCLI(t, env.command("storage", "account", "file-service-properties", "update", "-n", account, "-g", rg,
		"--enable-delete-retention", "true", "--delete-retention-days", "6", "-o", "json"))
	runCLI(t, env.command("storage", "share-rm", "create", "--storage-account", account, "-g", rg,
		"-n", "kept-share", "--quota", "5", "-o", "json"))
	var snap struct {
		SnapshotTime string `json:"snapshotTime"`
	}
	parseJSON(t, runCLI(t, env.command("storage", "share-rm", "snapshot", "--storage-account", account, "-g", rg,
		"-n", "kept-share", "-o", "json")), &snap)
	require.NotEmpty(t, snap.SnapshotTime, "share-rm snapshot takes a snapshot")
	runCLI(t, env.command("storage", "share-rm", "create", "--storage-account", account, "-g", rg,
		"-n", "dropped-share", "--quota", "5", "-o", "json"))
	var droppedSnap struct {
		SnapshotTime string `json:"snapshotTime"`
	}
	parseJSON(t, runCLI(t, env.command("storage", "share-rm", "snapshot", "--storage-account", account, "-g", rg,
		"-n", "dropped-share", "-o", "json")), &droppedSnap)
	require.NotEmpty(t, droppedSnap.SnapshotTime)
	runCLI(t, env.command("storage", "share-rm", "delete", "--storage-account", account, "-g", rg,
		"-n", "dropped-share", "--include", "snapshots", "--yes"))

	var shares []cliARMListed
	out = runCLI(t, env.command("storage", "share-rm", "list", "--storage-account", account, "-g", rg,
		"--include-deleted", "--include-snapshot", "-o", "json"))
	parseJSON(t, out, &shares)
	var deleted *cliARMListed
	var snapshots int
	for i, s := range shares {
		if s.Name == "dropped-share" && s.Deleted {
			deleted = &shares[i]
		}
		if s.Name == "kept-share" && s.SnapshotTime != "" {
			snapshots++
		}
	}
	assert.Equal(t, 1, snapshots, "--include-snapshot lists the share's snapshot: %s", out)
	require.NotNil(t, deleted, "--include-deleted lists the soft-deleted share: %s", out)
	assert.NotEmpty(t, deleted.Version)
	assert.Equal(t, 6, deleted.RemainingRetentionDays)

	runCLI(t, env.command("storage", "share-rm", "restore", "--storage-account", account, "-g", rg,
		"-n", "dropped-share", "--deleted-version", deleted.Version, "-o", "json"))
	var restored struct {
		Name       string `json:"name"`
		ShareQuota int    `json:"shareQuota"`
	}
	parseJSON(t, runCLI(t, env.command("storage", "share-rm", "show", "--storage-account", account, "-g", rg,
		"-n", "dropped-share", "-o", "json")), &restored)
	assert.Equal(t, "dropped-share", restored.Name)
	assert.Equal(t, 5, restored.ShareQuota, "the restored share keeps its quota")

	var after []cliARMListed
	out = runCLI(t, env.command("storage", "share-rm", "list", "--storage-account", account, "-g", rg,
		"--include-snapshot", "-o", "json"))
	parseJSON(t, out, &after)
	var restoredSnapshots int
	for _, s := range after {
		if s.Name == "dropped-share" && s.SnapshotTime != "" {
			restoredSnapshots++
		}
	}
	assert.Equal(t, 1, restoredSnapshots, "share-rm restore brings the share's snapshot back: %s", out)

	failure := runStorageCLIExpectFailure(t, env.command("storage", "share-rm", "delete", "--storage-account", account, "-g", rg,
		"-n", "dropped-share", "--include", "none", "--yes"))
	assert.Contains(t, failure, "ShareHasSnapshots", "--include none refuses a share that has snapshots")
	runCLI(t, env.command("storage", "share-rm", "delete", "--storage-account", account, "-g", rg,
		"-n", "dropped-share", "--include", "snapshots", "--yes"))
}
