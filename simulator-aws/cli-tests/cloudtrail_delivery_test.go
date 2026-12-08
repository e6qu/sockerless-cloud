package aws_cli_test

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCloudTrailCLI_TrailDeliversThroughBucketAndKeyPolicy creates a trail
// whose bucket and KMS key policies decide whether CloudTrail may deliver to
// them, then reads back the trail's settings and a delivered log file.
func TestCloudTrailCLI_TrailDeliversThroughBucketAndKeyPolicy(t *testing.T) {
	t.Parallel()
	const bucket = "cli-ct-delivery-bucket"
	const trail = "cli-ct-delivery-trail"
	trailARN := "arn:aws:cloudtrail:us-east-1:123456789012:trail/" + trail

	refused := runCLIExpectError(t, awsCLI("cloudtrail", "create-trail", "--name", trail, "--s3-bucket-name", bucket))
	assert.Contains(t, refused, "S3BucketDoesNotExistException")
	runCLI(t, awsCLI("s3api", "create-bucket", "--bucket", bucket))
	refused = runCLIExpectError(t, awsCLI("cloudtrail", "create-trail", "--name", trail, "--s3-bucket-name", bucket))
	assert.Contains(t, refused, "InsufficientS3BucketPolicyException")
	cliAllowCloudTrail(t, bucket, "", trail)

	var key struct {
		KeyMetadata struct {
			KeyId string `json:"KeyId"`
			Arn   string `json:"Arn"`
		} `json:"KeyMetadata"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("kms", "create-key", "--description", "cloudtrail logs"))), &key))
	refused = runCLIExpectError(t, awsCLI("cloudtrail", "create-trail", "--name", trail, "--s3-bucket-name", bucket,
		"--kms-key-id", key.KeyMetadata.KeyId))
	assert.Contains(t, refused, "InsufficientEncryptionPolicyException")

	keyPolicy, err := json.Marshal(map[string]any{
		"Version": "2012-10-17",
		"Statement": []map[string]any{{
			"Sid":       "Enable IAM User Permissions",
			"Effect":    "Allow",
			"Principal": map[string]string{"AWS": "arn:aws:iam::123456789012:root"},
			"Action":    "kms:*",
			"Resource":  "*",
		}, {
			"Sid":       "AllowCloudTrailEncryptLogs",
			"Effect":    "Allow",
			"Principal": map[string]string{"Service": "cloudtrail.amazonaws.com"},
			"Action":    "kms:GenerateDataKey*",
			"Resource":  "*",
			"Condition": map[string]any{
				"StringEquals": map[string]string{"aws:SourceArn": trailARN},
				"StringLike":   map[string]string{"kms:EncryptionContext:aws:cloudtrail:arn": "arn:aws:cloudtrail:*:123456789012:trail/*"},
			},
		}},
	})
	require.NoError(t, err)
	runCLI(t, awsCLI("kms", "put-key-policy", "--key-id", key.KeyMetadata.KeyId, "--policy-name", "default", "--policy", string(keyPolicy)))

	var created struct {
		TrailARN                   string `json:"TrailARN"`
		KmsKeyId                   string `json:"KmsKeyId"`
		LogFileValidationEnabled   bool   `json:"LogFileValidationEnabled"`
		IncludeGlobalServiceEvents bool   `json:"IncludeGlobalServiceEvents"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("cloudtrail", "create-trail", "--name", trail,
		"--s3-bucket-name", bucket, "--kms-key-id", key.KeyMetadata.KeyId, "--enable-log-file-validation"))), &created))
	t.Cleanup(func() { _ = awsCLI("cloudtrail", "delete-trail", "--name", trail).Run() })
	assert.Equal(t, trailARN, created.TrailARN)
	assert.Equal(t, key.KeyMetadata.Arn, created.KmsKeyId)
	assert.True(t, created.LogFileValidationEnabled)
	assert.True(t, created.IncludeGlobalServiceEvents)

	got := strings.TrimSpace(runCLI(t, awsCLI("cloudtrail", "get-trail", "--name", trail,
		"--query", "Trail.KmsKeyId", "--output", "text")))
	assert.Equal(t, key.KeyMetadata.Arn, got)

	runCLI(t, awsCLI("cloudtrail", "start-logging", "--name", trail))
	t.Cleanup(func() { _ = awsCLI("cloudtrail", "stop-logging", "--name", trail).Run() })
	runCLI(t, awsCLI("kms", "tag-resource", "--key-id", key.KeyMetadata.KeyId, "--tags", "TagKey=trail,TagValue="+trail))

	logKey := strings.TrimSpace(runCLI(t, awsCLI("s3api", "list-objects-v2", "--bucket", bucket,
		"--prefix", "AWSLogs/123456789012/CloudTrail/us-east-1/", "--query", "Contents[0].Key", "--output", "text")))
	assert.Regexp(t, regexp.MustCompile(
		`^AWSLogs/123456789012/CloudTrail/us-east-1/\d{4}/\d{2}/\d{2}/123456789012_CloudTrail_us-east-1_\d{8}T\d{4}Z_[A-Za-z0-9]{16}\.json\.gz$`), logKey)

	var head struct {
		ServerSideEncryption string `json:"ServerSideEncryption"`
		SSEKMSKeyId          string `json:"SSEKMSKeyId"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("s3api", "head-object", "--bucket", bucket, "--key", logKey))), &head))
	assert.Equal(t, "aws:kms", head.ServerSideEncryption)
	assert.Equal(t, key.KeyMetadata.Arn, head.SSEKMSKeyId)
}
