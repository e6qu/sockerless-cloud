package aws_sdk_test

import (
	"crypto/md5"
	"encoding/base64"
	"io"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/kms"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func s3SSEBucket(t *testing.T, name string) string {
	t.Helper()
	bucket := uniquename.New(name)
	s3CreateBucket(t, s3Client(), bucket)
	return bucket
}

func s3SSEKey(t *testing.T) string {
	t.Helper()
	key, err := kmsClient().CreateKey(ctx, &kms.CreateKeyInput{Description: aws.String("s3 sse")})
	require.NoError(t, err)
	return aws.ToString(key.KeyMetadata.Arn)
}

// TestS3_DefaultEncryptionIsSSES3 writes an object with no encryption headers
// into a bucket with no encryption configuration: S3 encrypts it with SSE-S3
// and reports so on the write and on reads.
func TestS3_DefaultEncryptionIsSSES3(t *testing.T) {
	t.Parallel()
	c := s3Client()
	bucket := s3SSEBucket(t, "sse-default")
	put, err := c.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("plain.txt"), Body: strings.NewReader("data")})
	require.NoError(t, err)
	assert.Equal(t, s3types.ServerSideEncryptionAes256, put.ServerSideEncryption)
	head, err := c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: aws.String("plain.txt")})
	require.NoError(t, err)
	assert.Equal(t, s3types.ServerSideEncryptionAes256, head.ServerSideEncryption)
	assert.Nil(t, head.SSEKMSKeyId)
}

// TestS3_SSEKMSThroughTheBucketDefault configures a bucket's default
// encryption as SSE-KMS under a customer managed key with an S3 Bucket Key:
// writes without encryption headers take it, and a multipart upload carries
// its metadata and encryption to the object it completes.
func TestS3_SSEKMSThroughTheBucketDefault(t *testing.T) {
	t.Parallel()
	c := s3Client()
	bucket := s3SSEBucket(t, "sse-bucket-default")
	keyArn := s3SSEKey(t)
	_, err := c.PutBucketEncryption(ctx, &s3.PutBucketEncryptionInput{
		Bucket: aws.String(bucket),
		ServerSideEncryptionConfiguration: &s3types.ServerSideEncryptionConfiguration{Rules: []s3types.ServerSideEncryptionRule{{
			ApplyServerSideEncryptionByDefault: &s3types.ServerSideEncryptionByDefault{
				SSEAlgorithm: s3types.ServerSideEncryptionAwsKms, KMSMasterKeyID: aws.String(keyArn)},
			BucketKeyEnabled: aws.Bool(true),
		}}},
	})
	require.NoError(t, err)

	put, err := c.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("report.csv"), Body: strings.NewReader("a,b")})
	require.NoError(t, err)
	assert.Equal(t, s3types.ServerSideEncryptionAwsKms, put.ServerSideEncryption)
	assert.Equal(t, keyArn, aws.ToString(put.SSEKMSKeyId))
	assert.True(t, aws.ToBool(put.BucketKeyEnabled))
	got, err := c.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(bucket), Key: aws.String("report.csv")})
	require.NoError(t, err)
	body, err := io.ReadAll(got.Body)
	require.NoError(t, err)
	assert.Equal(t, "a,b", string(body))
	assert.Equal(t, keyArn, aws.ToString(got.SSEKMSKeyId))

	upload, err := c.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{
		Bucket: aws.String(bucket), Key: aws.String("large.bin"), Metadata: map[string]string{"origin": "multipart"},
	})
	require.NoError(t, err)
	assert.Equal(t, s3types.ServerSideEncryptionAwsKms, upload.ServerSideEncryption)
	part, err := c.UploadPart(ctx, &s3.UploadPartInput{Bucket: aws.String(bucket), Key: aws.String("large.bin"),
		UploadId: upload.UploadId, PartNumber: aws.Int32(1), Body: strings.NewReader("part")})
	require.NoError(t, err)
	assert.Equal(t, keyArn, aws.ToString(part.SSEKMSKeyId))
	done, err := c.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{Bucket: aws.String(bucket), Key: aws.String("large.bin"),
		UploadId: upload.UploadId, MultipartUpload: &s3types.CompletedMultipartUpload{Parts: []s3types.CompletedPart{{ETag: part.ETag, PartNumber: aws.Int32(1)}}}})
	require.NoError(t, err)
	assert.Equal(t, keyArn, aws.ToString(done.SSEKMSKeyId))
	head, err := c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: aws.String("large.bin")})
	require.NoError(t, err)
	assert.Equal(t, s3types.ServerSideEncryptionAwsKms, head.ServerSideEncryption)
	assert.Equal(t, map[string]string{"origin": "multipart"}, head.Metadata)

	// A copy takes the encryption its request or its destination's default
	// gives it, not its source's.
	copied, err := c.CopyObject(ctx, &s3.CopyObjectInput{Bucket: aws.String(bucket), Key: aws.String("report-copy.csv"),
		CopySource: aws.String(bucket + "/report.csv"), ServerSideEncryption: s3types.ServerSideEncryptionAes256})
	require.NoError(t, err)
	assert.Equal(t, s3types.ServerSideEncryptionAes256, copied.ServerSideEncryption)
	assert.Nil(t, copied.SSEKMSKeyId)
}

