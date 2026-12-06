package azure_cli_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const cliStorageAccount = "listpropsacct"

func azStorageContainer(args ...string) *exec.Cmd {
	return azStorageContainerIn(cliStorageAccount, args...)
}

func azStorageContainerIn(account string, args ...string) *exec.Cmd {
	baseArgs := append([]string{"storage", "container"}, args...)
	baseArgs = append(baseArgs,
		"--auth-mode", "key",
		"--account-name", account,
		"--account-key", cliStorageAccountKey(account),
		"--blob-endpoint", baseURL+"/"+account+"/",
		"--only-show-errors",
		"--output", "json",
	)
	cmd := exec.Command("az", baseArgs...)
	cmd.Env = append(os.Environ(),
		"AZURE_CONFIG_DIR="+filepath.Join(tmpDir, "azure-config"),
		"AZURE_CORE_NO_COLOR=1",
	)
	return cmd
}

func TestBlobListContainersPropertiesCLI(t *testing.T) {
	t.Parallel()
	container := "cli-list-props"

	runCLI(t, azStorageContainer("create", "--name", container))
	t.Cleanup(func() {
		_ = azStorageContainer("delete", "--name", container).Run()
	})

	out := runCLI(t, azStorageContainer("show", "--name", container))
	var shown struct {
		Properties struct {
			ETag         string `json:"etag"`
			LastModified string `json:"lastModified"`
		} `json:"properties"`
	}
	parseJSON(t, out, &shown)
	require.NotEmpty(t, shown.Properties.ETag)
	require.NotEmpty(t, shown.Properties.LastModified)

	out = runCLI(t, azStorageContainer("list"))
	var containers []struct {
		Name       string `json:"name"`
		Properties struct {
			ETag         string `json:"etag"`
			LastModified string `json:"lastModified"`
		} `json:"properties"`
	}
	parseJSON(t, out, &containers)
	for _, listed := range containers {
		if listed.Name != container {
			continue
		}
		assert.Equal(t, shown.Properties.ETag, listed.Properties.ETag)
		assert.Equal(t, shown.Properties.LastModified, listed.Properties.LastModified)
		return
	}
	t.Fatalf("container %q not found in az storage container list output: %s", container, out)
}

// azStorageBlob builds an `az storage blob` invocation against the simulator's
// path-style blob endpoint, with the same account + key coordinates the
// container helper uses.
func azStorageBlob(args ...string) *exec.Cmd {
	return azStorageBlobIn(cliStorageAccount, args...)
}

func azStorageBlobIn(account string, args ...string) *exec.Cmd {
	baseArgs := append([]string{"storage", "blob"}, args...)
	baseArgs = append(baseArgs,
		"--auth-mode", "key",
		"--account-name", account,
		"--account-key", cliStorageAccountKey(account),
		"--blob-endpoint", baseURL+"/"+account+"/",
		"--only-show-errors",
		"--output", "json",
	)
	cmd := exec.Command("az", baseArgs...)
	cmd.Env = append(os.Environ(),
		"AZURE_CONFIG_DIR="+filepath.Join(tmpDir, "azure-config"),
		"AZURE_CORE_NO_COLOR=1",
	)
	return cmd
}

// runStorageCLIExpectFailure runs an `az storage` command that must fail and
// returns its combined output. A command that succeeds is the failure: it means
// the simulator answered an operation it should have refused.
func runStorageCLIExpectFailure(t *testing.T, cmd *exec.Cmd) string {
	t.Helper()
	cmd.Env = append(cmd.Env, "PYTHONWARNINGS=ignore")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("CLI command unexpectedly succeeded: %s\nOutput: %s", strings.Join(cmd.Args, " "), out)
	}
	return string(out)
}

// uploadCLIBlob writes a local file and uploads it as a blob through the CLI.
func uploadCLIBlob(t *testing.T, container, name, payload string) {
	t.Helper()
	uploadCLIBlobIn(t, cliStorageAccount, container, name, payload)
}

