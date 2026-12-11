package aws_sdk_test

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func annotate(t *testing.T, client *s3.Client, bucket, key, name, payload string, optFns ...func(*s3.PutObjectAnnotationInput)) *s3.PutObjectAnnotationOutput {
	t.Helper()
	in := &s3.PutObjectAnnotationInput{Bucket: aws.String(bucket), Key: aws.String(key),
		AnnotationName: aws.String(name), AnnotationPayload: strings.NewReader(payload)}
	for _, fn := range optFns {
		fn(in)
	}
	out, err := client.PutObjectAnnotation(ctx, in)
	require.NoError(t, err)
	return out
}

func annotationNames(t *testing.T, client *s3.Client, bucket, key, versionID string) []string {
	t.Helper()
	in := &s3.ListObjectAnnotationsInput{Bucket: aws.String(bucket), Key: aws.String(key)}
	if versionID != "" {
		in.VersionId = aws.String(versionID)
	}
	listed, err := client.ListObjectAnnotations(ctx, in)
	require.NoError(t, err)
	names := []string{}
	for _, entry := range listed.Annotations {
		names = append(names, aws.ToString(entry.AnnotationName))
	}
	return names
}

func requireS3ErrorStatus(t *testing.T, err error, code string, status int) {
	t.Helper()
	var apiErr smithy.APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, code, apiErr.ErrorCode())
	var respErr *smithyhttp.ResponseError
	require.ErrorAs(t, err, &respErr)
	assert.Equal(t, status, respErr.HTTPStatusCode())
}

