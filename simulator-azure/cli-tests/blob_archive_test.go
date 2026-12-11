package azure_cli_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// `az storage blob set-tier --tier Archive` takes a blob offline:
// `az storage blob download` fails with BlobArchived, `set-tier --tier Hot
// --rehydrate-priority High` starts a rehydration that `az storage blob show`
// reports, and another tier during it fails with BlobBeingRehydrated.
func TestBlobArchiveRehydrationCLI(t *testing.T) {
	t.Parallel()
	env := startAzLoginSimulator(t)
	tagCLILogin(t, env, "sockerless-blob-archive")

	const rg, account, container, blobName = "cli-blob-archive-rg", "cliblobarchive", "archive", "ledger.csv"
	runCLI(t, env.command("group", "create", "-n", rg, "-l", "eastus", "-o", "json"))
	runCLI(t, env.command("storage", "account", "create", "-n", account, "-g", rg,
		"-l", "eastus", "--sku", "Standard_LRS", "-o", "json"))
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
	runCLI(t, env.command("storage", "container", "create", "-n", container, "--connection-string", connection, "-o", "json"))
	dir := t.TempDir()
	src := filepath.Join(dir, "upload")
	require.NoError(t, os.WriteFile(src, []byte("2026,closed"), 0o600))
	runCLI(t, env.command(blobCLI("upload", "-c", container, "-n", blobName, "-f", src)...))

	runCLI(t, env.command(blobCLI("set-tier", "-c", container, "-n", blobName, "--tier", "Archive")...))
	_, stderr, err := runCLIStreamsResult(env.command(blobCLI("download", "-c", container, "-n", blobName, "-f", filepath.Join(dir, "out"))...))
	require.Error(t, err)
	assert.Contains(t, stderr, "BlobArchived")

	runCLI(t, env.command(blobCLI("set-tier", "-c", container, "-n", blobName, "--tier", "Hot", "--rehydrate-priority", "High")...))
	var shown struct {
		Properties struct {
			BlobTier          string `json:"blobTier"`
			RehydrationStatus string `json:"rehydrationStatus"`
		} `json:"properties"`
		RehydratePriority string `json:"rehydratePriority"`
	}
	out := runCLI(t, env.command(blobCLI("show", "-c", container, "-n", blobName)...))
	parseJSON(t, out, &shown)
	assert.Equal(t, "Archive", shown.Properties.BlobTier, out)
	assert.Equal(t, "rehydrate-pending-to-hot", shown.Properties.RehydrationStatus, out)
	assert.Equal(t, "High", shown.RehydratePriority, out)

	_, stderr, err = runCLIStreamsResult(env.command(blobCLI("set-tier", "-c", container, "-n", blobName, "--tier", "Cool")...))
	require.Error(t, err)
	assert.Contains(t, stderr, "BlobBeingRehydrated")
}
