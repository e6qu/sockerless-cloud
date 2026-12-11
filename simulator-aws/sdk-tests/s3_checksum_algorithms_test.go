package aws_sdk_test

import (
	"crypto/md5" //nolint:gosec // MD5 is one of the checksum algorithms S3 offers, not a security control.
	"crypto/sha512"
	"encoding/base64"
	"hash"
	"hash/crc32"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/cespare/xxhash/v2"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zeebo/xxh3"
)

func checksumOf(h hash.Hash, data string) string {
	_, _ = io.WriteString(h, data)
	return base64.StdEncoding.EncodeToString(h.Sum(nil))
}

// TestS3_ChecksumAlgorithms: Amazon S3 takes the ten checksum algorithms of
// s3-checking-object-integrity-upload. The SDK computes and verifies SHA512
// itself; MD5 and the xxHash family are stated as values the request carries.
func TestS3_ChecksumAlgorithms(t *testing.T) {
	t.Parallel()
	client := s3Client()
	bucket := uniquename.New("sdk-checksum-algorithms")
	_, err := client.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket)})
	require.NoError(t, err)
	const data = "checksummed contents"

	put, err := client.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("sha512"),
		Body: strings.NewReader(data), ChecksumAlgorithm: s3types.ChecksumAlgorithmSha512})
	require.NoError(t, err)
	assert.Equal(t, checksumOf(sha512.New(), data), aws.ToString(put.ChecksumSHA512))
	got, err := client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(bucket), Key: aws.String("sha512"),
		ChecksumMode: s3types.ChecksumModeEnabled})
	require.NoError(t, err)
	_, err = io.Copy(io.Discard, got.Body)
	require.NoError(t, err, "the SDK verifies the SHA512 S3 answers")
	assert.Equal(t, checksumOf(sha512.New(), data), aws.ToString(got.ChecksumSHA512))

	stated := map[string]struct {
		value func(*s3.PutObjectInput, string)
		read  func(*s3.HeadObjectOutput) string
		hash  hash.Hash
	}{
		"md5":       {func(in *s3.PutObjectInput, v string) { in.ChecksumMD5 = aws.String(v) }, func(o *s3.HeadObjectOutput) string { return aws.ToString(o.ChecksumMD5) }, md5.New()},
		"xxhash64":  {func(in *s3.PutObjectInput, v string) { in.ChecksumXXHASH64 = aws.String(v) }, func(o *s3.HeadObjectOutput) string { return aws.ToString(o.ChecksumXXHASH64) }, xxhash.New()},
		"xxhash3":   {func(in *s3.PutObjectInput, v string) { in.ChecksumXXHASH3 = aws.String(v) }, func(o *s3.HeadObjectOutput) string { return aws.ToString(o.ChecksumXXHASH3) }, xxh3.New()},
		"xxhash128": {func(in *s3.PutObjectInput, v string) { in.ChecksumXXHASH128 = aws.String(v) }, func(o *s3.HeadObjectOutput) string { return aws.ToString(o.ChecksumXXHASH128) }, xxh3.New128()},
	}
	for key, algorithm := range stated {
		want := checksumOf(algorithm.hash, data)
		in := &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String(key), Body: strings.NewReader(data)}
		algorithm.value(in, want)
		_, err := client.PutObject(ctx, in)
		require.NoError(t, err, key)
		head, err := client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: aws.String(key), ChecksumMode: s3types.ChecksumModeEnabled})
		require.NoError(t, err, key)
		assert.Equal(t, want, algorithm.read(head), key)
		assert.Equal(t, s3types.ChecksumTypeFullObject, head.ChecksumType, key)

		wrong := &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String(key + "-wrong"), Body: strings.NewReader(data + "!")}
		algorithm.value(wrong, want)
		_, err = client.PutObject(ctx, wrong)
		requireS3ErrorStatus(t, err, "BadDigest", http.StatusBadRequest)
	}
}

