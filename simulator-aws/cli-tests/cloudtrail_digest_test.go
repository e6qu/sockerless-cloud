package aws_cli_test

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCloudTrailCLI_ValidateLogs turns on log file integrity validation,
// stops logging so CloudTrail delivers the chain's final digest, and runs
// `aws cloudtrail validate-logs` over it: the digest's signature and every log
// file's hash check out until a log file is rewritten, and the log files take
// in the StopLogging call.
func TestCloudTrailCLI_ValidateLogs(t *testing.T) {
	t.Parallel()
	const bucket = "cli-ct-digest-bucket"
	const trail = "cli-ct-digest-trail"
	trailARN := "arn:aws:cloudtrail:us-east-1:123456789012:trail/" + trail
	start := time.Now().UTC().Add(-time.Minute).Format(time.RFC3339)

	runCLI(t, awsCLI("s3api", "create-bucket", "--bucket", bucket))
	cliAllowCloudTrail(t, bucket, "", trail)
	runCLI(t, awsCLI("cloudtrail", "create-trail", "--name", trail, "--s3-bucket-name", bucket, "--enable-log-file-validation"))
	t.Cleanup(func() { _ = awsCLI("cloudtrail", "delete-trail", "--name", trail).Run() })
	runCLI(t, awsCLI("cloudtrail", "start-logging", "--name", trail))
	runCLI(t, awsCLI("cloudtrail", "get-trail", "--name", trail))
	runCLI(t, awsCLI("cloudtrail", "stop-logging", "--name", trail))

	got := strings.TrimSpace(runCLI(t, awsCLI("cloudtrail", "get-trail-status", "--name", trail,
		"--query", "LatestDigestDeliveryTime != null", "--output", "text")))
	assert.Equal(t, "True", got)

	out := runCLI(t, awsCLI("cloudtrail", "validate-logs", "--trail-arn", trailARN, "--start-time", start, "--verbose"))
	assert.Contains(t, out, "1/1 digest files valid")
	assert.Regexp(t, `(\d+)/(\d+) log files valid\n`, out)
	assert.NotContains(t, out, "INVALID")

	stopped := false
	keys := strings.Fields(runCLI(t, awsCLI("s3api", "list-objects-v2", "--bucket", bucket,
		"--prefix", "AWSLogs/123456789012/CloudTrail/us-east-1/", "--query", "Contents[].Key", "--output", "text")))
	for _, key := range keys {
		path := filepath.Join(t.TempDir(), "log.json.gz")
		runCLI(t, awsCLI("s3api", "get-object", "--bucket", bucket, "--key", key, path))
		compressed, err := os.ReadFile(path)
		require.NoError(t, err)
		gz, err := gzip.NewReader(bytes.NewReader(compressed))
		require.NoError(t, err)
		var logs struct {
			Records []struct {
				EventName string `json:"eventName"`
			} `json:"Records"`
		}
		require.NoError(t, json.NewDecoder(gz).Decode(&logs))
		for _, record := range logs.Records {
			stopped = stopped || record.EventName == "StopLogging"
		}
	}
	assert.True(t, stopped, "the trail logs the StopLogging call that stops it")

	logKey := strings.TrimSpace(runCLI(t, awsCLI("s3api", "list-objects-v2", "--bucket", bucket,
		"--prefix", "AWSLogs/123456789012/CloudTrail/us-east-1/", "--query", "Contents[0].Key", "--output", "text")))
	var forged bytes.Buffer
	gz := gzip.NewWriter(&forged)
	_, err := gz.Write([]byte(`{"Records":[]}`))
	require.NoError(t, err)
	require.NoError(t, gz.Close())
	path := filepath.Join(t.TempDir(), "forged.json.gz")
	require.NoError(t, os.WriteFile(path, forged.Bytes(), 0o600))
	runCLI(t, awsCLI("s3api", "put-object", "--bucket", bucket, "--key", logKey, "--body", path))

	out = runCLIExpectError(t, awsCLI("cloudtrail", "validate-logs", "--trail-arn", trailARN, "--start-time", start))
	assert.Contains(t, out, "s3://"+bucket+"/"+logKey+"\tINVALID: hash value doesn't match")
	assert.Contains(t, out, "1/1 digest files valid")
}
