package s3_encryption_test

import (
	"encoding/json"
	"testing"

	"github.com/e6qu/sockerless-cloud/simulator-aws/terraform-tests/internal/tfsim"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// terraform-provider-aws sets a bucket's default encryption to SSE-KMS under
// a customer managed key with an S3 Bucket Key, then writes one object that
// takes the default and one that asks for SSE-S3; aws_s3_object reads each
// object's encryption back through HeadObject. An Amazon Data Firehose stream
// names the same key in its S3 destination's EncryptionConfiguration, which
// DescribeDeliveryStream reads back.
func TestS3EncryptionTerraform(t *testing.T) {
	env := tfsim.Start(t, ".")
	env.Terraform(t, "init")
	env.Terraform(t, "apply", "-auto-approve")
	var raw map[string]struct {
		Value string `json:"value"`
	}
	require.NoError(t, json.Unmarshal(env.Terraform(t, "output", "-json"), &raw))
	assert.Equal(t, "aws:kms", raw["by_default_encryption"].Value)
	assert.Equal(t, raw["key_arn"].Value, raw["by_default_kms_key_id"].Value)
	assert.Equal(t, "true", raw["by_default_bucket_key_enabled"].Value)
	assert.Equal(t, "AES256", raw["sse_s3_encryption"].Value)
	assert.Equal(t, "AWS", raw["aws_s3_key_manager"].Value)
	assert.Equal(t, raw["aws_s3_key_arn"].Value, raw["managed_key_kms_key_id"].Value)
	assert.Equal(t, raw["key_arn"].Value, raw["firehose_kms_key_arn"].Value)

	// -detailed-exitcode exits 2 on a diff: the encryption reads back as it
	// was written.
	env.Terraform(t, "plan", "-detailed-exitcode")
	env.Terraform(t, "destroy", "-auto-approve")
}
