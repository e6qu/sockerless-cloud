package aws_sdk_test

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func s3CreateBucket(t *testing.T, c *s3.Client, bucket string) {
	t.Helper()
	_, err := c.CreateBucket(context.Background(), &s3.CreateBucketInput{
		Bucket: aws.String(bucket),
	})
	require.NoError(t, err)
}

// s3CreateACLBucket creates a bucket whose Object Ownership, Object writer,
// keeps ACLs on.
func s3CreateACLBucket(t *testing.T, c *s3.Client, bucket string) {
	t.Helper()
	_, err := c.CreateBucket(context.Background(), &s3.CreateBucketInput{
		Bucket: aws.String(bucket), ObjectOwnership: types.ObjectOwnershipObjectWriter,
	})
	require.NoError(t, err)
}

// s3AllowPublicAccess removes the bucket's Block Public Access settings,
// which S3 turns on for every new bucket.
func s3AllowPublicAccess(t *testing.T, c *s3.Client, bucket string) {
	t.Helper()
	_, err := c.DeletePublicAccessBlock(context.Background(), &s3.DeletePublicAccessBlockInput{Bucket: aws.String(bucket)})
	require.NoError(t, err)
}

// TestS3_Multipart expects the completed object to be the parts' bytes in
// order.
func TestS3_Multipart(t *testing.T) {
	t.Parallel()
	c := s3Client()
	ctx := context.Background()
	bucket := "mp-bucket"
	key := "mp-key"
	s3CreateBucket(t, c, bucket)

	initOut, err := c.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{
		Bucket:      aws.String(bucket),
		Key:         aws.String(key),
		ContentType: aws.String("text/plain"),
	})
	require.NoError(t, err)
	uploadID := aws.ToString(initOut.UploadId)
	require.NotEmpty(t, uploadID)

	parts := []string{"hello ", "world ", "from multipart"}
	var completedParts []types.CompletedPart
	for i, body := range parts {
		out, err := c.UploadPart(ctx, &s3.UploadPartInput{
			Bucket:     aws.String(bucket),
			Key:        aws.String(key),
			UploadId:   aws.String(uploadID),
			PartNumber: aws.Int32(int32(i + 1)),
			Body:       bytes.NewReader([]byte(body)),
		})
		require.NoError(t, err)
		completedParts = append(completedParts, types.CompletedPart{
			ETag:       out.ETag,
			PartNumber: aws.Int32(int32(i + 1)),
		})
	}

	_, err = c.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{
		Bucket:          aws.String(bucket),
		Key:             aws.String(key),
		UploadId:        aws.String(uploadID),
		MultipartUpload: &types.CompletedMultipartUpload{Parts: completedParts},
	})
	require.NoError(t, err)

	get, err := c.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(bucket),
		Key:    aws.String(key),
	})
	require.NoError(t, err)
	defer get.Body.Close()
	body, _ := io.ReadAll(get.Body)
	assert.Equal(t, strings.Join(parts, ""), string(body))

	// The completed object is an object like any other: every listing shows
	// it under its key, and it keeps its bucket from being deleted.
	v2, err := c.ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: aws.String(bucket)})
	require.NoError(t, err)
	require.Len(t, v2.Contents, 1)
	assert.Equal(t, key, aws.ToString(v2.Contents[0].Key))
	assert.Equal(t, int64(len(strings.Join(parts, ""))), aws.ToInt64(v2.Contents[0].Size))
	v1, err := c.ListObjects(ctx, &s3.ListObjectsInput{Bucket: aws.String(bucket)})
	require.NoError(t, err)
	require.Len(t, v1.Contents, 1)
	assert.Equal(t, key, aws.ToString(v1.Contents[0].Key))
	versions, err := c.ListObjectVersions(ctx, &s3.ListObjectVersionsInput{Bucket: aws.String(bucket)})
	require.NoError(t, err)
	require.Len(t, versions.Versions, 1)
	assert.Equal(t, key, aws.ToString(versions.Versions[0].Key))
	_, err = c.DeleteBucket(ctx, &s3.DeleteBucketInput{Bucket: aws.String(bucket)})
	require.ErrorContains(t, err, "BucketNotEmpty")
}

