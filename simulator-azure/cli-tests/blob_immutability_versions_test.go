package azure_cli_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// `az storage container-rm create --enable-vlw` makes a container that
// supports version-level immutability, `az storage container immutability-policy
// create` gives it a default policy every new version inherits, and an
// overwrite keeps the protected version while a delete of the protected
// current version is refused.
// `az storage container-rm migrate-vlw` refuses a container without a policy
// and migrates one with a policy.
func TestBlobVersionLevelImmutabilityCLI(t *testing.T) {
	t.Parallel()
	env := startAzLoginSimulator(t)
	tagCLILogin(t, env, "sockerless-blob-vlw")

	const rg, account = "cli-blob-vlw-rg", "cliblobvlw"
	runCLI(t, env.command("group", "create", "-n", rg, "-l", "eastus", "-o", "json"))
	runCLI(t, env.command("storage", "account", "create", "-n", account, "-g", rg,
		"-l", "eastus", "--sku", "Standard_LRS", "-o", "json"))
	runCLI(t, env.command("storage", "account", "blob-service-properties", "update", "-n", account, "-g", rg,
		"--enable-versioning", "true", "-o", "json"))

	type vlwContainer struct {
		ImmutableStorageWithVersioning *struct {
			Enabled        bool   `json:"enabled"`
			MigrationState string `json:"migrationState"`
		} `json:"immutableStorageWithVersioning"`
	}
	var created vlwContainer
	parseJSON(t, runCLI(t, env.command("storage", "container-rm", "create", "-n", "ledger", "-g", rg,
		"--storage-account", account, "--enable-vlw", "-o", "json")), &created)
	require.NotNil(t, created.ImmutableStorageWithVersioning)
	assert.True(t, created.ImmutableStorageWithVersioning.Enabled)
	runCLI(t, env.command("storage", "container", "immutability-policy", "create", "-g", rg,
		"--account-name", account, "--container-name", "ledger", "--period", "1", "-o", "json"))

	var keys []struct {
		Value string `json:"value"`
	}
	parseJSON(t, runCLI(t, env.command("storage", "account", "keys", "list", "-n", account, "-g", rg, "-o", "json")), &keys)
	require.NotEmpty(t, keys)
	connection := "DefaultEndpointsProtocol=https;AccountName=" + account + ";AccountKey=" + keys[0].Value +
		";BlobEndpoint=" + env.baseURL + "/" + account
	blobCLI := func(args ...string) []string {
		return append(append([]string{"storage", "blob"}, args...), "--connection-string", connection, "--only-show-errors", "-o", "json")
	}
	src := filepath.Join(t.TempDir(), "upload")
	upload := func(container, payload string) {
		t.Helper()
		require.NoError(t, os.WriteFile(src, []byte(payload), 0o600))
		runCLI(t, env.command(blobCLI("upload", "-c", container, "-n", "entry.txt", "-f", src, "--overwrite")...))
	}

	upload("ledger", "first")
	var props struct {
		ImmutabilityPolicy struct {
			ExpiryTime string `json:"expiryTime"`
			PolicyMode string `json:"policyMode"`
		} `json:"immutabilityPolicy"`
	}
	parseJSON(t, runCLI(t, env.command(blobCLI("show", "-c", "ledger", "-n", "entry.txt")...)), &props)
	assert.NotEmpty(t, props.ImmutabilityPolicy.ExpiryTime, "the version inherits the container's default policy")
	assert.Equal(t, "unlocked", props.ImmutabilityPolicy.PolicyMode)

	upload("ledger", "second")
	var versions []struct {
		VersionID string `json:"versionId"`
	}
	parseJSON(t, runCLI(t, env.command(blobCLI("list", "-c", "ledger", "--include", "v")...)), &versions)
	require.Len(t, versions, 2, "the overwrite keeps the protected version")
	failure := runCLIExpectFailure(t, env.command(blobCLI("delete", "-c", "ledger", "-n", "entry.txt")...))
	assert.Contains(t, failure, "BlobImmutableDueToPolicy")

	runCLI(t, env.command("storage", "container-rm", "create", "-n", "legacy", "-g", rg,
		"--storage-account", account, "-o", "json"))
	upload("legacy", "before")
	failure = runCLIExpectFailure(t, env.command("storage", "container-rm", "migrate-vlw", "-n", "legacy", "-g", rg,
		"--storage-account", account))
	assert.Contains(t, failure, "must have an immutability policy set as a default policy")
	runCLI(t, env.command("storage", "container", "immutability-policy", "create", "-g", rg,
		"--account-name", account, "--container-name", "legacy", "--period", "1", "-o", "json"))
	runCLI(t, env.command("storage", "container-rm", "migrate-vlw", "-n", "legacy", "-g", rg,
		"--storage-account", account))
	var migrated vlwContainer
	parseJSON(t, runCLI(t, env.command("storage", "container-rm", "show", "-n", "legacy", "-g", rg,
		"--storage-account", account, "-o", "json")), &migrated)
	require.NotNil(t, migrated.ImmutableStorageWithVersioning)
	assert.True(t, migrated.ImmutableStorageWithVersioning.Enabled)
	assert.Equal(t, "Completed", migrated.ImmutableStorageWithVersioning.MigrationState)
	upload("legacy", "after")
}
