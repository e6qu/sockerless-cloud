package aws_cli_test

import (
	"encoding/json"
	"testing"

	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestKMSCLI_PolicyLockoutSafetyCheck: create-key and put-key-policy refuse a
// key policy that leaves the caller unable to manage the key, unless the
// command passes --bypass-policy-lockout-safety-check.
func TestKMSCLI_PolicyLockoutSafetyCheck(t *testing.T) {
	t.Parallel()
	lockout := `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"AWS":"arn:aws:iam::111122223333:root"},"Action":"kms:*","Resource":"*"}]}`
	out := runCLIExpectError(t, awsCLI("kms", "create-key", "--policy", lockout))
	assert.Contains(t, out, "MalformedPolicyDocumentException")
	runCLI(t, awsCLI("kms", "create-key", "--policy", lockout, "--bypass-policy-lockout-safety-check"))

	var created struct {
		KeyMetadata struct {
			KeyId string `json:"KeyId"`
		} `json:"KeyMetadata"`
	}
	parseJSON(t, runCLI(t, awsCLI("kms", "create-key", "--description", "cli lockout")), &created)
	out = runCLIExpectError(t, awsCLI("kms", "put-key-policy", "--key-id", created.KeyMetadata.KeyId,
		"--policy-name", "default", "--policy", lockout))
	assert.Contains(t, out, "MalformedPolicyDocumentException")
}

// TestKMSCLI_AWSManagedKeyIsUsedThroughItsService: aws/s3 encrypts an object
// put through Amazon S3, carries a key policy scoped by kms:ViaService, and
// refuses direct encryption.
func TestKMSCLI_AWSManagedKeyIsUsedThroughItsService(t *testing.T) {
	t.Parallel()
	bucket := uniquename.New("cli-managed-key")
	runCLI(t, awsCLI("s3api", "create-bucket", "--bucket", bucket))
	runCLI(t, awsCLI("s3api", "put-object", "--bucket", bucket, "--key", "k", "--server-side-encryption", "aws:kms"))

	var policy struct {
		Policy string `json:"Policy"`
	}
	parseJSON(t, runCLI(t, awsCLI("kms", "get-key-policy", "--key-id", "alias/aws/s3", "--policy-name", "default")), &policy)
	var doc struct {
		Statement []struct {
			Condition map[string]map[string]string
		}
	}
	require.NoError(t, json.Unmarshal([]byte(policy.Policy), &doc))
	require.NotEmpty(t, doc.Statement)
	assert.Equal(t, "s3.us-east-1.amazonaws.com", doc.Statement[0].Condition["StringEquals"]["kms:ViaService"])

	out := runCLIExpectError(t, awsCLI("kms", "encrypt", "--key-id", "alias/aws/s3", "--plaintext", "ZGlyZWN0"))
	assert.Contains(t, out, "AccessDeniedException")
}