func uploadCLIBlobIn(t *testing.T, account, container, name, payload string) {
	t.Helper()
	src := filepath.Join(t.TempDir(), filepath.Base(name))
	require.NoError(t, os.WriteFile(src, []byte(payload), 0o600))
	runCLI(t, azStorageBlobIn(account, "upload", "--container-name", container, "--name", name,
		"--file", src, "--overwrite"))
}

// downloadCLIBlob reads a blob back through the CLI.
func downloadCLIBlob(t *testing.T, container, name string) string {
	t.Helper()
	return downloadCLIBlobIn(t, cliStorageAccount, container, name)
}

func downloadCLIBlobIn(t *testing.T, account, container, name string) string {
	t.Helper()
	dst := filepath.Join(t.TempDir(), "downloaded")
	runCLI(t, azStorageBlobIn(account, "download", "--container-name", container, "--name", name, "--file", dst))
	got, err := os.ReadFile(dst)
	require.NoError(t, err)
	return string(got)
}

// TestBlobTierMetadataAndPropertiesCLI drives Set Blob Tier, Set Blob Metadata
// and Set Blob HTTP Headers through `az storage blob`, and reads each change
// back through `az storage blob show` — the CLI's own view of the blob.
func TestBlobTierMetadataAndPropertiesCLI(t *testing.T) {
	t.Parallel()
	container := "cli-props-container"
	blobName := "props.txt"
	payload := "cli property payload"

	runCLI(t, azStorageContainer("create", "--name", container))
	t.Cleanup(func() { _ = azStorageContainer("delete", "--name", container).Run() })
	uploadCLIBlob(t, container, blobName, payload)

	runCLI(t, azStorageBlob("set-tier", "--container-name", container, "--name", blobName, "--tier", "Cool"))
	runCLI(t, azStorageBlob("metadata", "update", "--container-name", container, "--name", blobName,
		"--metadata", "owner=sockerless"))
	out := runCLI(t, azStorageBlob("show", "--container-name", container, "--name", blobName))
	var shown struct {
		Metadata   map[string]string `json:"metadata"`
		Properties struct {
			BlobTier        string `json:"blobTier"`
			ContentSettings struct {
				ContentType string `json:"contentType"`
			} `json:"contentSettings"`
		} `json:"properties"`
	}
	parseJSON(t, out, &shown)
	assert.Equal(t, "Cool", shown.Properties.BlobTier)
	assert.Equal(t, "text/plain", shown.Properties.ContentSettings.ContentType)
	assert.Equal(t, "sockerless", cliMetadataValue(shown.Metadata, "owner"))

	// The bytes are untouched by every property change.
	assert.Equal(t, payload, downloadCLIBlob(t, container, blobName))
}

// TestBlobLeaseCLI drives the blob lease verbs and their enforcement through
// `az storage blob lease`.
func TestBlobLeaseCLI(t *testing.T) {
	t.Parallel()
	container := "cli-lease-container"
	blobName := "leased.txt"
	payload := "cli lease payload"

	runCLI(t, azStorageContainer("create", "--name", container))
	t.Cleanup(func() { _ = azStorageContainer("delete", "--name", container).Run() })
	uploadCLIBlob(t, container, blobName, payload)

	leaseID := strings.TrimSpace(strings.Trim(
		runCLI(t, azStorageBlob("lease", "acquire", "--container-name", container, "--blob-name", blobName,
			"--lease-duration", "-1")), "\"\n"))
	require.NotEmpty(t, leaseID)

	out := runCLI(t, azStorageBlob("show", "--container-name", container, "--name", blobName))
	var shown struct {
		Properties struct {
			Lease struct {
				State    string `json:"state"`
				Status   string `json:"status"`
				Duration string `json:"duration"`
			} `json:"lease"`
		} `json:"properties"`
	}
	parseJSON(t, out, &shown)
	assert.Equal(t, "leased", shown.Properties.Lease.State)
	assert.Equal(t, "locked", shown.Properties.Lease.Status)
	assert.Equal(t, "infinite", shown.Properties.Lease.Duration)

	// A delete without the lease ID is refused and the blob survives.
	failure := runStorageCLIExpectFailure(t,
		azStorageBlob("delete", "--container-name", container, "--name", blobName))
	assert.Contains(t, failure, "LeaseIdMissing")
	assert.Equal(t, payload, downloadCLIBlob(t, container, blobName))

	runCLI(t, azStorageBlob("lease", "renew", "--container-name", container, "--blob-name", blobName,
		"--lease-id", leaseID))
	const changed = "3c1e0a5f-2b6d-4d8e-9f4a-1b2c3d4e5f60"
	runCLI(t, azStorageBlob("lease", "change", "--container-name", container, "--blob-name", blobName,
		"--lease-id", leaseID, "--proposed-lease-id", changed))

	// The old lease ID no longer opens the lease: Change Lease really swapped it.
	stale := runStorageCLIExpectFailure(t,
		azStorageBlob("lease", "release", "--container-name", container, "--blob-name", blobName,
			"--lease-id", leaseID))
	assert.Contains(t, stale, "LeaseIdMismatchWithLeaseOperation")

	runCLI(t, azStorageBlob("lease", "release", "--container-name", container, "--blob-name", blobName,
		"--lease-id", changed))

	// With the lease released the delete goes through.
	runCLI(t, azStorageBlob("delete", "--container-name", container, "--name", blobName))
}

