package aws_cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestS3CLI_ServerSideEncryptionOnUpload writes objects through s3api
// put-object: with no encryption options S3 applies SSE-S3, with
// --server-side-encryption aws:kms it wraps the data key under the named
// AWS KMS key, and SSE-C stays blocked on a bucket that has not unblocked it.
func TestS3CLI_ServerSideEncryptionOnUpload(t *testing.T) {
	t.Parallel()
	bucket := uniquename.New("cli-sse")
	runCLI(t, awsCLI("s3api", "create-bucket", "--bucket", bucket))
	var key struct {
		KeyMetadata struct {
			Arn string `json:"Arn"`
		} `json:"KeyMetadata"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("kms", "create-key", "--description", "s3 sse cli"))), &key))

	type encryption struct {
		ServerSideEncryption string `json:"ServerSideEncryption"`
		SSEKMSKeyID          string `json:"SSEKMSKeyId"`
	}
	var put encryption
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("s3api", "put-object", "--bucket", bucket, "--key", "plain"))), &put))
	assert.Equal(t, encryption{ServerSideEncryption: "AES256"}, put)

	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("s3api", "put-object", "--bucket", bucket, "--key", "sealed",
		"--server-side-encryption", "aws:kms", "--ssekms-key-id", key.KeyMetadata.Arn))), &put))
	assert.Equal(t, encryption{ServerSideEncryption: "aws:kms", SSEKMSKeyID: key.KeyMetadata.Arn}, put)
	var head encryption
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("s3api", "head-object", "--bucket", bucket, "--key", "sealed"))), &head))
	assert.Equal(t, put, head)

	out := runCLIExpectError(t, awsCLI("s3api", "put-object", "--bucket", bucket, "--key", "sse-c",
		"--sse-customer-algorithm", "AES256", "--sse-customer-key", "0123456789abcdef0123456789abcdef"))
	assert.Contains(t, out, "AccessDenied")
}

// TestS3CLI_SSEKMSReadsDecryptAsTheCaller reads an SSE-KMS object through
// s3api upload-part-copy and select-object-content: a user holding Amazon S3
// permissions but not kms:Decrypt on the key is refused AccessDenied, and
// the bucket owner reads it.
func TestS3CLI_SSEKMSReadsDecryptAsTheCaller(t *testing.T) {
	t.Parallel()
	bucket := uniquename.New("cli-sse-reads")
	user := uniquename.New("cli-sse-reader")
	runCLI(t, awsCLI("s3api", "create-bucket", "--bucket", bucket))
	var key struct {
		KeyMetadata struct {
			Arn string `json:"Arn"`
		} `json:"KeyMetadata"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("kms", "create-key", "--description", "s3 sse reads cli"))), &key))
	body := filepath.Join(t.TempDir(), "rows.csv")
	require.NoError(t, os.WriteFile(body, []byte("a,b\n"), 0o600))
	runCLI(t, awsCLI("s3api", "put-object", "--bucket", bucket, "--key", "sealed", "--body", body,
		"--server-side-encryption", "aws:kms", "--ssekms-key-id", key.KeyMetadata.Arn))

	runCLI(t, awsCLI("iam", "create-user", "--user-name", user))
	runCLI(t, awsCLI("iam", "put-user-policy", "--user-name", user, "--policy-name", "s3-only", "--policy-document",
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":["s3:PutObject","s3:GetObject"],"Resource":"arn:aws:s3:::`+bucket+`/*"}]}`))
	var access struct {
		AccessKey struct {
			AccessKeyId     string `json:"AccessKeyId"`
			SecretAccessKey string `json:"SecretAccessKey"`
		} `json:"AccessKey"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("iam", "create-access-key", "--user-name", user))), &access))
	refusedToUser := func(args ...string) string {
		cmd := awsCLI(args...)
		cmd.Env = withCreds(cmd.Env, access.AccessKey.AccessKeyId, access.AccessKey.SecretAccessKey)
		return runCLIExpectError(t, cmd)
	}

	var upload struct {
		UploadID string `json:"UploadId"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("s3api", "create-multipart-upload", "--bucket", bucket, "--key", "assembled"))), &upload))
	t.Cleanup(func() {
		_ = awsCLI("s3api", "abort-multipart-upload", "--bucket", bucket, "--key", "assembled", "--upload-id", upload.UploadID).Run()
	})
	partCopy := []string{"s3api", "upload-part-copy", "--bucket", bucket, "--key", "assembled", "--upload-id", upload.UploadID,
		"--part-number", "1", "--copy-source", bucket + "/sealed"}
	assert.Contains(t, refusedToUser(partCopy...), "AccessDenied")
	runCLI(t, awsCLI(partCopy...))

	out := filepath.Join(t.TempDir(), "selected.csv")
	selectArgs := []string{"s3api", "select-object-content", "--bucket", bucket, "--key", "sealed",
		"--expression", "SELECT * FROM S3Object", "--expression-type", "SQL",
		"--input-serialization", `{"CSV":{}}`, "--output-serialization", `{"CSV":{}}`, out}
	assert.Contains(t, refusedToUser(selectArgs...), "AccessDenied")
	runCLI(t, awsCLI(selectArgs...))
	selected, err := os.ReadFile(out)
	require.NoError(t, err)
	assert.Equal(t, "a,b\n", string(selected))
}