// TestS3_SSEKMSUnderTheAWSManagedKey asks for aws:kms without naming a key:
// S3 uses the AWS managed key aws/s3, which AWS KMS creates on first use.
func TestS3_SSEKMSUnderTheAWSManagedKey(t *testing.T) {
	t.Parallel()
	c := s3Client()
	bucket := s3SSEBucket(t, "sse-managed")
	put, err := c.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("k"),
		Body: strings.NewReader("v"), ServerSideEncryption: s3types.ServerSideEncryptionAwsKms})
	require.NoError(t, err)
	managed, err := kmsClient().DescribeKey(ctx, &kms.DescribeKeyInput{KeyId: aws.String("alias/aws/s3")})
	require.NoError(t, err)
	assert.Equal(t, aws.ToString(managed.KeyMetadata.Arn), aws.ToString(put.SSEKMSKeyId))
	assert.Equal(t, "AWS", string(managed.KeyMetadata.KeyManager))
}

// TestS3_SSEKMSRefusals: a disabled key fails the write through AWS KMS, a
// caller without kms:GenerateDataKey or kms:Decrypt on the key can neither
// write nor read an SSE-KMS object, whether through GetObject,
// UploadPartCopy or SelectObjectContent, and SSE-C stays blocked on a bucket that
// has not unblocked it.
func TestS3_SSEKMSRefusals(t *testing.T) {
	t.Parallel()
	c := s3Client()
	bucket := s3SSEBucket(t, "sse-refusals")
	keyArn := s3SSEKey(t)

	disabled := s3SSEKey(t)
	_, err := kmsClient().DisableKey(ctx, &kms.DisableKeyInput{KeyId: aws.String(disabled)})
	require.NoError(t, err)
	_, err = c.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("disabled"), Body: strings.NewReader("v"),
		ServerSideEncryption: s3types.ServerSideEncryptionAwsKms, SSEKMSKeyId: aws.String(disabled)})
	require.Error(t, err)
	assert.Equal(t, "KMS.DisabledException", errCodeOf(err))

	_, err = c.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("sealed"), Body: strings.NewReader("v"),
		ServerSideEncryption: s3types.ServerSideEncryptionAwsKms, SSEKMSKeyId: aws.String(keyArn)})
	require.NoError(t, err)
	akid, secret := restrictedCredential(t, "s3-without-kms",
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":["s3:PutObject","s3:GetObject"],"Resource":"arn:aws:s3:::`+bucket+`/*"}]}`)
	restricted := s3.NewFromConfig(keyConfig(akid, secret), simS3)
	_, err = restricted.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(bucket), Key: aws.String("sealed")})
	require.Error(t, err, "a read of an SSE-KMS object needs kms:Decrypt")
	assert.Equal(t, "AccessDenied", errCodeOf(err))
	_, err = restricted.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("again"), Body: strings.NewReader("v"),
		ServerSideEncryption: s3types.ServerSideEncryptionAwsKms, SSEKMSKeyId: aws.String(keyArn)})
	require.Error(t, err, "an SSE-KMS write needs kms:GenerateDataKey")
	assert.Equal(t, "AccessDenied", errCodeOf(err))
	_, err = restricted.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("plain"), Body: strings.NewReader("v")})
	require.NoError(t, err, "an SSE-S3 write needs no AWS KMS permission")

	upload, err := c.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{Bucket: aws.String(bucket), Key: aws.String("assembled")})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = c.AbortMultipartUpload(ctx, &s3.AbortMultipartUploadInput{Bucket: aws.String(bucket), Key: aws.String("assembled"), UploadId: upload.UploadId})
	})
	partCopy := &s3.UploadPartCopyInput{Bucket: aws.String(bucket), Key: aws.String("assembled"), UploadId: upload.UploadId,
		PartNumber: aws.Int32(1), CopySource: aws.String(bucket + "/sealed")}
	_, err = restricted.UploadPartCopy(ctx, partCopy)
	require.Error(t, err, "UploadPartCopy from an SSE-KMS source needs kms:Decrypt")
	assert.Equal(t, "AccessDenied", errCodeOf(err))
	_, err = c.UploadPartCopy(ctx, partCopy)
	require.NoError(t, err)

	selectInput := &s3.SelectObjectContentInput{Bucket: aws.String(bucket), Key: aws.String("sealed"),
		Expression: aws.String("SELECT * FROM S3Object"), ExpressionType: s3types.ExpressionTypeSql,
		InputSerialization:  &s3types.InputSerialization{CSV: &s3types.CSVInput{}},
		OutputSerialization: &s3types.OutputSerialization{CSV: &s3types.CSVOutput{}}}
	_, err = restricted.SelectObjectContent(ctx, selectInput)
	require.Error(t, err, "SelectObjectContent over an SSE-KMS object needs kms:Decrypt")
	assert.Equal(t, "AccessDenied", errCodeOf(err))
	selected, err := c.SelectObjectContent(ctx, selectInput)
	require.NoError(t, err)
	var records strings.Builder
	for event := range selected.GetStream().Events() {
		if rec, ok := event.(*s3types.SelectObjectContentEventStreamMemberRecords); ok {
			records.Write(rec.Value.Payload)
		}
	}
	require.NoError(t, selected.GetStream().Close())
	assert.Equal(t, "v\n", records.String())

	customerKey := []byte("0123456789abcdef0123456789abcdef")
	sum := md5.Sum(customerKey)
	_, err = c.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("sse-c"), Body: strings.NewReader("v"),
		SSECustomerAlgorithm: aws.String("AES256"),
		SSECustomerKey:       aws.String(base64.StdEncoding.EncodeToString(customerKey)),
		SSECustomerKeyMD5:    aws.String(base64.StdEncoding.EncodeToString(sum[:]))})
	require.Error(t, err)
	assert.Equal(t, "AccessDenied", errCodeOf(err))
}

// TestS3_SSEKMSUnderTheAWSManagedKeyNeedsNoKMSPermission: the AWS managed key
// aws/s3's key policy lets any principal of the account use it through
// Amazon S3, so a caller holding only Amazon S3 permissions writes and reads
// an SSE-KMS object under it.
func TestS3_SSEKMSUnderTheAWSManagedKeyNeedsNoKMSPermission(t *testing.T) {
	t.Parallel()
	bucket := s3SSEBucket(t, "sse-managed-s3-only")
	akid, secret := restrictedCredential(t, "s3-only",
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":["s3:PutObject","s3:GetObject"],"Resource":"arn:aws:s3:::`+bucket+`/*"}]}`)
	c := s3.NewFromConfig(keyConfig(akid, secret), simS3)
	_, err := c.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("k"),
		Body: strings.NewReader("managed"), ServerSideEncryption: s3types.ServerSideEncryptionAwsKms})
	require.NoError(t, err)
	got, err := c.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(bucket), Key: aws.String("k")})
	require.NoError(t, err)
	body, err := io.ReadAll(got.Body)
	require.NoError(t, err)
	assert.Equal(t, "managed", string(body))
}
