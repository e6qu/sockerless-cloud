package gcp_cli_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestKMSCLIImportOnlyKey(t *testing.T) {
	t.Parallel()
	const ring = "cli-kms-import-only-ring"
	const key = "cli-import-only"
	runCLI(t, gcloudCLI("kms", "keyrings", "create", ring, "--location=global"))

	out := gcloudCLIFails(t, gcloudCLI("kms", "keys", "create", "cli-import-only-generated", "--keyring="+ring,
		"--location=global", "--purpose=encryption", "--import-only"))
	require.Contains(t, out, "INVALID_ARGUMENT")

	runCLI(t, gcloudCLI("kms", "keys", "create", key, "--keyring="+ring, "--location=global",
		"--purpose=encryption", "--import-only", "--skip-initial-version-creation"))
	out = runCLI(t, gcloudCLI("kms", "keys", "describe", key, "--keyring="+ring, "--location=global",
		"--format=value(importOnly)"))
	require.Equal(t, "True", strings.TrimSpace(out))

	out = gcloudCLIFails(t, gcloudCLI("kms", "keys", "versions", "create", "--key="+key, "--keyring="+ring,
		"--location=global"))
	require.Contains(t, out, "FAILED_PRECONDITION")
}

func TestKMSCLIAutomaticRotation(t *testing.T) {
	t.Parallel()
	const ring = "cli-kms-rotation-ring"
	const key = "cli-rotating"
	runCLI(t, gcloudCLI("kms", "keyrings", "create", ring, "--location=global"))

	next := time.Now().UTC().Add(2 * time.Second).Truncate(time.Second)
	out := gcloudCLIFails(t, gcloudCLI("kms", "keys", "create", "cli-rotating-signer", "--keyring="+ring,
		"--location=global", "--purpose=asymmetric-signing", "--default-algorithm=ec-sign-p256-sha256",
		"--next-rotation-time="+next.Format(time.RFC3339)))
	require.Contains(t, out, "INVALID_ARGUMENT")

	runCLI(t, gcloudCLI("kms", "keys", "create", key, "--keyring="+ring, "--location=global",
		"--purpose=encryption", "--rotation-period=1d", "--next-rotation-time="+next.Format(time.RFC3339)))

	// gcloud offers no wait on an automatic rotation, so poll the key's primary.
	keyName := "projects/" + project + "/locations/global/keyRings/" + ring + "/cryptoKeys/" + key
	deadline := time.Now().Add(60 * time.Second)
	for {
		out := runCLI(t, gcloudCLI("kms", "keys", "describe", key, "--keyring="+ring, "--location=global",
			"--format=value(primary.name)"))
		if strings.TrimSpace(out) == keyName+"/cryptoKeyVersions/2" {
			break
		}
		require.False(t, time.Now().After(deadline), "the key never rotated: primary %s", out)
	}
	out = runCLI(t, gcloudCLI("kms", "keys", "describe", key, "--keyring="+ring, "--location=global",
		"--format=value(nextRotationTime)"))
	advanced, err := time.Parse(time.RFC3339, strings.TrimSpace(out))
	require.NoError(t, err, "gcloud printed %q", out)
	require.True(t, advanced.Equal(next.Add(24*time.Hour)), "nextRotationTime advances by the period: %s", out)
}