// TestS3_MultipartChecksumAlgorithms: a multipart upload checksums its parts
// with the algorithm CreateMultipartUpload named, composite for SHA512, and
// refuses a full object type of an algorithm that does not linearize, and a
// completion stating a SHA512 checksum of an upload that named none.
func TestS3_MultipartChecksumAlgorithms(t *testing.T) {
	t.Parallel()
	client := s3Client()
	bucket := uniquename.New("sdk-multipart-checksums")
	_, err := client.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket)})
	require.NoError(t, err)

	_, err = client.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{Bucket: aws.String(bucket), Key: aws.String("full"),
		ChecksumAlgorithm: s3types.ChecksumAlgorithmSha512, ChecksumType: s3types.ChecksumTypeFullObject})
	requireS3ErrorStatus(t, err, "InvalidRequest", http.StatusBadRequest)
	_, err = client.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{Bucket: aws.String(bucket), Key: aws.String("composite"),
		ChecksumAlgorithm: s3types.ChecksumAlgorithmCrc64nvme, ChecksumType: s3types.ChecksumTypeComposite})
	requireS3ErrorStatus(t, err, "InvalidRequest", http.StatusBadRequest)

	partOne := strings.Repeat("a", 5<<20)
	upload := func(key string, algorithm s3types.ChecksumAlgorithm) (string, []s3types.CompletedPart) {
		created, err := client.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{Bucket: aws.String(bucket), Key: aws.String(key),
			ChecksumAlgorithm: algorithm})
		require.NoError(t, err)
		var parts []s3types.CompletedPart
		for i, body := range []string{partOne, "tail"} {
			part, err := client.UploadPart(ctx, &s3.UploadPartInput{Bucket: aws.String(bucket), Key: aws.String(key),
				UploadId: created.UploadId, PartNumber: aws.Int32(int32(i + 1)), Body: strings.NewReader(body),
				ChecksumAlgorithm: s3types.ChecksumAlgorithmSha512})
			require.NoError(t, err)
			assert.Equal(t, checksumOf(sha512.New(), body), aws.ToString(part.ChecksumSHA512))
			parts = append(parts, s3types.CompletedPart{PartNumber: aws.Int32(int32(i + 1)), ETag: part.ETag, ChecksumSHA512: part.ChecksumSHA512})
		}
		return aws.ToString(created.UploadId), parts
	}

	uploadID, parts := upload("named", s3types.ChecksumAlgorithmSha512)
	_, err = client.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{Bucket: aws.String(bucket), Key: aws.String("named"),
		UploadId: aws.String(uploadID), MultipartUpload: &s3types.CompletedMultipartUpload{Parts: parts}})
	require.NoError(t, err)
	head, err := client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: aws.String("named"), ChecksumMode: s3types.ChecksumModeEnabled})
	require.NoError(t, err)
	assert.Equal(t, s3types.ChecksumTypeComposite, head.ChecksumType)
	assert.True(t, strings.HasSuffix(aws.ToString(head.ChecksumSHA512), "-2"), aws.ToString(head.ChecksumSHA512))

	created, err := client.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{Bucket: aws.String(bucket), Key: aws.String("unnamed")})
	require.NoError(t, err)
	part, err := client.UploadPart(ctx, &s3.UploadPartInput{Bucket: aws.String(bucket), Key: aws.String("unnamed"),
		UploadId: created.UploadId, PartNumber: aws.Int32(1), Body: strings.NewReader("only")})
	require.NoError(t, err)
	_, err = client.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{Bucket: aws.String(bucket), Key: aws.String("unnamed"),
		UploadId: created.UploadId, ChecksumSHA512: aws.String(checksumOf(sha512.New(), "only")),
		MultipartUpload: &s3types.CompletedMultipartUpload{Parts: []s3types.CompletedPart{{PartNumber: aws.Int32(1), ETag: part.ETag}}}})
	requireS3ErrorStatus(t, err, "InvalidRequest", http.StatusBadRequest)
	full, err := client.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{Bucket: aws.String(bucket), Key: aws.String("full-object"),
		ChecksumAlgorithm: s3types.ChecksumAlgorithmCrc32, ChecksumType: s3types.ChecksumTypeFullObject})
	require.NoError(t, err)
	fullPart, err := client.UploadPart(ctx, &s3.UploadPartInput{Bucket: aws.String(bucket), Key: aws.String("full-object"),
		UploadId: full.UploadId, PartNumber: aws.Int32(1), Body: strings.NewReader("whole"), ChecksumAlgorithm: s3types.ChecksumAlgorithmCrc32})
	require.NoError(t, err)
	complete := func(checksum string) error {
		_, err := client.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{Bucket: aws.String(bucket), Key: aws.String("full-object"),
			UploadId: full.UploadId, ChecksumCRC32: aws.String(checksum), ChecksumType: s3types.ChecksumTypeFullObject,
			MultipartUpload: &s3types.CompletedMultipartUpload{Parts: []s3types.CompletedPart{{PartNumber: aws.Int32(1), ETag: fullPart.ETag,
				ChecksumCRC32: fullPart.ChecksumCRC32}}}})
		return err
	}
	requireS3ErrorStatus(t, complete(checksumOf(crc32.NewIEEE(), "other")), "BadDigest", http.StatusBadRequest)
	require.NoError(t, complete(checksumOf(crc32.NewIEEE(), "whole")))
}