// TestS3_ListObjectsStaysInsideItsBucket lists a bucket beside another whose
// name extends it, the pair a listing by key prefix could confuse.
func TestS3_ListObjectsStaysInsideItsBucket(t *testing.T) {
	t.Parallel()
	c := s3Client()
	ctx := context.Background()
	s3CreateBucket(t, c, "list-scope")
	s3CreateBucket(t, c, "list-scope-2")
	for bucket, keys := range map[string][]string{
		"list-scope":   {"a/1", "a/2", "b"},
		"list-scope-2": {"a/3", "c"},
	} {
		for _, key := range keys {
			_, err := c.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String(key), Body: strings.NewReader(key)})
			require.NoError(t, err)
		}
	}
	listed := func(bucket, prefix string) []string {
		out, err := c.ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: aws.String(bucket), Prefix: aws.String(prefix)})
		require.NoError(t, err)
		keys := []string{}
		for _, object := range out.Contents {
			keys = append(keys, aws.ToString(object.Key))
		}
		return keys
	}
	assert.Equal(t, []string{"a/1", "a/2", "b"}, listed("list-scope", ""))
	assert.Equal(t, []string{"a/1", "a/2"}, listed("list-scope", "a/"))
	assert.Equal(t, []string{"a/3", "c"}, listed("list-scope-2", ""))
	assert.Empty(t, listed("list-scope", "c"))
}

func TestS3_AbortMultipart(t *testing.T) {
	t.Parallel()
	c := s3Client()
	ctx := context.Background()
	bucket := "abort-bucket"
	key := "abort-key"
	s3CreateBucket(t, c, bucket)

	initOut, err := c.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{
		Bucket: aws.String(bucket),
		Key:    aws.String(key),
	})
	require.NoError(t, err)
	uploadID := aws.ToString(initOut.UploadId)

	_, err = c.AbortMultipartUpload(ctx, &s3.AbortMultipartUploadInput{
		Bucket:   aws.String(bucket),
		Key:      aws.String(key),
		UploadId: aws.String(uploadID),
	})
	require.NoError(t, err)

	// The aborted upload no longer exists, so Complete answers 404.
	_, err = c.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{
		Bucket:          aws.String(bucket),
		Key:             aws.String(key),
		UploadId:        aws.String(uploadID),
		MultipartUpload: &types.CompletedMultipartUpload{},
	})
	requireAWSErrorCode(t, err, "NoSuchUpload")
}

func TestS3_ObjectTagging(t *testing.T) {
	t.Parallel()
	c := s3Client()
	ctx := context.Background()
	bucket := "tag-bucket"
	key := "tag-key"
	s3CreateBucket(t, c, bucket)

	_, err := c.PutObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String(bucket),
		Key:    aws.String(key),
		Body:   bytes.NewReader([]byte("body")),
	})
	require.NoError(t, err)

	_, err = c.PutObjectTagging(ctx, &s3.PutObjectTaggingInput{
		Bucket: aws.String(bucket),
		Key:    aws.String(key),
		Tagging: &types.Tagging{TagSet: []types.Tag{
			{Key: aws.String("env"), Value: aws.String("prod")},
			{Key: aws.String("team"), Value: aws.String("platform")},
		}},
	})
	require.NoError(t, err)

	get, err := c.GetObjectTagging(ctx, &s3.GetObjectTaggingInput{
		Bucket: aws.String(bucket),
		Key:    aws.String(key),
	})
	require.NoError(t, err)
	tags := map[string]string{}
	for _, t := range get.TagSet {
		tags[aws.ToString(t.Key)] = aws.ToString(t.Value)
	}
	assert.Equal(t, "prod", tags["env"])
	assert.Equal(t, "platform", tags["team"])

	_, err = c.DeleteObjectTagging(ctx, &s3.DeleteObjectTaggingInput{
		Bucket: aws.String(bucket),
		Key:    aws.String(key),
	})
	require.NoError(t, err)
	get2, err := c.GetObjectTagging(ctx, &s3.GetObjectTaggingInput{
		Bucket: aws.String(bucket),
		Key:    aws.String(key),
	})
	require.NoError(t, err)
	assert.Empty(t, get2.TagSet)
}

func TestS3_CopyObject(t *testing.T) {
	t.Parallel()
	c := s3Client()
	ctx := context.Background()
	bucket := "copy-bucket"
	src := "source-key"
	dst := "dest-key"
	s3CreateBucket(t, c, bucket)

	payload := []byte("copy me")
	_, err := c.PutObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String(bucket),
		Key:    aws.String(src),
		Body:   bytes.NewReader(payload),
	})
	require.NoError(t, err)

	_, err = c.CopyObject(ctx, &s3.CopyObjectInput{
		Bucket:     aws.String(bucket),
		Key:        aws.String(dst),
		CopySource: aws.String(bucket + "/" + src),
	})
	require.NoError(t, err)

	get, err := c.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(bucket),
		Key:    aws.String(dst),
	})
	require.NoError(t, err)
	defer get.Body.Close()
	got, _ := io.ReadAll(get.Body)
	assert.Equal(t, payload, got, "copied object must have the same bytes")

	list, err := c.ListObjectsV2(ctx, &s3.ListObjectsV2Input{
		Bucket: aws.String(bucket),
		Prefix: aws.String(dst),
	})
	require.NoError(t, err)
	require.Len(t, list.Contents, 1)
	assert.Equal(t, dst, aws.ToString(list.Contents[0].Key), "copied object must be visible to ListObjectsV2")
}
