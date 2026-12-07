package aws_cli_test

import (
	"encoding/json"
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
