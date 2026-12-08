package aws_cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type cliHeadObject struct {
	VersionId         string `json:"VersionId"`
	ReplicationStatus string `json:"ReplicationStatus"`
	StorageClass      string `json:"StorageClass"`
}

func cliHead(t *testing.T, bucket, key string) cliHeadObject {
	t.Helper()
	var head cliHeadObject
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("s3api", "head-object", "--bucket", bucket, "--key", key))), &head))
	return head
}

// TestS3API_Replication configures replication from the CLI: a new object
// replicates to the destination under its own version id as the replication
// role, and an S3ReplicateObject job replicates one written before the
// configuration.
func TestS3API_Replication(t *testing.T) {
	t.Parallel()
	source, dest := "cli-replication-source", "cli-replication-dest"
	for _, bucket := range []string{source, dest} {
		runCLI(t, awsCLI("s3api", "create-bucket", "--bucket", bucket))
		runCLI(t, awsCLI("s3api", "put-bucket-versioning", "--bucket", bucket, "--versioning-configuration", "Status=Enabled"))
	}
	local := filepath.Join(tmpDir, "replication-object")
	require.NoError(t, os.WriteFile(local, []byte("data"), 0o644))
	runCLI(t, awsCLI("s3api", "put-object", "--bucket", source, "--key", "object-before.txt", "--body", local))

	role := "cli-replication-role"
	runCLI(t, awsCLI("iam", "create-role", "--role-name", role, "--assume-role-policy-document",
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"s3.amazonaws.com"},"Action":"sts:AssumeRole"}]}`))
	runCLI(t, awsCLI("iam", "put-role-policy", "--role-name", role, "--policy-name", "replication", "--policy-document",
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":["s3:GetObjectVersionForReplication","s3:GetObjectVersionAcl",`+
			`"s3:GetObjectVersionTagging","s3:ReplicateObject","s3:ReplicateDelete"],"Resource":"*"}]}`))
	t.Cleanup(func() {
		_ = awsCLI("iam", "delete-role-policy", "--role-name", role, "--policy-name", "replication").Run()
		_ = awsCLI("iam", "delete-role", "--role-name", role).Run()
	})
	runCLI(t, awsCLI("s3api", "put-bucket-replication", "--bucket", source, "--replication-configuration",
		`{"Role":"arn:aws:iam::`+s3ControlCLIAccount+`:role/`+role+`","Rules":[{"ID":"objects","Priority":1,"Status":"Enabled",`+
			`"Filter":{"Prefix":"object"},"DeleteMarkerReplication":{"Status":"Enabled"},`+
			`"Destination":{"Bucket":"arn:aws:s3:::`+dest+`","StorageClass":"STANDARD_IA"}}]}`))

	var put struct {
		VersionId string `json:"VersionId"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("s3api", "put-object", "--bucket", source, "--key", "object-after.txt", "--body", local))), &put))
	var status string
	require.Eventually(t, func() bool {
		status = cliHead(t, source, "object-after.txt").ReplicationStatus
		return status != "PENDING"
	}, 30*time.Second, 100*time.Millisecond)
	assert.Equal(t, "COMPLETED", status)
	replica := cliHead(t, dest, "object-after.txt")
	assert.Equal(t, put.VersionId, replica.VersionId)
	assert.Equal(t, "REPLICA", replica.ReplicationStatus)
	assert.Equal(t, "STANDARD_IA", replica.StorageClass)
	assert.Empty(t, cliHead(t, source, "object-before.txt").ReplicationStatus)

	jobID := cliS3BatchJobOverKey(t, source, "object-before.txt", "cli-replication-batch-role", `{"S3ReplicateObject":{}}`, "s3:InitiateReplication")
	job := awaitCLIS3BatchJob(t, jobID, "Complete")
	assert.Equal(t, 1, job.ProgressSummary.NumberOfTasksSucceeded)
	assert.Equal(t, "COMPLETED", cliHead(t, source, "object-before.txt").ReplicationStatus)
	assert.Equal(t, "REPLICA", cliHead(t, dest, "object-before.txt").ReplicationStatus)
	assert.True(t, strings.HasPrefix(cliS3BatchReportRow(t, source, jobID), source+",object-before.txt,,succeeded,200,"))
}