// TestS3_ObjectAnnotationRules: PutObjectAnnotation takes a name of letters,
// digits, underscores, periods and hyphens that does not start with aws or s3,
// and 1 byte to 1 MiB of UTF-8, at most 1,000 to a version; it answers the
// annotation's checksum and the encryption it inherits from its object.
func TestS3_ObjectAnnotationRules(t *testing.T) {
	t.Parallel()
	client := s3Client()
	bucket := uniquename.New("sdk-annotation-rules")
	_, err := client.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket)})
	require.NoError(t, err)
	object, err := client.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("doc.txt"), Body: strings.NewReader("doc")})
	require.NoError(t, err)

	put := func(name string, payload io.Reader) error {
		_, err := client.PutObjectAnnotation(ctx, &s3.PutObjectAnnotationInput{Bucket: aws.String(bucket), Key: aws.String("doc.txt"),
			AnnotationName: aws.String(name), AnnotationPayload: payload})
		return err
	}
	for _, name := range []string{"aws-labels", "AWSlabels", "s3.labels", "S3_labels", "has space", "slash/name", "   "} {
		requireS3ErrorStatus(t, put(name, strings.NewReader("x")), "InvalidAnnotationName", http.StatusBadRequest)
	}
	requireS3ErrorStatus(t, put(strings.Repeat("n", 513), strings.NewReader("x")), "AnnotationNameTooLong", http.StatusBadRequest)
	requireS3ErrorStatus(t, put("empty", strings.NewReader("")), "InvalidRequest", http.StatusBadRequest)
	requireS3ErrorStatus(t, put("huge", bytes.NewReader(bytes.Repeat([]byte("a"), 1<<20+1))), "InvalidRequest", http.StatusBadRequest)
	requireS3ErrorStatus(t, put("binary", bytes.NewReader([]byte{0xff, 0xfe, 0x00})), "UnsupportedMediaType", http.StatusUnsupportedMediaType)
	require.NoError(t, put(strings.Repeat("n", 512), bytes.NewReader(bytes.Repeat([]byte("a"), 1<<20))))

	stored := annotate(t, client, bucket, "doc.txt", "étiquette_1.v-2", `{"label":"cat"}`, func(in *s3.PutObjectAnnotationInput) {
		in.ChecksumAlgorithm = s3types.ChecksumAlgorithmSha256
	})
	assert.NotEmpty(t, aws.ToString(stored.ChecksumSHA256))
	assert.Equal(t, s3types.ChecksumTypeFullObject, stored.ChecksumType)
	assert.Equal(t, s3types.ServerSideEncryptionAes256, stored.ServerSideEncryption)
	assert.Equal(t, object.ETag, mustHead(t, client, bucket, "doc.txt").ETag, "annotating leaves the object's ETag alone")

	got, err := client.GetObjectAnnotation(ctx, &s3.GetObjectAnnotationInput{Bucket: aws.String(bucket), Key: aws.String("doc.txt"),
		AnnotationName: aws.String("étiquette_1.v-2"), ChecksumMode: s3types.ChecksumModeEnabled})
	require.NoError(t, err)
	payload, err := io.ReadAll(got.AnnotationPayload)
	require.NoError(t, err)
	assert.Equal(t, `{"label":"cat"}`, string(payload))
	assert.Equal(t, aws.ToString(stored.ChecksumSHA256), aws.ToString(got.ChecksumSHA256))
	assert.Equal(t, s3types.ServerSideEncryptionAes256, got.ServerSideEncryption)

	_, err = client.GetObjectAnnotation(ctx, &s3.GetObjectAnnotationInput{Bucket: aws.String(bucket), Key: aws.String("doc.txt"),
		AnnotationName: aws.String("never-written")})
	requireS3ErrorStatus(t, err, "NoSuchAnnotation", http.StatusNotFound)

	_, err = client.PutObjectAnnotation(ctx, &s3.PutObjectAnnotationInput{Bucket: aws.String(bucket), Key: aws.String("doc.txt"),
		AnnotationName: aws.String("stale"), AnnotationPayload: strings.NewReader("x"), ObjectIfMatch: aws.String(`"0123456789abcdef0123456789abcdef"`)})
	requireS3ErrorStatus(t, err, "PreconditionFailed", http.StatusPreconditionFailed)
	annotate(t, client, bucket, "doc.txt", "fresh", "x", func(in *s3.PutObjectAnnotationInput) { in.ObjectIfMatch = object.ETag })
	_, err = client.DeleteObjectAnnotation(ctx, &s3.DeleteObjectAnnotationInput{Bucket: aws.String(bucket), Key: aws.String("doc.txt"),
		AnnotationName: aws.String("fresh"), ObjectIfMatch: aws.String(`"0123456789abcdef0123456789abcdef"`)})
	requireS3ErrorStatus(t, err, "PreconditionFailed", http.StatusPreconditionFailed)

	_, err = client.ListObjectAnnotations(ctx, &s3.ListObjectAnnotationsInput{Bucket: aws.String(bucket), Key: aws.String("doc.txt"),
		MaxAnnotationResults: aws.Int32(1001)})
	requireS3ErrorStatus(t, err, "InvalidArgument", http.StatusBadRequest)
	var paged []string
	pages := s3.NewListObjectAnnotationsPaginator(client, &s3.ListObjectAnnotationsInput{Bucket: aws.String(bucket), Key: aws.String("doc.txt"),
		MaxAnnotationResults: aws.Int32(1)})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		require.NoError(t, err)
		require.LessOrEqual(t, len(page.Annotations), 1)
		for _, entry := range page.Annotations {
			paged = append(paged, aws.ToString(entry.AnnotationName))
			assert.NotEmpty(t, entry.ChecksumAlgorithm)
		}
	}
	assert.Equal(t, []string{"fresh", strings.Repeat("n", 512), "étiquette_1.v-2"}, paged)
}

