package aws_sdk_test

import (
	"crypto/md5"
	"encoding/base64"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// s3CustomerKey is an SSE-C key as the SDK sends it: the base64 key and the
// base64 MD5 of its bytes.
type s3CustomerKey struct{ key, md5 string }

func newS3CustomerKey(raw string) s3CustomerKey {
	sum := md5.Sum([]byte(raw))
	return s3CustomerKey{base64.StdEncoding.EncodeToString([]byte(raw)), base64.StdEncoding.EncodeToString(sum[:])}
}

// TestS3_SSEC writes objects under customer-provided keys once the bucket's
// BlockedEncryptionTypes is NONE: GetObject, HeadObject and
// GetObjectAttributes open one only with the key it was written with,
// CopyObject reads its source with the copy-source key and seals the copy
// under another, and a multipart upload takes the initiating key on every
// part.
func TestS3_SSEC(t *testing.T) {
	t.Parallel()
	c := s3Client()
	bucket := uniquename.New("sdk-sse-c")
	s3CreateBucket(t, c, bucket)
	_, err := c.PutBucketEncryption(ctx, &s3.PutBucketEncryptionInput{Bucket: aws.String(bucket),
		ServerSideEncryptionConfiguration: &s3types.ServerSideEncryptionConfiguration{Rules: []s3types.ServerSideEncryptionRule{{
			ApplyServerSideEncryptionByDefault: &s3types.ServerSideEncryptionByDefault{SSEAlgorithm: s3types.ServerSideEncryptionAes256},
			BlockedEncryptionTypes:             &s3types.BlockedEncryptionTypes{EncryptionType: []s3types.EncryptionType{s3types.EncryptionTypeNone}},
		}}}})
	require.NoError(t, err)
	first, second := newS3CustomerKey("0123456789abcdef0123456789abcdef"), newS3CustomerKey("fedcba9876543210fedcba9876543210")

	put, err := c.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("sealed"), Body: strings.NewReader("secret"),
		SSECustomerAlgorithm: aws.String("AES256"), SSECustomerKey: aws.String(first.key), SSECustomerKeyMD5: aws.String(first.md5)})
	require.NoError(t, err)
	assert.Equal(t, "AES256", aws.ToString(put.SSECustomerAlgorithm))
	assert.Equal(t, first.md5, aws.ToString(put.SSECustomerKeyMD5))
	assert.Empty(t, put.ServerSideEncryption, "an SSE-C object reports no S3-managed encryption")

	_, err = c.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(bucket), Key: aws.String("sealed")})
	assertAWSAPIErrorCode(t, err, "InvalidRequest")
	_, err = c.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(bucket), Key: aws.String("sealed"),
		SSECustomerAlgorithm: aws.String("AES256"), SSECustomerKey: aws.String(second.key), SSECustomerKeyMD5: aws.String(second.md5)})
	requireS3AccessDenied(t, err, "GetObject with another key")
	_, err = c.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(bucket), Key: aws.String("sealed"),
		SSECustomerAlgorithm: aws.String("AES256"), SSECustomerKey: aws.String(first.key), SSECustomerKeyMD5: aws.String(second.md5)})
	assertAWSAPIErrorCode(t, err, "InvalidArgument")
	got, err := c.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(bucket), Key: aws.String("sealed"),
		SSECustomerAlgorithm: aws.String("AES256"), SSECustomerKey: aws.String(first.key), SSECustomerKeyMD5: aws.String(first.md5)})
	require.NoError(t, err)
	body, err := io.ReadAll(got.Body)
	require.NoError(t, err)
	assert.Equal(t, "secret", string(body))
	assert.Equal(t, first.md5, aws.ToString(got.SSECustomerKeyMD5))

	_, err = c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: aws.String("sealed")})
	var status interface{ HTTPStatusCode() int }
	require.ErrorAs(t, err, &status)
	assert.Equal(t, http.StatusBadRequest, status.HTTPStatusCode(), "HeadObject without the key")
	head, err := c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: aws.String("sealed"),
		SSECustomerAlgorithm: aws.String("AES256"), SSECustomerKey: aws.String(first.key), SSECustomerKeyMD5: aws.String(first.md5)})
	require.NoError(t, err)
	assert.Equal(t, "AES256", aws.ToString(head.SSECustomerAlgorithm))
	_, err = c.GetObjectAttributes(ctx, &s3.GetObjectAttributesInput{Bucket: aws.String(bucket), Key: aws.String("sealed"),
		ObjectAttributes: []s3types.ObjectAttributes{s3types.ObjectAttributesObjectSize}})
	assertAWSAPIErrorCode(t, err, "InvalidRequest")
	attributes, err := c.GetObjectAttributes(ctx, &s3.GetObjectAttributesInput{Bucket: aws.String(bucket), Key: aws.String("sealed"),
		ObjectAttributes:     []s3types.ObjectAttributes{s3types.ObjectAttributesObjectSize},
		SSECustomerAlgorithm: aws.String("AES256"), SSECustomerKey: aws.String(first.key), SSECustomerKeyMD5: aws.String(first.md5)})
	require.NoError(t, err)
	assert.Equal(t, int64(6), aws.ToInt64(attributes.ObjectSize))

	_, err = c.CopyObject(ctx, &s3.CopyObjectInput{Bucket: aws.String(bucket), Key: aws.String("copy"), CopySource: aws.String(bucket + "/sealed")})
	assertAWSAPIErrorCode(t, err, "InvalidRequest")
	copied, err := c.CopyObject(ctx, &s3.CopyObjectInput{Bucket: aws.String(bucket), Key: aws.String("copy"), CopySource: aws.String(bucket + "/sealed"),
		CopySourceSSECustomerAlgorithm: aws.String("AES256"), CopySourceSSECustomerKey: aws.String(first.key),
		CopySourceSSECustomerKeyMD5: aws.String(first.md5),
		SSECustomerAlgorithm:        aws.String("AES256"), SSECustomerKey: aws.String(second.key), SSECustomerKeyMD5: aws.String(second.md5)})
	require.NoError(t, err)
	assert.Equal(t, second.md5, aws.ToString(copied.SSECustomerKeyMD5))
	_, err = c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: aws.String("copy"),
		SSECustomerAlgorithm: aws.String("AES256"), SSECustomerKey: aws.String(second.key), SSECustomerKeyMD5: aws.String(second.md5)})
	require.NoError(t, err, "the copy opens to the key it was copied under")

	upload, err := c.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{Bucket: aws.String(bucket), Key: aws.String("parts"),
		SSECustomerAlgorithm: aws.String("AES256"), SSECustomerKey: aws.String(first.key), SSECustomerKeyMD5: aws.String(first.md5)})
	require.NoError(t, err)
	_, err = c.UploadPart(ctx, &s3.UploadPartInput{Bucket: aws.String(bucket), Key: aws.String("parts"), UploadId: upload.UploadId,
		PartNumber: aws.Int32(1), Body: strings.NewReader("part")})
	assertAWSAPIErrorCode(t, err, "InvalidRequest")
	_, err = c.UploadPart(ctx, &s3.UploadPartInput{Bucket: aws.String(bucket), Key: aws.String("parts"), UploadId: upload.UploadId,
		PartNumber: aws.Int32(1), Body: strings.NewReader("part"),
		SSECustomerAlgorithm: aws.String("AES256"), SSECustomerKey: aws.String(second.key), SSECustomerKeyMD5: aws.String(second.md5)})
	assertAWSAPIErrorCode(t, err, "InvalidRequest")
	part, err := c.UploadPart(ctx, &s3.UploadPartInput{Bucket: aws.String(bucket), Key: aws.String("parts"), UploadId: upload.UploadId,
		PartNumber: aws.Int32(1), Body: strings.NewReader("part"),
		SSECustomerAlgorithm: aws.String("AES256"), SSECustomerKey: aws.String(first.key), SSECustomerKeyMD5: aws.String(first.md5)})
	require.NoError(t, err)
	assert.Equal(t, first.md5, aws.ToString(part.SSECustomerKeyMD5))
	_, err = c.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{Bucket: aws.String(bucket), Key: aws.String("parts"),
		UploadId: upload.UploadId, MultipartUpload: &s3types.CompletedMultipartUpload{Parts: []s3types.CompletedPart{{PartNumber: aws.Int32(1), ETag: part.ETag}}},
		SSECustomerAlgorithm: aws.String("AES256"), SSECustomerKey: aws.String(first.key), SSECustomerKeyMD5: aws.String(first.md5)})
	require.NoError(t, err)
	assembled, err := c.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(bucket), Key: aws.String("parts"),
		SSECustomerAlgorithm: aws.String("AES256"), SSECustomerKey: aws.String(first.key), SSECustomerKeyMD5: aws.String(first.md5)})
	require.NoError(t, err)
	body, err = io.ReadAll(assembled.Body)
	require.NoError(t, err)
	assert.Equal(t, "part", string(body))

	_, err = c.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("plain"), Body: strings.NewReader("v")})
	require.NoError(t, err)
	_, err = c.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(bucket), Key: aws.String("plain"),
		SSECustomerAlgorithm: aws.String("AES256"), SSECustomerKey: aws.String(first.key), SSECustomerKeyMD5: aws.String(first.md5)})
	assertAWSAPIErrorCode(t, err, "InvalidRequest")
}
