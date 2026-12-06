package azure_cli_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// `az storage account create --enable-alw` with a default policy makes every
// container of the account support version-level immutability, and an
// upload inherits the account's default policy.
func TestStorageAccountVersionLevelImmutabilityCLI(t *testing.T) {
	t.Parallel()
	env := startAzLoginSimulator(t)
	tagCLILogin(t, env, "sockerless-storage-account-worm")

	const rg, account = "cli-account-worm-rg", "cliaccountworm"
	runCLI(t, env.command("group", "create", "-n", rg, "-l", "eastus", "-o", "json"))
	var created struct {
		ImmutableStorageWithVersioning struct {
			Enabled            bool `json:"enabled"`
			ImmutabilityPolicy struct {
				ImmutabilityPeriodSinceCreationInDays int    `json:"immutabilityPeriodSinceCreationInDays"`
				State                                 string `json:"state"`
				AllowProtectedAppendWrites            bool   `json:"allowProtectedAppendWrites"`
			} `json:"immutabilityPolicy"`
		} `json:"immutableStorageWithVersioning"`
	}
	parseJSON(t, runCLI(t, env.command("storage", "account", "create", "-n", account, "-g", rg,
		"-l", "eastus", "--sku", "Standard_LRS", "--enable-alw",
		"--immutability-period-in-days", "2", "--immutability-state", "Unlocked",
		"--allow-protected-append-writes", "true", "-o", "json")), &created)
	assert.True(t, created.ImmutableStorageWithVersioning.Enabled)
	assert.Equal(t, 2, created.ImmutableStorageWithVersioning.ImmutabilityPolicy.ImmutabilityPeriodSinceCreationInDays)
	assert.Equal(t, "Unlocked", created.ImmutableStorageWithVersioning.ImmutabilityPolicy.State)
	assert.True(t, created.ImmutableStorageWithVersioning.ImmutabilityPolicy.AllowProtectedAppendWrites)

	var service struct {
		IsVersioningEnabled bool `json:"isVersioningEnabled"`
	}
	parseJSON(t, runCLI(t, env.command("storage", "account", "blob-service-properties", "show", "-n", account, "-g", rg, "-o", "json")), &service)
	assert.True(t, service.IsVersioningEnabled, "version-level immutability turns versioning on")

	var keys []struct {
		Value string `json:"value"`
	}
	parseJSON(t, runCLI(t, env.command("storage", "account", "keys", "list", "-n", account, "-g", rg, "-o", "json")), &keys)
	require.NotEmpty(t, keys)
	connection := "DefaultEndpointsProtocol=https;AccountName=" + account + ";AccountKey=" + keys[0].Value +
		";BlobEndpoint=" + env.baseURL + "/" + account
	runCLI(t, env.command("storage", "container", "create", "-n", "ledger", "--connection-string", connection, "-o", "json"))
	var container struct {
		ImmutableStorageWithVersioning struct {
			Enabled bool `json:"enabled"`
		} `json:"immutableStorageWithVersioning"`
	}
	parseJSON(t, runCLI(t, env.command("storage", "container-rm", "show", "--storage-account", account, "-g", rg,
		"-n", "ledger", "-o", "json")), &container)
	assert.True(t, container.ImmutableStorageWithVersioning.Enabled, "the container inherits version-level support")

	src := filepath.Join(t.TempDir(), "upload")
	require.NoError(t, os.WriteFile(src, []byte("closed"), 0o600))
	runCLI(t, env.command("storage", "blob", "upload", "-c", "ledger", "-n", "2026.csv", "-f", src,
		"--connection-string", connection, "--only-show-errors", "-o", "json"))
	var props struct {
		ImmutabilityPolicy struct {
			ExpiryTime string `json:"expiryTime"`
			PolicyMode string `json:"policyMode"`
		} `json:"immutabilityPolicy"`
	}
	parseJSON(t, runCLI(t, env.command("storage", "blob", "show", "-c", "ledger", "-n", "2026.csv",
		"--connection-string", connection, "--only-show-errors", "-o", "json")), &props)
	assert.NotEmpty(t, props.ImmutabilityPolicy.ExpiryTime, "the upload inherits the account's default policy")
	assert.Equal(t, "unlocked", props.ImmutabilityPolicy.PolicyMode)
}