// TestS3_ObjectAnnotationLimit: a version holds at most 1,000 annotations, and
// rewriting one it holds stays within the limit.
func TestS3_ObjectAnnotationLimit(t *testing.T) {
	t.Parallel()
	client := s3Client()
	bucket := uniquename.New("sdk-annotation-limit")
	_, err := client.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket)})
	require.NoError(t, err)
	_, err = client.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("busy"), Body: strings.NewReader("busy")})
	require.NoError(t, err)
	for i := range 1000 {
		annotate(t, client, bucket, "busy", fmt.Sprintf("a%04d", i), "x")
	}
	_, err = client.PutObjectAnnotation(ctx, &s3.PutObjectAnnotationInput{Bucket: aws.String(bucket), Key: aws.String("busy"),
		AnnotationName: aws.String("one-too-many"), AnnotationPayload: strings.NewReader("x")})
	requireS3ErrorStatus(t, err, "AnnotationLimitExceeded", http.StatusBadRequest)
	annotate(t, client, bucket, "busy", "a0999", "rewritten")
}

// TestS3_ObjectAnnotationsFollowVersions: an annotation hangs off one object
// version. A new version starts with none, a delete marker leaves the
// noncurrent version's annotations in place, deleting the version takes them,
// and overwriting an unversioned object drops them.
func TestS3_ObjectAnnotationsFollowVersions(t *testing.T) {
	t.Parallel()
	client := s3Client()
	bucket := uniquename.New("sdk-annotation-versions")
	_, err := client.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket)})
	require.NoError(t, err)
	_, err = client.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("plain"), Body: strings.NewReader("one")})
	require.NoError(t, err)
	unversioned := annotate(t, client, bucket, "plain", "note", "x")
	assert.Empty(t, aws.ToString(unversioned.ObjectVersionId))
	_, err = client.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("plain"), Body: strings.NewReader("two")})
	require.NoError(t, err)
	assert.Empty(t, annotationNames(t, client, bucket, "plain", ""))

	_, err = client.PutBucketVersioning(ctx, &s3.PutBucketVersioningInput{Bucket: aws.String(bucket),
		VersioningConfiguration: &s3types.VersioningConfiguration{Status: s3types.BucketVersioningStatusEnabled}})
	require.NoError(t, err)
	first, err := client.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("doc"), Body: strings.NewReader("v1")})
	require.NoError(t, err)
	onFirst := annotate(t, client, bucket, "doc", "review", "approved")
	assert.Equal(t, aws.ToString(first.VersionId), aws.ToString(onFirst.ObjectVersionId))
	second, err := client.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("doc"), Body: strings.NewReader("v2")})
	require.NoError(t, err)
	assert.Empty(t, annotationNames(t, client, bucket, "doc", ""))
	annotate(t, client, bucket, "doc", "draft", "pending", func(in *s3.PutObjectAnnotationInput) { in.VersionId = second.VersionId })
	assert.Equal(t, []string{"review"}, annotationNames(t, client, bucket, "doc", aws.ToString(first.VersionId)))

	_, err = client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(bucket), Key: aws.String("doc")})
	require.NoError(t, err)
	_, err = client.ListObjectAnnotations(ctx, &s3.ListObjectAnnotationsInput{Bucket: aws.String(bucket), Key: aws.String("doc")})
	requireS3ErrorStatus(t, err, "NoSuchKey", http.StatusNotFound)
	assert.Equal(t, []string{"draft"}, annotationNames(t, client, bucket, "doc", aws.ToString(second.VersionId)))

	_, err = client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(bucket), Key: aws.String("doc"), VersionId: first.VersionId})
	require.NoError(t, err)
	_, err = client.ListObjectAnnotations(ctx, &s3.ListObjectAnnotationsInput{Bucket: aws.String(bucket), Key: aws.String("doc"), VersionId: first.VersionId})
	requireS3ErrorStatus(t, err, "NoSuchVersion", http.StatusNotFound)
	restored, err := client.CopyObject(ctx, &s3.CopyObjectInput{Bucket: aws.String(bucket), Key: aws.String("doc"),
		CopySource: aws.String(bucket + "/doc?versionId=" + aws.ToString(second.VersionId))})
	require.NoError(t, err)
	assert.Equal(t, []string{"draft"}, annotationNames(t, client, bucket, "doc", aws.ToString(restored.VersionId)))
}

