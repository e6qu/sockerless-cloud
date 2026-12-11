package aws_sdk_test

import (
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestS3_UpdateObjectEncryptionRules: UpdateObjectEncryption re-keys the
// version it addresses to a full SSE-KMS key ARN of the bucket owner's
// account, refuses DSSE-KMS sources, and leaves a version under Object Lock
// as it is.
func TestS3_UpdateObjectEncryptionRules(t *testing.T) {
	t.Parallel()
	c := s3Client()
	keyArn := s3SSEKey(t)
	update := func(bucket, key, versionID, keyArn string) error {
		input := &s3.UpdateObjectEncryptionInput{
			Bucket: aws.String(bucket), Key: aws.String(key),
			ObjectEncryption: &s3types.ObjectEncryptionMemberSSEKMS{Value: s3types.SSEKMSEncryption{KMSKeyArn: aws.String(keyArn)}},
		}
		if versionID != "" {
			input.VersionId = aws.String(versionID)
		}
		_, err := c.UpdateObjectEncryption(ctx, input)
		return err
	}
	put := func(t *testing.T, input *s3.PutObjectInput) *s3.PutObjectOutput {
		input.Body = strings.NewReader("data")
		out, err := c.PutObject(ctx, input)
		require.NoError(t, err)
		return out
	}

	t.Run("key arn", func(t *testing.T) {
		t.Parallel()
		bucket := s3SSEBucket(t, "update-encryption-arn")
		put(t, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("object.txt")})
		requireS3ErrorStatus(t, update(bucket, "object.txt", "", "alias/aws/s3"), "InvalidRequest", 400)
		requireS3ErrorStatus(t, update(bucket, "object.txt", "", strings.Replace(keyArn, ":key/", ":alias/", 1)), "InvalidRequest", 400)
		parts := strings.SplitN(keyArn, ":", 6)
		parts[4] = "111122223333"
		requireS3ErrorStatus(t, update(bucket, "object.txt", "", strings.Join(parts, ":")), "AccessDenied", 403)
	})
	t.Run("DSSE-KMS source", func(t *testing.T) {
		t.Parallel()
		bucket := s3SSEBucket(t, "update-encryption-dsse")
		put(t, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("object.txt"),
			ServerSideEncryption: s3types.ServerSideEncryptionAwsKmsDsse, SSEKMSKeyId: aws.String(keyArn)})
		requireS3ErrorStatus(t, update(bucket, "object.txt", "", keyArn), "InvalidRequest", 400)
	})
	t.Run("version", func(t *testing.T) {
		t.Parallel()
		bucket := s3SSEBucket(t, "update-encryption-version")
		_, err := c.PutBucketVersioning(ctx, &s3.PutBucketVersioningInput{Bucket: aws.String(bucket),
			VersioningConfiguration: &s3types.VersioningConfiguration{Status: s3types.BucketVersioningStatusEnabled}})
		require.NoError(t, err)
		older := put(t, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("object.txt")})
		put(t, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("object.txt")})
		require.NoError(t, update(bucket, "object.txt", aws.ToString(older.VersionId), keyArn))
		head, err := c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: aws.String("object.txt"), VersionId: older.VersionId})
		require.NoError(t, err)
		assert.Equal(t, s3types.ServerSideEncryptionAwsKms, head.ServerSideEncryption)
		assert.Equal(t, keyArn, aws.ToString(head.SSEKMSKeyId))
		current, err := c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: aws.String("object.txt")})
		require.NoError(t, err)
		assert.Equal(t, s3types.ServerSideEncryptionAes256, current.ServerSideEncryption)
	})
	t.Run("object lock", func(t *testing.T) {
		t.Parallel()
		bucket := uniquename.New("update-encryption-lock")
		_, err := c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket), ObjectLockEnabledForBucket: aws.Bool(true)})
		require.NoError(t, err)
		put(t, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("object.txt"),
			ObjectLockLegalHoldStatus: s3types.ObjectLockLegalHoldStatusOn, ChecksumAlgorithm: s3types.ChecksumAlgorithmCrc32})
		requireS3ErrorStatus(t, update(bucket, "object.txt", "", keyArn), "AccessDenied", 403)
		_, err = c.PutObjectLegalHold(ctx, &s3.PutObjectLegalHoldInput{Bucket: aws.String(bucket), Key: aws.String("object.txt"),
			ChecksumAlgorithm: s3types.ChecksumAlgorithmCrc32, LegalHold: &s3types.ObjectLockLegalHold{Status: s3types.ObjectLockLegalHoldStatusOff}})
		require.NoError(t, err)
		require.NoError(t, update(bucket, "object.txt", "", keyArn))
	})
}
