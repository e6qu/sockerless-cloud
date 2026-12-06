package azure_cli_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// `az storage account blob-service-properties update --enable-versioning`
// turns blob versioning on, after which each overwrite keeps a previous
// version that `az storage blob list --include v` enumerates and
// `az storage blob download --version-id` reads, a delete leaves no current
// version, and `az storage blob copy start` from a version promotes it.
func TestBlobVersioningCLI(t *testing.T) {
	t.Parallel()
	env := startAzLoginSimulator(t)
	tagCLILogin(t, env, "sockerless-blob-versioning")

	const rg, account, container, blobName = "cli-blob-versions-rg", "cliblobversions", "versions", "history.txt"
	runCLI(t, env.command("group", "create", "-n", rg, "-l", "eastus", "-o", "json"))
	runCLI(t, env.command("storage", "account", "create", "-n", account, "-g", rg,
		"-l", "eastus", "--sku", "Standard_LRS", "-o", "json"))
	var service struct {
		IsVersioningEnabled bool `json:"isVersioningEnabled"`
	}
	parseJSON(t, runCLI(t, env.command("storage", "account", "blob-service-properties", "update", "-n", account, "-g", rg,
		"--enable-versioning", "true", "-o", "json")), &service)
	require.True(t, service.IsVersioningEnabled)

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
	upload := func(payload string) {
		t.Helper()
		src := filepath.Join(dir, "upload")
		require.NoError(t, os.WriteFile(src, []byte(payload), 0o600))
		runCLI(t, env.command(blobCLI("upload", "-c", container, "-n", blobName, "-f", src, "--overwrite")...))
	}
	download := func(extra ...string) string {
		t.Helper()
		dst := filepath.Join(dir, "download")
		runCLI(t, env.command(blobCLI(append([]string{"download", "-c", container, "-n", blobName, "-f", dst}, extra...)...)...))
		got, err := os.ReadFile(dst)
		require.NoError(t, err)
		return string(got)
	}
	type listed struct {
		Name             string `json:"name"`
		VersionID        string `json:"versionId"`
		IsCurrentVersion *bool  `json:"isCurrentVersion"`
	}
	versions := func() []listed {
		t.Helper()
		var out []listed
		parseJSON(t, runCLI(t, env.command(blobCLI("list", "-c", container, "--include", "v")...)), &out)
		return out
	}

	upload("first")
	upload("second")
	held := versions()
	require.Len(t, held, 2, "the overwrite keeps the first upload as a previous version")
	assert.Nil(t, held[0].IsCurrentVersion)
	require.NotNil(t, held[1].IsCurrentVersion)
	assert.True(t, *held[1].IsCurrentVersion)
	assert.Less(t, held[0].VersionID, held[1].VersionID)
	assert.Equal(t, "first", download("--version-id", held[0].VersionID))
	assert.Equal(t, "second", download())

	runCLI(t, env.command(blobCLI("delete", "-c", container, "-n", blobName)...))
	afterDelete := versions()
	require.Len(t, afterDelete, 2, "the delete keeps the current version as a previous one")
	for _, v := range afterDelete {
		assert.Nil(t, v.IsCurrentVersion, "no version is current after the delete")
	}

	runCLI(t, env.command(blobCLI("copy", "start", "--destination-container", container, "--destination-blob", blobName,
		"--source-uri", env.baseURL+"/"+account+"/"+container+"/"+blobName+"?versionid="+held[0].VersionID)...))
	assert.Equal(t, "first", download(), "copying a previous version over the blob promotes it")
	assert.Len(t, versions(), 3)
}
