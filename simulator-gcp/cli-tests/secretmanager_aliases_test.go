package gcp_cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSecretManagerVersionAliasesCLI expects gcloud secrets update
// --update-version-aliases to assign an alias, gcloud secrets versions access
// to read the version by it, and a reserved alias to be refused.
func TestSecretManagerVersionAliasesCLI(t *testing.T) {
	t.Parallel()
	secretID := "cli-aliased-secret"
	runCLI(t, gcloudCLI("secrets", "create", secretID, "--replication-policy=automatic", "--format=json"))
	t.Cleanup(func() { _ = gcloudCLI("secrets", "delete", secretID, "--quiet").Run() })
	for i, value := range []string{"first", "second"} {
		payload := filepath.Join(tmpDir, secretID+"-"+string(rune('1'+i)))
		require.NoError(t, os.WriteFile(payload, []byte(value), 0o600))
		runCLI(t, gcloudCLI("secrets", "versions", "add", secretID, "--data-file="+payload, "--format=json"))
	}

	var updated struct {
		VersionAliases map[string]string `json:"versionAliases"`
	}
	parseJSONObject(t, runCLI(t, gcloudCLI("secrets", "update", secretID, "--update-version-aliases=stable=1",
		"--format=json")), &updated)
	assert.Equal(t, map[string]string{"stable": "1"}, updated.VersionAliases)

	got := runCLI(t, gcloudCLI("secrets", "versions", "access", "stable", "--secret="+secretID))
	assert.Equal(t, "first", strings.TrimSpace(got))

	refused, err := gcloudCLI("secrets", "update", secretID, "--update-version-aliases=NEW=2").CombinedOutput()
	require.Error(t, err, "NEW is reserved: %s", refused)
	assert.Contains(t, string(refused), "INVALID_ARGUMENT")
}