// TestS3_ObjectAnnotationsUnderObjectLock: a version under retention or a
// legal hold takes no annotation changes, bypassing governance retention
// included, while a new version of the same key does.
func TestS3_ObjectAnnotationsUnderObjectLock(t *testing.T) {
	t.Parallel()
	client := s3Client()
	bucket := uniquename.New("sdk-annotation-lock")
	_, err := client.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket), ObjectLockEnabledForBucket: aws.Bool(true)})
	require.NoError(t, err)
	bypass := func(o *s3.Options) {
		o.APIOptions = append(o.APIOptions, smithyhttp.AddHeaderValue("x-amz-bypass-governance-retention", "true"))
	}
	put := func(key string, optFns ...func(*s3.Options)) error {
		_, err := client.PutObjectAnnotation(ctx, &s3.PutObjectAnnotationInput{Bucket: aws.String(bucket), Key: aws.String(key),
			AnnotationName: aws.String("label"), AnnotationPayload: strings.NewReader("y")}, optFns...)
		return err
	}
	remove := func(key string, optFns ...func(*s3.Options)) error {
		_, err := client.DeleteObjectAnnotation(ctx, &s3.DeleteObjectAnnotationInput{Bucket: aws.String(bucket), Key: aws.String(key),
			AnnotationName: aws.String("label")}, optFns...)
		return err
	}

	_, err = client.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("governed"), Body: strings.NewReader("g"),
		ChecksumAlgorithm: s3types.ChecksumAlgorithmCrc32})
	require.NoError(t, err)
	annotate(t, client, bucket, "governed", "label", "x")
	_, err = client.PutObjectRetention(ctx, &s3.PutObjectRetentionInput{Bucket: aws.String(bucket), Key: aws.String("governed"),
		Retention:         &s3types.ObjectLockRetention{Mode: s3types.ObjectLockRetentionModeGovernance, RetainUntilDate: aws.Time(thirtyDays(time.Now()))},
		ChecksumAlgorithm: s3types.ChecksumAlgorithmCrc32})
	require.NoError(t, err)
	requireS3ErrorStatus(t, put("governed"), "AccessDenied", http.StatusForbidden)
	requireS3ErrorStatus(t, put("governed", bypass), "AccessDenied", http.StatusForbidden)
	requireS3ErrorStatus(t, remove("governed", bypass), "AccessDenied", http.StatusForbidden)
	assert.Equal(t, []string{"label"}, annotationNames(t, client, bucket, "governed", ""))

	_, err = client.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("governed"), Body: strings.NewReader("g2"),
		ChecksumAlgorithm: s3types.ChecksumAlgorithmCrc32})
	require.NoError(t, err)
	require.NoError(t, put("governed"))
	require.NoError(t, remove("governed"))

	_, err = client.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("held"), Body: strings.NewReader("h"),
		ObjectLockLegalHoldStatus: s3types.ObjectLockLegalHoldStatusOn, ChecksumAlgorithm: s3types.ChecksumAlgorithmCrc32})
	require.NoError(t, err)
	requireS3ErrorStatus(t, put("held"), "AccessDenied", http.StatusForbidden)
	assert.Empty(t, annotationNames(t, client, bucket, "held", ""))
}

