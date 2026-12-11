package aws_cli_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestS3API_ReplicationMetrics replicates a version under a rule with S3
// Replication metrics on, then reads the rule's metrics with aws cloudwatch
// get-metric-statistics: one operation, which did not fail, and the bytes it
// carried while it was pending.
func TestS3API_ReplicationMetrics(t *testing.T) {
	t.Parallel()
	from := time.Now().UTC().Truncate(time.Minute)
	source, dest := uniquename.New("cli-repl-metrics-src"), uniquename.New("cli-repl-metrics-dst")
	for _, bucket := range []string{source, dest} {
		runCLI(t, awsCLI("s3api", "create-bucket", "--bucket", bucket))
		runCLI(t, awsCLI("s3api", "put-bucket-versioning", "--bucket", bucket, "--versioning-configuration", "Status=Enabled"))
	}
	role := uniquename.New("cli-repl-metrics-role")
	roleARN := strings.TrimSpace(runCLI(t, awsCLI("iam", "create-role", "--role-name", role, "--assume-role-policy-document",
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"s3.amazonaws.com"},"Action":"sts:AssumeRole"}]}`,
		"--query", "Role.Arn", "--output", "text")))
	runCLI(t, awsCLI("iam", "put-role-policy", "--role-name", role, "--policy-name", "replication", "--policy-document",
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":["s3:GetObjectVersionForReplication","s3:GetObjectVersionAcl",`+
			`"s3:GetObjectVersionTagging","s3:ReplicateObject","s3:ReplicateTags"],"Resource":"*"}]}`))
	t.Cleanup(func() {
		runCLIIgnore(awsCLI("iam", "delete-role-policy", "--role-name", role, "--policy-name", "replication"))
		runCLIIgnore(awsCLI("iam", "delete-role", "--role-name", role))
	})
	runCLI(t, awsCLI("s3api", "put-bucket-replication", "--bucket", source, "--replication-configuration",
		`{"Role":"`+roleARN+`","Rules":[{"ID":"metered","Priority":1,"Status":"Enabled","Filter":{"Prefix":""},`+
			`"DeleteMarkerReplication":{"Status":"Disabled"},"Destination":{"Bucket":"arn:aws:s3:::`+dest+`",`+
			`"Metrics":{"Status":"Enabled","EventThreshold":{"Minutes":15}}}}]}`))

	local := writeJSONFile(t, source+".json", `{"a":1}`)
	runCLI(t, awsCLI("s3api", "put-object", "--bucket", source, "--key", "metered.json", "--body", local))
	require.Eventually(t, func() bool {
		return strings.TrimSpace(runCLI(t, awsCLI("s3api", "head-object", "--bucket", source, "--key", "metered.json",
			"--query", "ReplicationStatus", "--output", "text"))) == "COMPLETED"
	}, 30*time.Second, 200*time.Millisecond, "the version never replicated")
	to := time.Now().UTC().Truncate(time.Minute).Add(time.Minute)

	metric := func(name string) (maximum, sum, samples float64) {
		var out struct {
			Datapoints []struct {
				Maximum, Sum, SampleCount float64
			} `json:"Datapoints"`
		}
		require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("cloudwatch", "get-metric-statistics", "--namespace", "AWS/S3",
			"--metric-name", name, "--dimensions", "Name=SourceBucket,Value="+source, "Name=DestinationBucket,Value="+dest,
			"Name=RuleId,Value=metered", "--start-time", from.Format(time.RFC3339), "--end-time", to.Format(time.RFC3339),
			"--period", "60", "--statistics", "Maximum", "Sum", "SampleCount"))), &out))
		require.NotEmpty(t, out.Datapoints, "S3 publishes %s", name)
		for _, point := range out.Datapoints {
			maximum = max(maximum, point.Maximum)
			sum += point.Sum
			samples += point.SampleCount
		}
		return maximum, sum, samples
	}
	pending, _, _ := metric("OperationsPendingReplication")
	assert.Equal(t, 1.0, pending)
	bytes, _, _ := metric("BytesPendingReplication")
	assert.Equal(t, 7.0, bytes)
	_, failed, operations := metric("OperationsFailedReplication")
	assert.Equal(t, 0.0, failed)
	assert.Equal(t, 1.0, operations)
}
