package aws_cli_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestS3CLI_ObjectLockEventHold expects a version written with an event hold
// to answer the hold and its duration, to stay undeletable while the hold is
// on, and to keep a fixed retain-until date once put-object-retention
// releases the hold; a bucket default with DefaultEventHold puts the hold on
// a version written without retention of its own.
func TestS3CLI_ObjectLockEventHold(t *testing.T) {
	t.Parallel()
	bucket := "cli-object-lock-event-hold"
	runCLI(t, awsCLI("s3api", "create-bucket", "--bucket", bucket, "--object-lock-enabled-for-bucket"))
	body := filepath.Join(tmpDir, "cli-event-hold-body")
	require.NoError(t, os.WriteFile(body, []byte("held"), 0o644))
	var put struct {
		VersionID string `json:"VersionId"`
	}
	parseJSON(t, runCLI(t, awsCLI("s3api", "put-object", "--bucket", bucket, "--key", "case", "--body", body,
		"--object-lock-mode", "COMPLIANCE", "--object-lock-event-hold", "ON", "--object-lock-event-hold-duration-days", "30")), &put)
	type lockHead struct {
		ObjectLockMode                   string `json:"ObjectLockMode"`
		ObjectLockRetainUntilDate        string `json:"ObjectLockRetainUntilDate"`
		ObjectLockEventHold              string `json:"ObjectLockEventHold"`
		ObjectLockEventHoldDurationDays  int    `json:"ObjectLockEventHoldDurationDays"`
		ObjectLockEventHoldDurationYears int    `json:"ObjectLockEventHoldDurationYears"`
	}
	var head lockHead
	parseJSON(t, runCLI(t, awsCLI("s3api", "head-object", "--bucket", bucket, "--key", "case")), &head)
	assert.Equal(t, "COMPLIANCE", head.ObjectLockMode)
	assert.Equal(t, "ON", head.ObjectLockEventHold)
	assert.Equal(t, 30, head.ObjectLockEventHoldDurationDays)
	assert.NotEmpty(t, head.ObjectLockRetainUntilDate)
	out := runCLIExpectError(t, awsCLI("s3api", "delete-object", "--bucket", bucket, "--key", "case", "--version-id", put.VersionID))
	assert.Contains(t, out, "AccessDenied")

	runCLI(t, awsCLI("s3api", "put-object-retention", "--bucket", bucket, "--key", "case",
		"--retention", `{"Mode":"COMPLIANCE","EventHold":"OFF"}`))
	var retention struct {
		Retention struct {
			EventHold         string `json:"EventHold"`
			RetainUntilDate   string `json:"RetainUntilDate"`
			EventHoldDuration struct {
				Days int `json:"Days"`
			} `json:"EventHoldDuration"`
		} `json:"Retention"`
	}
	parseJSON(t, runCLI(t, awsCLI("s3api", "get-object-retention", "--bucket", bucket, "--key", "case")), &retention)
	assert.Equal(t, "OFF", retention.Retention.EventHold)
	assert.Equal(t, 30, retention.Retention.EventHoldDuration.Days)
	parseJSON(t, runCLI(t, awsCLI("s3api", "head-object", "--bucket", bucket, "--key", "case")), &head)
	assert.Equal(t, retention.Retention.RetainUntilDate, head.ObjectLockRetainUntilDate, "the released hold fixed the date")
	out = runCLIExpectError(t, awsCLI("s3api", "put-object-retention", "--bucket", bucket, "--key", "case",
		"--retention", `{"Mode":"COMPLIANCE","EventHold":"OFF"}`))
	assert.Contains(t, out, "InvalidRequest")

	runCLI(t, awsCLI("s3api", "put-object-lock-configuration", "--bucket", bucket, "--object-lock-configuration",
		`{"ObjectLockEnabled":"Enabled","Rule":{"DefaultRetention":{"Mode":"GOVERNANCE","Days":1,"DefaultEventHold":{"Years":1}}}}`))
	runCLI(t, awsCLI("s3api", "put-object", "--bucket", bucket, "--key", "defaulted", "--body", body))
	head = lockHead{}
	parseJSON(t, runCLI(t, awsCLI("s3api", "head-object", "--bucket", bucket, "--key", "defaulted")), &head)
	assert.Equal(t, "GOVERNANCE", head.ObjectLockMode)
	assert.Equal(t, "ON", head.ObjectLockEventHold)
	assert.Equal(t, 1, head.ObjectLockEventHoldDurationYears)
	out = runCLIExpectError(t, awsCLI("s3api", "put-object", "--bucket", bucket, "--key", "bad", "--body", body,
		"--object-lock-mode", "GOVERNANCE", "--object-lock-event-hold", "ON"))
	assert.Contains(t, out, "InvalidArgument", "an event hold needs a duration")
}