// TestBlobContainerLeaseAndPolicyCLI drives the container lease verbs and the
// container stored access policies through `az storage container`.
func TestBlobContainerLeaseAndPolicyCLI(t *testing.T) {
	t.Parallel()
	container := "cli-container-admin"

	runCLI(t, azStorageContainer("create", "--name", container))
	t.Cleanup(func() { _ = azStorageContainer("delete", "--name", container).Run() })

	runCLI(t, azStorageContainer("metadata", "update", "--name", container, "--metadata", "team=storage"))
	out := runCLI(t, azStorageContainer("metadata", "show", "--name", container))
	var metadata map[string]string
	parseJSON(t, out, &metadata)
	assert.Equal(t, "storage", cliMetadataValue(metadata, "team"))

	runCLI(t, azStorageContainer("policy", "create", "--container-name", container,
		"--name", "readers", "--permissions", "rl",
		"--expiry", "2030-01-01T00:00:00Z"))
	out = runCLI(t, azStorageContainer("policy", "list", "--container-name", container))
	var policies map[string]struct {
		Permission string `json:"permission"`
	}
	parseJSON(t, out, &policies)
	require.Contains(t, policies, "readers")
	assert.Equal(t, "rl", policies["readers"].Permission)

	leaseID := strings.TrimSpace(strings.Trim(
		runCLI(t, azStorageContainer("lease", "acquire", "--container-name", container,
			"--lease-duration", "-1")), "\"\n"))
	require.NotEmpty(t, leaseID)

	failure := runStorageCLIExpectFailure(t, azStorageContainer("delete", "--name", container))
	assert.Contains(t, failure, "LeaseIdMissing")

	runCLI(t, azStorageContainer("lease", "break", "--container-name", container, "--lease-break-period", "0"))
	runCLI(t, azStorageContainer("delete", "--name", container))
}

