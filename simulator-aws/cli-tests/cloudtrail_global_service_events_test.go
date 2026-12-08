package aws_cli_test

import (
	"compress/gzip"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// cliCloudTrailEventSources downloads every log file a trail delivered to
// bucket and returns how many records each event source has.
func cliCloudTrailEventSources(t *testing.T, bucket string) map[string]int {
	t.Helper()
	dir := t.TempDir()
	runCLI(t, awsCLI("s3", "cp", "s3://"+bucket+"/AWSLogs/", dir, "--recursive"))
	sources := map[string]int{}
	require.NoError(t, filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		file, err := os.Open(path)
		if err != nil {
			return err
		}
		defer file.Close()
		unzipped, err := gzip.NewReader(file)
		if err != nil {
			return err
		}
		var log struct {
			Records []struct {
				EventSource string `json:"eventSource"`
			} `json:"Records"`
		}
		if err := json.NewDecoder(unzipped).Decode(&log); err != nil {
			return err
		}
		for _, record := range log.Records {
			sources[record.EventSource]++
		}
		return nil
	}))
	return sources
}

// TestCloudTrailCLI_GlobalServiceEvents logs AWS Identity and Access
// Management, a global service, only to the trail that includes global
// service events; --no-include-global-service-events leaves a trail the
// regional events alone and cannot go with --is-multi-region-trail.
func TestCloudTrailCLI_GlobalServiceEvents(t *testing.T) {
	t.Parallel()
	start := func(flags ...string) (trail, bucket string) {
		trail, bucket = uniquename.New("cli-ct-global-trail"), uniquename.New("cli-ct-global-bucket")
		runCLI(t, awsCLI("s3api", "create-bucket", "--bucket", bucket))
		cliAllowCloudTrail(t, bucket, "", trail)
		runCLI(t, awsCLI(append([]string{"cloudtrail", "create-trail", "--name", trail, "--s3-bucket-name", bucket}, flags...)...))
		t.Cleanup(func() { _ = awsCLI("cloudtrail", "delete-trail", "--name", trail).Run() })
		runCLI(t, awsCLI("cloudtrail", "start-logging", "--name", trail))
		t.Cleanup(func() { _ = awsCLI("cloudtrail", "stop-logging", "--name", trail).Run() })
		return trail, bucket
	}
	_, included := start()
	excludedTrail, excluded := start("--no-include-global-service-events")
	assert.Contains(t, runCLIExpectError(t, awsCLI("cloudtrail", "update-trail", "--name", excludedTrail, "--is-multi-region-trail")),
		"InvalidParameterCombinationException")

	user := uniquename.New("cli-ct-global-user")
	runCLI(t, awsCLI("iam", "create-user", "--user-name", user))
	t.Cleanup(func() { _ = awsCLI("iam", "delete-user", "--user-name", user).Run() })
	runCLI(t, awsCLI("cloudtrail", "get-trail-status", "--name", excludedTrail))

	assert.Positive(t, cliCloudTrailEventSources(t, included)["iam.amazonaws.com"])
	sources := cliCloudTrailEventSources(t, excluded)
	assert.Positive(t, sources["cloudtrail.amazonaws.com"], "the trail logs the regional call made after the global one")
	assert.Zero(t, sources["iam.amazonaws.com"], "the trail excludes global service events")
}
