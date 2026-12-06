package azure_cli_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// `az storage account blob-service-properties update
// --enable-last-access-tracking` turns access time tracking on, after which
// `az storage blob show` reports a blob's last access time, and
// `az storage account management-policy create` keeps a lifecycle policy
// whose rules read it.
func TestStorageLifecyclePolicyCLI(t *testing.T) {
	t.Parallel()
	env := startAzLoginSimulator(t)
	tagCLILogin(t, env, "sockerless-storage-lifecycle")

	const rg, account, container, blobName = "cli-lifecycle-rg", "clilifecycle", "tracked", "report.csv"
	runCLI(t, env.command("group", "create", "-n", rg, "-l", "eastus", "-o", "json"))
	runCLI(t, env.command("storage", "account", "create", "-n", account, "-g", rg,
		"-l", "eastus", "--sku", "Standard_LRS", "-o", "json"))
	var service struct {
		LastAccessTimeTrackingPolicy struct {
			Enable                    bool     `json:"enable"`
			Name                      string   `json:"name"`
			TrackingGranularityInDays int      `json:"trackingGranularityInDays"`
			BlobType                  []string `json:"blobType"`
		} `json:"lastAccessTimeTrackingPolicy"`
	}
	parseJSON(t, runCLI(t, env.command("storage", "account", "blob-service-properties", "update", "-n", account, "-g", rg,
		"--enable-last-access-tracking", "true", "-o", "json")), &service)
	assert.True(t, service.LastAccessTimeTrackingPolicy.Enable)
	assert.Equal(t, "AccessTimeTracking", service.LastAccessTimeTrackingPolicy.Name)
	assert.Equal(t, 1, service.LastAccessTimeTrackingPolicy.TrackingGranularityInDays)
	assert.Equal(t, []string{"blockBlob"}, service.LastAccessTimeTrackingPolicy.BlobType)

	dir := t.TempDir()
	policyFile := filepath.Join(dir, "policy.json")
	require.NoError(t, os.WriteFile(policyFile, []byte(`{"rules":[{"name":"archive-idle","enabled":true,"type":"Lifecycle",
		"definition":{"filters":{"blobTypes":["blockBlob"],"prefixMatch":["tracked/"]},
		"actions":{"baseBlob":{"tierToArchive":{"daysAfterLastAccessTimeGreaterThan":90,"daysAfterLastTierChangeGreaterThan":7},
		"delete":{"daysAfterLastAccessTimeGreaterThan":365}},"snapshot":{"delete":{"daysAfterCreationGreaterThan":30}}}}}]}`), 0o600))
	runCLI(t, env.command("storage", "account", "management-policy", "create", "--account-name", account, "-g", rg,
		"--policy", "@"+policyFile, "-o", "json"))
	var policy struct {
		LastModifiedTime string `json:"lastModifiedTime"`
		Policy           struct {
			Rules []struct {
				Name       string `json:"name"`
				Definition struct {
					Actions struct {
						BaseBlob struct {
							TierToArchive struct {
								DaysAfterLastAccessTimeGreaterThan float64 `json:"daysAfterLastAccessTimeGreaterThan"`
							} `json:"tierToArchive"`
						} `json:"baseBlob"`
					} `json:"actions"`
				} `json:"definition"`
			} `json:"rules"`
		} `json:"policy"`
	}
	parseJSON(t, runCLI(t, env.command("storage", "account", "management-policy", "show", "--account-name", account, "-g", rg, "-o", "json")), &policy)
	require.Len(t, policy.Policy.Rules, 1)
	assert.Equal(t, "archive-idle", policy.Policy.Rules[0].Name)
	assert.EqualValues(t, 90, policy.Policy.Rules[0].Definition.Actions.BaseBlob.TierToArchive.DaysAfterLastAccessTimeGreaterThan)
	assert.NotEmpty(t, policy.LastModifiedTime)

	var keys []struct {
		Value string `json:"value"`
	}
	parseJSON(t, runCLI(t, env.command("storage", "account", "keys", "list", "-n", account, "-g", rg, "-o", "json")), &keys)
	require.NotEmpty(t, keys)
	connection := "DefaultEndpointsProtocol=https;AccountName=" + account + ";AccountKey=" + keys[0].Value +
		";BlobEndpoint=" + env.baseURL + "/" + account
	runCLI(t, env.command("storage", "container", "create", "-n", container, "--connection-string", connection, "-o", "json"))
	src := filepath.Join(dir, "upload")
	require.NoError(t, os.WriteFile(src, []byte("a,b"), 0o600))
	runCLI(t, env.command("storage", "blob", "upload", "-c", container, "-n", blobName, "-f", src,
		"--connection-string", connection, "--only-show-errors", "-o", "json"))
	var shown struct {
		LastAccessedOn string `json:"lastAccessedOn"`
	}
	parseJSON(t, runCLI(t, env.command("storage", "blob", "show", "-c", container, "-n", blobName,
		"--connection-string", connection, "--only-show-errors", "-o", "json")), &shown)
	assert.NotEmpty(t, shown.LastAccessedOn, "a write under access time tracking sets the last access time")

	runCLI(t, env.command("storage", "account", "management-policy", "delete", "--account-name", account, "-g", rg))
}