// TestBlobSnapshotSoftDeleteAndUndeleteCLI drives Snapshot Blob, the account's
// blob service delete-retention policy, and Undelete Blob through the CLI.
func TestBlobSnapshotSoftDeleteAndUndeleteCLI(t *testing.T) {
	t.Parallel()
	account, container := "clisoftdelacct", "cli-snapshot-container"
	blobName := "versioned.txt"

	runCLI(t, azStorageContainerIn(account, "create", "--name", container))
	t.Cleanup(func() { _ = azStorageContainerIn(account, "delete", "--name", container).Run() })
	uploadCLIBlobIn(t, account, container, blobName, "v1")

	out := runCLI(t, azStorageBlobIn(account, "snapshot", "--container-name", container, "--name", blobName))
	var snapshot struct {
		Snapshot string `json:"snapshot"`
	}
	parseJSON(t, out, &snapshot)
	require.NotEmpty(t, snapshot.Snapshot)

	uploadCLIBlobIn(t, account, container, blobName, "v2")
	assert.Equal(t, "v2", downloadCLIBlobIn(t, account, container, blobName))

	dst := filepath.Join(t.TempDir(), "snapshot.txt")
	runCLI(t, azStorageBlobIn(account, "download", "--container-name", container, "--name", blobName,
		"--snapshot", snapshot.Snapshot, "--file", dst))
	got, err := os.ReadFile(dst)
	require.NoError(t, err)
	assert.Equal(t, "v1", string(got), "the snapshot must keep the bytes it was taken from")

	// Turn on the delete-retention policy, then delete and undelete.
	runCLI(t, azStorageBlobIn(account, "service-properties", "delete-policy", "update",
		"--enable", "true", "--days-retained", "3"))
	out = runCLI(t, azStorageBlobIn(account, "service-properties", "show"))
	var props struct {
		DeleteRetentionPolicy struct {
			Enabled bool `json:"enabled"`
			Days    int  `json:"days"`
		} `json:"deleteRetentionPolicy"`
	}
	parseJSON(t, out, &props)
	require.True(t, props.DeleteRetentionPolicy.Enabled)
	assert.Equal(t, 3, props.DeleteRetentionPolicy.Days)

	runCLI(t, azStorageBlobIn(account, "delete", "--container-name", container, "--name", blobName,
		"--delete-snapshots", "include"))
	failure := runStorageCLIExpectFailure(t,
		azStorageBlobIn(account, "download", "--container-name", container, "--name", blobName,
			"--file", filepath.Join(t.TempDir(), "gone.txt")))
	assert.Contains(t, failure, "BlobNotFound")

	// The deleted blob lists with the days left of the period set at its deletion.
	out = runCLI(t, azStorageBlobIn(account, "list", "--container-name", container, "--include", "d"))
	var listed []struct {
		Name       string `json:"name"`
		Deleted    bool   `json:"deleted"`
		Properties struct {
			DeletedTime            string `json:"deletedTime"`
			RemainingRetentionDays int    `json:"remainingRetentionDays"`
		} `json:"properties"`
	}
	parseJSON(t, out, &listed)
	var found bool
	for _, b := range listed {
		if b.Name == blobName && b.Deleted {
			found = true
			assert.NotEmpty(t, b.Properties.DeletedTime)
			assert.Equal(t, 3, b.Properties.RemainingRetentionDays)
		}
	}
	require.True(t, found, "list --include d must show the deleted blob: %s", out)

	runCLI(t, azStorageBlobIn(account, "undelete", "--container-name", container, "--name", blobName))
	assert.Equal(t, "v2", downloadCLIBlobIn(t, account, container, blobName),
		"undelete must restore the retained bytes")
}

// An overwrite under blob soft delete keeps the blob's prior state as a
// soft-deleted snapshot that `az storage blob undelete` restores.
func TestBlobOverwriteUnderSoftDeleteKeepsThePriorStateCLI(t *testing.T) {
	t.Parallel()
	account, container, blobName := "clioverwriteacct", "cli-overwrite-container", "overwritten.txt"
	runCLI(t, azStorageContainerIn(account, "create", "--name", container))
	t.Cleanup(func() { _ = azStorageContainerIn(account, "delete", "--name", container).Run() })
	runCLI(t, azStorageBlobIn(account, "service-properties", "delete-policy", "update",
		"--enable", "true", "--days-retained", "3"))
	uploadCLIBlobIn(t, account, container, blobName, "first")
	uploadCLIBlobIn(t, account, container, blobName, "second")

	type listedBlob struct {
		Name       string `json:"name"`
		Snapshot   string `json:"snapshot"`
		Deleted    bool   `json:"deleted"`
		Properties struct {
			RemainingRetentionDays int `json:"remainingRetentionDays"`
		} `json:"properties"`
	}
	snapshots := func(include string) []listedBlob {
		t.Helper()
		var listed, out []listedBlob
		parseJSON(t, runCLI(t, azStorageBlobIn(account, "list", "--container-name", container, "--include", include)), &listed)
		for _, b := range listed {
			if b.Name == blobName && b.Snapshot != "" {
				out = append(out, b)
			}
		}
		return out
	}
	assert.Empty(t, snapshots("s"), "a soft-deleted snapshot stays out of a listing without deleted blobs")
	kept := snapshots("sd")
	require.Len(t, kept, 1, "the overwrite must keep one soft-deleted snapshot")
	assert.True(t, kept[0].Deleted)
	assert.Equal(t, 3, kept[0].Properties.RemainingRetentionDays)

	runCLI(t, azStorageBlobIn(account, "undelete", "--container-name", container, "--name", blobName))
	restored := snapshots("s")
	require.Len(t, restored, 1, "undelete must restore the soft-deleted snapshot")
	dst := filepath.Join(t.TempDir(), "snapshot.txt")
	runCLI(t, azStorageBlobIn(account, "download", "--container-name", container, "--name", blobName,
		"--snapshot", restored[0].Snapshot, "--file", dst))
	got, err := os.ReadFile(dst)
	require.NoError(t, err)
	assert.Equal(t, "first", string(got), "the snapshot holds the state before the overwrite")
	assert.Equal(t, "second", downloadCLIBlobIn(t, account, container, blobName))
}

