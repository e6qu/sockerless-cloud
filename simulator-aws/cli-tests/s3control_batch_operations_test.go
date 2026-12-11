package aws_cli_test

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// cliS3BatchJobOver lists bucket's object.txt in a manifest and runs a job
// that applies operation to it as roleName, which may perform actions, with a
// completion report of every task under "reports".
func cliS3BatchJobOver(t *testing.T, bucket, roleName, operation string, actions ...string) string {
	t.Helper()
	return cliS3BatchJobOverKey(t, bucket, "object.txt", roleName, operation, actions...)
}

// cliS3BatchJobOverKey is cliS3BatchJobOver for a manifest that lists key.
func cliS3BatchJobOverKey(t *testing.T, bucket, key, roleName, operation string, actions ...string) string {
	t.Helper()
	runCLI(t, awsCLI("iam", "create-role", "--role-name", roleName,
		"--assume-role-policy-document",
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"batchoperations.s3.amazonaws.com"},"Action":"sts:AssumeRole"}]}`))
	allowed, err := json.Marshal(append([]string{"s3:GetObject", "s3:GetObjectVersion", "s3:PutObject"}, actions...))
	require.NoError(t, err)
	runCLI(t, awsCLI("iam", "put-role-policy", "--role-name", roleName, "--policy-name", "batch-operations",
		"--policy-document", `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":`+string(allowed)+`,"Resource":"*"}]}`))
	t.Cleanup(func() {
		_ = awsCLI("iam", "delete-role-policy", "--role-name", roleName, "--policy-name", "batch-operations").Run()
		_ = awsCLI("iam", "delete-role", "--role-name", roleName).Run()
	})
	manifestLocal := filepath.Join(tmpDir, bucket+"-manifest.csv")
	require.NoError(t, os.WriteFile(manifestLocal, []byte(bucket+","+key+"\n"), 0o644))
	var manifestPut struct {
		ETag string `json:"ETag"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("s3api", "put-object", "--bucket", bucket,
		"--key", "manifest.csv", "--body", manifestLocal))), &manifestPut))
	var created struct {
		JobId string `json:"JobId"`
	}
	require.NoError(t, json.Unmarshal([]byte(s3ControlCLI(t, "create-job",
		"--client-request-token", bucket+"-token",
		"--priority", "10",
		"--role-arn", "arn:aws:iam::"+s3ControlCLIAccount+":role/"+roleName,
		"--operation", operation,
		"--report", fmt.Sprintf(`{"Bucket":"arn:aws:s3:::%s","Format":"Report_CSV_20180820","Enabled":true,"Prefix":"reports","ReportScope":"AllTasks"}`, bucket),
		"--no-confirmation-required",
		"--manifest", fmt.Sprintf(
			`{"Spec":{"Format":"S3BatchOperations_CSV_20180820","Fields":["Bucket","Key"]},`+
				`"Location":{"ObjectArn":"arn:aws:s3:::%s/manifest.csv","ETag":%q}}`,
			bucket, manifestPut.ETag))), &created))
	return created.JobId
}

// cliS3BatchReportRow reads the one row of the job's completion report.
func cliS3BatchReportRow(t *testing.T, bucket, jobID string) string {
	t.Helper()
	var listed struct {
		Contents []struct {
			Key string `json:"Key"`
		} `json:"Contents"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("s3api", "list-objects-v2", "--bucket", bucket,
		"--prefix", "reports/job-"+jobID+"/results/"))), &listed))
	require.Len(t, listed.Contents, 1)
	local := filepath.Join(tmpDir, jobID+"-results.csv")
	runCLI(t, awsCLI("s3api", "get-object", "--bucket", bucket, "--key", listed.Contents[0].Key, local))
	results, err := os.ReadFile(local)
	require.NoError(t, err)
	return strings.TrimSpace(string(results))
}

