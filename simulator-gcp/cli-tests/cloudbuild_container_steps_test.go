package gcp_cli_test

import (
	"archive/zip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// `gcloud builds submit` of a zip archive on Cloud Storage runs each step of
// the config as a container of its builder image over the build's workspace:
// the first step writes a file the second reads, and the build succeeds only
// if it did.
func TestCloudBuildCLI_SubmitRunsContainerStepsOverAZipSource(t *testing.T) {
	t.Parallel()
	const bucket = "cli-cloudbuild-container-steps"
	runCLI(t, gcloudCLI("storage", "buckets", "create", "gs://"+bucket, "--location=us", "--format=json"))

	dir := t.TempDir()
	archive, err := os.Create(filepath.Join(dir, "source.zip"))
	require.NoError(t, err)
	zw := zip.NewWriter(archive)
	w, err := zw.Create("app/input.txt")
	require.NoError(t, err)
	_, err = w.Write([]byte("from the zip\n"))
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	require.NoError(t, archive.Close())
	runCLI(t, gcloudCLI("storage", "cp", filepath.Join(dir, "source.zip"), "gs://"+bucket+"/source.zip"))

	config := filepath.Join(dir, "cloudbuild.yaml")
	require.NoError(t, os.WriteFile(config, []byte(`steps:
- name: `+cliWorkloadImage+`
  entrypoint: sh
  dir: app
  args: ["-c", "grep -q 'from the zip' input.txt && echo copied > copied.txt"]
- name: `+cliWorkloadImage+`
  entrypoint: sh
  args: ["-c", "test -s /workspace/app/copied.txt"]
`), 0o644))

	var submitted struct {
		ID string `json:"id"`
	}
	parseJSON(t, runCLI(t, gcloudCLI("builds", "submit", "gs://"+bucket+"/source.zip",
		"--config="+config, "--async", "--format=json")), &submitted)
	require.NotEmpty(t, submitted.ID)

	// Cloud Build offers the CLI no wait on a build, so read its status until it is
	// terminal.
	var status string
	require.Eventually(t, func() bool {
		status = buildStatusJSON(t, submitted.ID)
		return status != "QUEUED" && status != "WORKING"
	}, 180*time.Second, time.Second, "the build never finished")
	assert.Equal(t, "SUCCESS", status)
}

// `gcloud builds submit` of a config whose step names a secretEnv the build's
// availableSecrets does not define is refused before the build queues.
func TestCloudBuildCLI_SubmitRefusesAnUndeclaredSecretEnv(t *testing.T) {
	t.Parallel()
	config := filepath.Join(t.TempDir(), "cloudbuild.yaml")
	require.NoError(t, os.WriteFile(config, []byte(`steps:
- name: `+cliWorkloadImage+`
  entrypoint: sh
  args: ["-c", "test -n \"$$DECLARED\""]
  secretEnv: ["DECLARED", "UNDECLARED"]
availableSecrets:
  secretManager:
  - versionName: projects/`+project+`/secrets/cli-declared/versions/latest
    env: DECLARED
`), 0o644))
	out := gcloudCLIFails(t, gcloudCLI("builds", "submit", "--no-source", "--config="+config, "--async"))
	assert.Contains(t, out, "INVALID_ARGUMENT")
	assert.Contains(t, out, "UNDECLARED")
}

// `gcloud builds submit --no-source` runs a config's step graph: two steps
// that wait for the same step meet at a named pipe, which completes only when
// they run at once; a named volume carries a file from the first step to the
// last; a tolerated failure lets the build go on; and the steps read
// --substitutions both expanded into their args and automapped into a
// script's environment.
func TestCloudBuildCLI_SubmitRunsTheStepGraphWithSubstitutions(t *testing.T) {
	t.Parallel()
	config := filepath.Join(t.TempDir(), "cloudbuild.yaml")
	require.NoError(t, os.WriteFile(config, []byte(`steps:
- id: prep
  name: `+cliWorkloadImage+`
  entrypoint: sh
  args: ["-c", "mkfifo /workspace/pipe && echo kept > /cache/v"]
  volumes: [{name: cache, path: /cache}]
- id: reader
  waitFor: [prep]
  name: `+cliWorkloadImage+`
  entrypoint: sh
  args: ["-c", "cat /workspace/pipe > /workspace/got"]
- id: writer
  waitFor: [prep]
  name: `+cliWorkloadImage+`
  entrypoint: sh
  args: ["-c", "echo ${_GREETING} > /workspace/pipe"]
- name: `+cliWorkloadImage+`
  entrypoint: sh
  args: ["-c", "exit 3"]
  allowExitCodes: [3]
- name: `+cliWorkloadImage+`
  script: |
    #!/bin/sh
    grep -qx "$_GREETING" /workspace/got && grep -qx kept /cache/v && test "$PROJECT_ID" = "`+project+`"
  volumes: [{name: cache, path: /cache}]
options:
  automapSubstitutions: true
`), 0o644))

	var submitted struct {
		ID string `json:"id"`
	}
	parseJSON(t, runCLI(t, gcloudCLI("builds", "submit", "--no-source", "--config="+config,
		"--substitutions=_GREETING=together", "--async", "--format=json")), &submitted)
	require.NotEmpty(t, submitted.ID)

	// Cloud Build offers the CLI no wait on a build, so read its status until it is
	// terminal.
	var status string
	require.Eventually(t, func() bool {
		status = buildStatusJSON(t, submitted.ID)
		return status != "QUEUED" && status != "WORKING"
	}, 180*time.Second, time.Second, "the build never finished")
	assert.Equal(t, "SUCCESS", status)

	var described struct {
		Steps []struct {
			Status   string `json:"status"`
			ExitCode int    `json:"exitCode"`
		} `json:"steps"`
	}
	parseJSON(t, runCLI(t, gcloudCLI("builds", "describe", submitted.ID, "--format=json")), &described)
	require.Len(t, described.Steps, 5)
	assert.Equal(t, "FAILURE", described.Steps[3].Status, "the tolerated step still reports its failure")
	assert.Equal(t, 3, described.Steps[3].ExitCode)
	assert.Equal(t, "SUCCESS", described.Steps[4].Status)
}

// `gcloud builds submit` with a substitution no template reads is refused
// before the build queues, unless the config allows substitutions loosely.
func TestCloudBuildCLI_SubmitRefusesAnUnreadSubstitution(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	strict := filepath.Join(dir, "strict.yaml")
	require.NoError(t, os.WriteFile(strict, []byte(`steps:
- name: `+cliWorkloadImage+`
  args: ["true"]
`), 0o644))
	out := gcloudCLIFails(t, gcloudCLI("builds", "submit", "--no-source", "--config="+strict,
		"--substitutions=_UNREAD=x", "--async"))
	assert.Contains(t, out, "INVALID_ARGUMENT")
	assert.Contains(t, out, "_UNREAD")

	loose := filepath.Join(dir, "loose.yaml")
	require.NoError(t, os.WriteFile(loose, []byte(`steps:
- name: `+cliWorkloadImage+`
  args: ["true"]
options:
  substitutionOption: ALLOW_LOOSE
`), 0o644))
	var submitted struct {
		ID string `json:"id"`
	}
	parseJSON(t, runCLI(t, gcloudCLI("builds", "submit", "--no-source", "--config="+loose,
		"--substitutions=_UNREAD=x", "--async", "--format=json")), &submitted)
	require.NotEmpty(t, submitted.ID)
}