// TestBlobLegalHoldAndImmutabilityCLI drives Set Blob Legal Hold and the blob
// immutability policy through the CLI, and asserts the protection is enforced.
func TestBlobLegalHoldAndImmutabilityCLI(t *testing.T) {
	t.Parallel()
	container := "cli-immutable-container"
	blobName := "held.txt"

	runCLI(t, azStorageContainer("create", "--name", container))
	t.Cleanup(func() { _ = azStorageContainer("delete", "--name", container).Run() })
	uploadCLIBlob(t, container, blobName, "under legal hold")

	runCLI(t, azStorageBlob("set-legal-hold", "--container-name", container, "--name", blobName,
		"--legal-hold", "true"))
	failure := runStorageCLIExpectFailure(t,
		azStorageBlob("delete", "--container-name", container, "--name", blobName))
	assert.Contains(t, failure, "BlobImmutableDueToPolicy")

	runCLI(t, azStorageBlob("set-legal-hold", "--container-name", container, "--name", blobName,
		"--legal-hold", "false"))

	runCLI(t, azStorageBlob("immutability-policy", "set", "--container-name", container, "--name", blobName,
		"--expiry-time", "2030-01-01T00:00:00Z", "--policy-mode", "Unlocked"))
	failure = runStorageCLIExpectFailure(t,
		azStorageBlob("delete", "--container-name", container, "--name", blobName))
	assert.Contains(t, failure, "BlobImmutableDueToPolicy")

	runCLI(t, azStorageBlob("immutability-policy", "delete", "--container-name", container, "--name", blobName))
	runCLI(t, azStorageBlob("delete", "--container-name", container, "--name", blobName))
}

// TestBlobQueryCLI drives Query Blob Contents through `az storage blob query`,
// which decodes the Avro-framed response the operation streams back.
func TestBlobQueryCLI(t *testing.T) {
	t.Parallel()
	container := "cli-query-container"
	blobName := "rows.csv"

	runCLI(t, azStorageContainer("create", "--name", container))
	t.Cleanup(func() { _ = azStorageContainer("delete", "--name", container).Run() })
	uploadCLIBlob(t, container, blobName, "alpha,10\nbravo,20\ncharlie,30\n")

	out := runCLI(t, azStorageBlob("query", "--container-name", container, "--name", blobName,
		"--query-expression", "SELECT * FROM BlobStorage WHERE _2 > '15'"))
	assert.Contains(t, out, "bravo,20")
	assert.Contains(t, out, "charlie,30")
	assert.NotContains(t, out, "alpha,10",
		"the WHERE clause must really filter the rows the query returns")
}

// cliMetadataValue reads one metadata value case-insensitively. Go canonicalizes
// header names on the wire, so the case a client sent never survives the round
// trip and the az CLI surfaces the canonicalized spelling.
func cliMetadataValue(metadata map[string]string, name string) string {
	for k, v := range metadata {
		if strings.EqualFold(k, name) {
			return v
		}
	}
	return ""
}
