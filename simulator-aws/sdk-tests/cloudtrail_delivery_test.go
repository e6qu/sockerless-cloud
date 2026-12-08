package aws_sdk_test

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudtrail"
	"github.com/aws/aws-sdk-go-v2/service/kms"
	kmstypes "github.com/aws/aws-sdk-go-v2/service/kms/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func requireCloudTrailError(t *testing.T, err error, code string) {
	t.Helper()
	var apiErr smithy.APIError
	require.True(t, errors.As(err, &apiErr), "want %s, got %v", code, err)
	assert.Equal(t, code, apiErr.ErrorCode())
}

// TestCloudTrail_TrailDeliversThroughBucketAndKeyPolicySDK creates a trail
// whose bucket and KMS key policies decide whether CloudTrail may deliver to
// them, then reads back the trail's settings and a delivered log file.
func TestCloudTrail_TrailDeliversThroughBucketAndKeyPolicySDK(t *testing.T) {
	t.Parallel()
	ct := cloudTrailClient()
	s3c := s3Client()
	const bucket = "ct-delivery-bucket"
	const trail = "ct-delivery-trail"
	trailARN := "arn:aws:cloudtrail:us-east-1:123456789012:trail/" + trail

	_, err := ct.CreateTrail(ctx, &cloudtrail.CreateTrailInput{Name: aws.String(trail), S3BucketName: aws.String(bucket)})
	requireCloudTrailError(t, err, "S3BucketDoesNotExistException")

	_, err = s3c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket)})
	require.NoError(t, err)
	_, err = ct.CreateTrail(ctx, &cloudtrail.CreateTrailInput{Name: aws.String(trail), S3BucketName: aws.String(bucket)})
	requireCloudTrailError(t, err, "InsufficientS3BucketPolicyException")

	allowCloudTrail(t, bucket, "", trail)
	key, err := kmsClient().CreateKey(ctx, &kms.CreateKeyInput{Description: aws.String("cloudtrail logs")})
	require.NoError(t, err)
	keyARN := aws.ToString(key.KeyMetadata.Arn)
	_, err = ct.CreateTrail(ctx, &cloudtrail.CreateTrailInput{
		Name: aws.String(trail), S3BucketName: aws.String(bucket), KmsKeyId: aws.String(aws.ToString(key.KeyMetadata.KeyId)),
	})
	requireCloudTrailError(t, err, "InsufficientEncryptionPolicyException")

	_, err = ct.CreateTrail(ctx, &cloudtrail.CreateTrailInput{
		Name: aws.String(trail), S3BucketName: aws.String(bucket), KmsKeyId: aws.String("alias/ct-delivery-missing"),
	})
	requireCloudTrailError(t, err, "KmsKeyNotFoundException")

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
	_, err = kmsClient().PutKeyPolicy(ctx, &kms.PutKeyPolicyInput{
		KeyId: key.KeyMetadata.KeyId, PolicyName: aws.String("default"), Policy: aws.String(string(keyPolicy)),
	})
	require.NoError(t, err)

	created, err := ct.CreateTrail(ctx, &cloudtrail.CreateTrailInput{
		Name:                    aws.String(trail),
		S3BucketName:            aws.String(bucket),
		KmsKeyId:                key.KeyMetadata.KeyId,
		EnableLogFileValidation: aws.Bool(true),
		IsMultiRegionTrail:      aws.Bool(true),
	})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = ct.DeleteTrail(ctx, &cloudtrail.DeleteTrailInput{Name: aws.String(trail)}) })
	assert.Equal(t, trailARN, aws.ToString(created.TrailARN))
	assert.Equal(t, keyARN, aws.ToString(created.KmsKeyId))
	assert.True(t, aws.ToBool(created.LogFileValidationEnabled))
	assert.True(t, aws.ToBool(created.IsMultiRegionTrail))
	assert.True(t, aws.ToBool(created.IncludeGlobalServiceEvents))

	got, err := ct.GetTrail(ctx, &cloudtrail.GetTrailInput{Name: aws.String(trail)})
	require.NoError(t, err)
	assert.Equal(t, keyARN, aws.ToString(got.Trail.KmsKeyId))
	assert.True(t, aws.ToBool(got.Trail.LogFileValidationEnabled))
	assert.True(t, aws.ToBool(got.Trail.IsMultiRegionTrail))
	assert.True(t, aws.ToBool(got.Trail.IncludeGlobalServiceEvents))
	assert.False(t, aws.ToBool(got.Trail.IsOrganizationTrail))

	_, err = ct.StartLogging(ctx, &cloudtrail.StartLoggingInput{Name: aws.String(trail)})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = ct.StopLogging(ctx, &cloudtrail.StopLoggingInput{Name: aws.String(trail)}) })
	_, err = kmsClient().TagResource(ctx, &kms.TagResourceInput{
		KeyId: key.KeyMetadata.KeyId,
		Tags:  []kmstypes.Tag{{TagKey: aws.String("trail"), TagValue: aws.String(trail)}},
	})
	require.NoError(t, err)

	status, err := ct.GetTrailStatus(ctx, &cloudtrail.GetTrailStatusInput{Name: aws.String(trail)})
	require.NoError(t, err)
	assert.Empty(t, aws.ToString(status.LatestDeliveryError))
	require.NotNil(t, status.LatestDeliveryTime)

	listed, err := s3c.ListObjectsV2(ctx, &s3.ListObjectsV2Input{
		Bucket: aws.String(bucket), Prefix: aws.String("AWSLogs/123456789012/CloudTrail/us-east-1/"),
	})
	require.NoError(t, err)
	require.NotEmpty(t, listed.Contents)
	logKey := aws.ToString(listed.Contents[0].Key)
	assert.Regexp(t, regexp.MustCompile(
		`^AWSLogs/123456789012/CloudTrail/us-east-1/\d{4}/\d{2}/\d{2}/123456789012_CloudTrail_us-east-1_\d{8}T\d{4}Z_[A-Za-z0-9]{16}\.json\.gz$`), logKey)

	head, err := s3c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: aws.String(logKey)})
	require.NoError(t, err)
	assert.Equal(t, s3types.ServerSideEncryptionAwsKms, head.ServerSideEncryption)
	assert.Equal(t, keyARN, aws.ToString(head.SSEKMSKeyId))

	object, err := s3c.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(bucket), Key: aws.String(logKey)})
	require.NoError(t, err)
	defer object.Body.Close()
	compressed, err := io.ReadAll(object.Body)
	require.NoError(t, err)
	unzipped, err := gzip.NewReader(bytes.NewReader(compressed))
	require.NoError(t, err)
	var file struct {
		Records []map[string]any `json:"Records"`
	}
	require.NoError(t, json.NewDecoder(unzipped).Decode(&file))
	assert.NotEmpty(t, file.Records)
}