// TestS3ControlCLI_BatchObjectOperations runs Replace access control list,
// Restore, Update object encryption and Compute checksum jobs from the CLI,
// each applying its operation to the object as the job's role.
func TestS3ControlCLI_BatchObjectOperations(t *testing.T) {
	t.Parallel()
	object := func(t *testing.T, bucket, storageClass string) {
		runCLI(t, awsCLI("s3api", "create-bucket", "--bucket", bucket, "--object-ownership", "BucketOwnerPreferred"))
		local := filepath.Join(tmpDir, bucket+"-object")
		require.NoError(t, os.WriteFile(local, []byte("data"), 0o644))
		runCLI(t, awsCLI("s3api", "put-object", "--bucket", bucket, "--key", "object.txt", "--body", local, "--storage-class", storageClass))
	}

	t.Run("acl", func(t *testing.T) {
		t.Parallel()
		bucket := "cli-batch-ops-acl"
		object(t, bucket, "STANDARD")
		runCLI(t, awsCLI("s3api", "delete-public-access-block", "--bucket", bucket))
		jobID := cliS3BatchJobOver(t, bucket, "cli-batch-ops-acl-role",
			`{"S3PutObjectAcl":{"AccessControlPolicy":{"CannedAccessControlList":"authenticated-read"}}}`, "s3:PutObjectAcl")
		job := awaitCLIS3BatchJob(t, jobID, "Complete")
		assert.Equal(t, 1, job.ProgressSummary.NumberOfTasksSucceeded)
		acl := runCLI(t, awsCLI("s3api", "get-object-acl", "--bucket", bucket, "--key", "object.txt"))
		assert.Contains(t, acl, "http://acs.amazonaws.com/groups/global/AuthenticatedUsers")
	})
	t.Run("restore", func(t *testing.T) {
		t.Parallel()
		bucket := "cli-batch-ops-restore"
		object(t, bucket, "DEEP_ARCHIVE")
		jobID := cliS3BatchJobOver(t, bucket, "cli-batch-ops-restore-role",
			`{"S3InitiateRestoreObject":{"ExpirationInDays":2,"GlacierJobTier":"STANDARD"}}`, "s3:RestoreObject")
		job := awaitCLIS3BatchJob(t, jobID, "Complete")
		assert.Equal(t, 1, job.ProgressSummary.NumberOfTasksSucceeded)
		head := runCLI(t, awsCLI("s3api", "head-object", "--bucket", bucket, "--key", "object.txt"))
		assert.Contains(t, head, `ongoing-request=`)
	})
	t.Run("encryption", func(t *testing.T) {
		t.Parallel()
		bucket := "cli-batch-ops-encryption"
		object(t, bucket, "STANDARD")
		var key struct {
			KeyMetadata struct {
				Arn string `json:"Arn"`
			} `json:"KeyMetadata"`
		}
		require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("kms", "create-key", "--description", "batch encryption"))), &key))
		jobID := cliS3BatchJobOver(t, bucket, "cli-batch-ops-encryption-role",
			fmt.Sprintf(`{"S3UpdateObjectEncryption":{"ObjectEncryption":{"SSEKMS":{"KMSKeyArn":%q}}}}`, key.KeyMetadata.Arn),
			"s3:UpdateObjectEncryption", "kms:Decrypt", "kms:GenerateDataKey", "kms:Encrypt", "kms:ReEncrypt*")
		job := awaitCLIS3BatchJob(t, jobID, "Complete")
		assert.Equal(t, 1, job.ProgressSummary.NumberOfTasksSucceeded)
		var head struct {
			ServerSideEncryption string `json:"ServerSideEncryption"`
			SSEKMSKeyId          string `json:"SSEKMSKeyId"`
		}
		require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("s3api", "head-object", "--bucket", bucket, "--key", "object.txt"))), &head))
		assert.Equal(t, "aws:kms", head.ServerSideEncryption)
		assert.Equal(t, key.KeyMetadata.Arn, head.SSEKMSKeyId)

		refused := runCLIExpectError(t, awsCLI("s3api", "update-object-encryption", "--bucket", bucket, "--key", "object.txt",
			"--object-encryption", fmt.Sprintf(`{"SSEKMS":{"KMSKeyArn":%q}}`, strings.Replace(key.KeyMetadata.Arn, ":key/", ":alias/", 1))))
		assert.Contains(t, refused, "InvalidRequest")
	})
	t.Run("compute checksum", func(t *testing.T) {
		t.Parallel()
		bucket := "cli-batch-ops-checksum"
		object(t, bucket, "GLACIER")
		jobID := cliS3BatchJobOver(t, bucket, "cli-batch-ops-checksum-role",
			`{"S3ComputeObjectChecksum":{"ChecksumAlgorithm":"CRC32","ChecksumType":"FULL_OBJECT"}}`)
		job := awaitCLIS3BatchJob(t, jobID, "Complete")
		assert.Equal(t, 1, job.ProgressSummary.NumberOfTasksSucceeded)
		row := cliS3BatchReportRow(t, bucket, jobID)
		digest := base64.StdEncoding.EncodeToString(binary.BigEndian.AppendUint32(nil, crc32.ChecksumIEEE([]byte("data"))))
		assert.True(t, strings.HasPrefix(row, bucket+",object.txt,,succeeded,200,,"), row)
		assert.Contains(t, row, `""checksum_base64"":""`+strings.ReplaceAll(digest, "=", "\\u003d")+`""`)
		assert.Contains(t, row, `""checksumAlgorithm"":""CRC32"",""checksumType"":""FULL_OBJECT""`)
	})
}
