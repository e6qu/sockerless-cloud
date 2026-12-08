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

// TestS3API_SSEC writes an object under a customer-provided key with aws s3api
// once put-bucket-encryption unblocks SSE-C: get-object without the key is
// refused InvalidRequest and with another key AccessDenied, the key opens it,
// copy-object reads it with the copy-source key, and aws s3 cp reads the copy
// with --sse-c.
func TestS3API_SSEC(t *testing.T) {
	t.Parallel()
	bucket := uniquename.New("cli-sse-c")
	runCLI(t, awsCLI("s3api", "create-bucket", "--bucket", bucket))
	runCLI(t, awsCLI("s3api", "put-bucket-encryption", "--bucket", bucket, "--server-side-encryption-configuration",
		`{"Rules":[{"ApplyServerSideEncryptionByDefault":{"SSEAlgorithm":"AES256"},"BlockedEncryptionTypes":{"EncryptionType":["NONE"]}}]}`))
	const key, other = "0123456789abcdef0123456789abcdef", "fedcba9876543210fedcba9876543210"
	dir := t.TempDir()
	body := filepath.Join(dir, "body")
	require.NoError(t, os.WriteFile(body, []byte("secret"), 0o600))

	var put struct {
		SSECustomerAlgorithm string `json:"SSECustomerAlgorithm"`
		SSECustomerKeyMD5    string `json:"SSECustomerKeyMD5"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("s3api", "put-object", "--bucket", bucket, "--key", "sealed", "--body", body,
		"--sse-customer-algorithm", "AES256", "--sse-customer-key", key))), &put))
	assert.Equal(t, "AES256", put.SSECustomerAlgorithm)
	assert.NotEmpty(t, put.SSECustomerKeyMD5)

	out := filepath.Join(dir, "out")
	assert.Contains(t, runCLIExpectError(t, awsCLI("s3api", "get-object", "--bucket", bucket, "--key", "sealed", out)), "InvalidRequest")
	assert.Contains(t, runCLIExpectError(t, awsCLI("s3api", "get-object", "--bucket", bucket, "--key", "sealed",
		"--sse-customer-algorithm", "AES256", "--sse-customer-key", other, out)), "AccessDenied")
	runCLI(t, awsCLI("s3api", "get-object", "--bucket", bucket, "--key", "sealed",
		"--sse-customer-algorithm", "AES256", "--sse-customer-key", key, out))
	read, err := os.ReadFile(out)
	require.NoError(t, err)
	assert.Equal(t, "secret", string(read))

	runCLI(t, awsCLI("s3api", "copy-object", "--bucket", bucket, "--key", "copy", "--copy-source", bucket+"/sealed",
		"--copy-source-sse-customer-algorithm", "AES256", "--copy-source-sse-customer-key", key,
		"--sse-customer-algorithm", "AES256", "--sse-customer-key", other))
	copied := filepath.Join(dir, "copied")
	runCLI(t, awsCLI("s3", "cp", "s3://"+bucket+"/copy", copied, "--sse-c", "AES256", "--sse-c-key", other))
	read, err = os.ReadFile(copied)
	require.NoError(t, err)
	assert.Equal(t, "secret", string(read))
}