// TestS3_CopyObjectAnnotationsAndChecksum: CopyObject carries the source's
// annotations unless its annotation directive is EXCLUDE, and checksums the
// copy with the source's algorithm or the one the request names, which then
// applies to the copied annotations too.
func TestS3_CopyObjectAnnotationsAndChecksum(t *testing.T) {
	t.Parallel()
	client := s3Client()
	bucket := uniquename.New("sdk-annotation-copy")
	_, err := client.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket)})
	require.NoError(t, err)
	source, err := client.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("source"),
		Body: strings.NewReader("annotated contents"), ChecksumAlgorithm: s3types.ChecksumAlgorithmSha256})
	require.NoError(t, err)
	annotate(t, client, bucket, "source", "alpha", "first", func(in *s3.PutObjectAnnotationInput) {
		in.ChecksumAlgorithm = s3types.ChecksumAlgorithmSha1
	})
	annotate(t, client, bucket, "source", "beta", "second")

	copied, err := client.CopyObject(ctx, &s3.CopyObjectInput{Bucket: aws.String(bucket), Key: aws.String("kept"),
		CopySource: aws.String(bucket + "/source")})
	require.NoError(t, err)
	assert.Equal(t, aws.ToString(source.ChecksumSHA256), aws.ToString(copied.CopyObjectResult.ChecksumSHA256))
	assert.Equal(t, s3types.ChecksumTypeFullObject, copied.CopyObjectResult.ChecksumType)
	assert.Equal(t, []string{"alpha", "beta"}, annotationNames(t, client, bucket, "kept", ""))
	alpha, err := client.GetObjectAnnotation(ctx, &s3.GetObjectAnnotationInput{Bucket: aws.String(bucket), Key: aws.String("kept"),
		AnnotationName: aws.String("alpha"), ChecksumMode: s3types.ChecksumModeEnabled})
	require.NoError(t, err)
	assert.NotEmpty(t, aws.ToString(alpha.ChecksumSHA1))
	_, _ = io.Copy(io.Discard, alpha.AnnotationPayload)

	_, err = client.CopyObject(ctx, &s3.CopyObjectInput{Bucket: aws.String(bucket), Key: aws.String("bare"),
		CopySource: aws.String(bucket + "/source"), AnnotationDirective: s3types.AnnotationDirectiveExclude})
	require.NoError(t, err)
	assert.Empty(t, annotationNames(t, client, bucket, "bare", ""))

	rehashed, err := client.CopyObject(ctx, &s3.CopyObjectInput{Bucket: aws.String(bucket), Key: aws.String("rehashed"),
		CopySource: aws.String(bucket + "/source"), ChecksumAlgorithm: s3types.ChecksumAlgorithmCrc32c})
	require.NoError(t, err)
	assert.NotEmpty(t, aws.ToString(rehashed.CopyObjectResult.ChecksumCRC32C))
	head, err := client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: aws.String("rehashed"), ChecksumMode: s3types.ChecksumModeEnabled})
	require.NoError(t, err)
	assert.Equal(t, aws.ToString(rehashed.CopyObjectResult.ChecksumCRC32C), aws.ToString(head.ChecksumCRC32C))
	for _, name := range []string{"alpha", "beta"} {
		got, err := client.GetObjectAnnotation(ctx, &s3.GetObjectAnnotationInput{Bucket: aws.String(bucket), Key: aws.String("rehashed"),
			AnnotationName: aws.String(name), ChecksumMode: s3types.ChecksumModeEnabled})
		require.NoError(t, err)
		assert.NotEmpty(t, aws.ToString(got.ChecksumCRC32C), name)
		_, err = io.Copy(io.Discard, got.AnnotationPayload)
		require.NoError(t, err, "the SDK validates the payload against the CRC32C S3 answers")
	}

	_, err = client.CopyObject(ctx, &s3.CopyObjectInput{Bucket: aws.String(bucket), Key: aws.String("odd"),
		CopySource: aws.String(bucket + "/source"), AnnotationDirective: "MOVE"})
	requireS3ErrorStatus(t, err, "InvalidArgument", http.StatusBadRequest)
	var notFound *s3types.NotFound
	_, err = client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: aws.String("odd")})
	assert.True(t, errors.As(err, &notFound), "a refused copy writes nothing: %v", err)
}

func mustHead(t *testing.T, client *s3.Client, bucket, key string) *s3.HeadObjectOutput {
	t.Helper()
	head, err := client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: aws.String(key)})
	require.NoError(t, err)
	return head
}
