package aws_sdk_test

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func requireS3Error(t *testing.T, err error, code string, status int) {
	t.Helper()
	var apiErr smithy.APIError
	require.True(t, errors.As(err, &apiErr), "%v", err)
	assert.Equal(t, code, apiErr.ErrorCode())
	var responseErr interface{ HTTPStatusCode() int }
	require.True(t, errors.As(err, &responseErr))
	assert.Equal(t, status, responseErr.HTTPStatusCode())
}

// TestS3_ObjectSystemMetadata: PutObject keeps Cache-Control,
// Content-Disposition, Content-Encoding, Content-Language, Expires and the
// website redirect location, GetObject and HeadObject answer them, and a
// signed GetObject's response-* parameters override them in its response.
func TestS3_ObjectSystemMetadata(t *testing.T) {
	t.Parallel()
	c := s3Client()
	bucket := uniquename.New("s3-system-metadata")
	s3CreateBucket(t, c, bucket)
	expires := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	_, err := c.PutObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String(bucket), Key: aws.String("page.html"), Body: strings.NewReader("<p>page</p>"),
		ContentType: aws.String("text/html"), CacheControl: aws.String("max-age=300"),
		ContentDisposition: aws.String(`attachment; filename="page.html"`), ContentEncoding: aws.String("identity"),
		ContentLanguage: aws.String("en-GB"), Expires: aws.Time(expires),
		WebsiteRedirectLocation: aws.String("/other.html"),
	})
	require.NoError(t, err)

	head, err := c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: aws.String("page.html")})
	require.NoError(t, err)
	assert.Equal(t, "max-age=300", aws.ToString(head.CacheControl))
	assert.Equal(t, `attachment; filename="page.html"`, aws.ToString(head.ContentDisposition))
	assert.Equal(t, "identity", aws.ToString(head.ContentEncoding))
	assert.Equal(t, "en-GB", aws.ToString(head.ContentLanguage))
	assert.Equal(t, expires.Format(http.TimeFormat), aws.ToString(head.ExpiresString))
	assert.Equal(t, "/other.html", aws.ToString(head.WebsiteRedirectLocation))

	got, err := c.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(bucket), Key: aws.String("page.html"),
		ResponseCacheControl: aws.String("no-store"), ResponseContentType: aws.String("text/plain"),
		ResponseContentDisposition: aws.String("inline"),
	})
	require.NoError(t, err)
	_ = got.Body.Close()
	assert.Equal(t, "no-store", aws.ToString(got.CacheControl))
	assert.Equal(t, "text/plain", aws.ToString(got.ContentType))
	assert.Equal(t, "inline", aws.ToString(got.ContentDisposition))
	assert.Equal(t, "en-GB", aws.ToString(got.ContentLanguage), "a header no parameter overrides keeps the object's value")
}

// TestS3_ResponseOverridesNeedASignedRequest: an anonymous GetObject the
// bucket policy admits may not carry response-* parameters.
func TestS3_ResponseOverridesNeedASignedRequest(t *testing.T) {
	t.Parallel()
	owner := s3Client()
	bucket := uniquename.New("s3-anonymous-overrides")
	s3CreateBucket(t, owner, bucket)
	s3AllowPublicAccess(t, owner, bucket)
	_, err := owner.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("public.txt"), Body: strings.NewReader("public")})
	require.NoError(t, err)
	_, err = owner.PutBucketPolicy(ctx, &s3.PutBucketPolicyInput{Bucket: aws.String(bucket), Policy: aws.String(`{
		"Version": "2012-10-17",
		"Statement": [{"Effect": "Allow", "Principal": "*", "Action": "s3:GetObject", "Resource": "arn:aws:s3:::` + bucket + `/*"}]
	}`)})
	require.NoError(t, err)

	anonymous := s3AnonymousClient()
	read, err := anonymous.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(bucket), Key: aws.String("public.txt")})
	require.NoError(t, err)
	_ = read.Body.Close()
	_, err = anonymous.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(bucket), Key: aws.String("public.txt"),
		ResponseContentType: aws.String("text/html")})
	require.Error(t, err)
	requireS3Error(t, err, "InvalidRequest", http.StatusBadRequest)
}

// TestS3_CopyObjectDirectives: the COPY directives, the defaults, carry the
// source's system metadata and tags to the copy but not its website redirect
// location; REPLACE takes both from the request.
func TestS3_CopyObjectDirectives(t *testing.T) {
	t.Parallel()
	c := s3Client()
	bucket := uniquename.New("s3-copy-directives")
	s3CreateBucket(t, c, bucket)
	_, err := c.PutObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String(bucket), Key: aws.String("source"), Body: strings.NewReader("data"),
		CacheControl: aws.String("max-age=60"), ContentLanguage: aws.String("fr"),
		WebsiteRedirectLocation: aws.String("/elsewhere"), Tagging: aws.String("team=data&tier=gold"),
	})
	require.NoError(t, err)

	_, err = c.CopyObject(ctx, &s3.CopyObjectInput{Bucket: aws.String(bucket), Key: aws.String("copied"), CopySource: aws.String(bucket + "/source")})
	require.NoError(t, err)
	head, err := c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: aws.String("copied")})
	require.NoError(t, err)
	assert.Equal(t, "max-age=60", aws.ToString(head.CacheControl))
	assert.Equal(t, "fr", aws.ToString(head.ContentLanguage))
	assert.Nil(t, head.WebsiteRedirectLocation, "the website redirect location is not copied")
	tags, err := c.GetObjectTagging(ctx, &s3.GetObjectTaggingInput{Bucket: aws.String(bucket), Key: aws.String("copied")})
	require.NoError(t, err)
	assert.ElementsMatch(t, []s3types.Tag{{Key: aws.String("team"), Value: aws.String("data")}, {Key: aws.String("tier"), Value: aws.String("gold")}}, tags.TagSet)

	_, err = c.CopyObject(ctx, &s3.CopyObjectInput{
		Bucket: aws.String(bucket), Key: aws.String("replaced"), CopySource: aws.String(bucket + "/source"),
		MetadataDirective: s3types.MetadataDirectiveReplace, CacheControl: aws.String("no-cache"),
		TaggingDirective: s3types.TaggingDirectiveReplace, Tagging: aws.String("stage=copy"),
		WebsiteRedirectLocation: aws.String("/kept"),
	})
	require.NoError(t, err)
	head, err = c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: aws.String("replaced")})
	require.NoError(t, err)
	assert.Equal(t, "no-cache", aws.ToString(head.CacheControl))
	assert.Nil(t, head.ContentLanguage, "REPLACE drops what the request does not set")
	assert.Equal(t, "/kept", aws.ToString(head.WebsiteRedirectLocation))
	tags, err = c.GetObjectTagging(ctx, &s3.GetObjectTaggingInput{Bucket: aws.String(bucket), Key: aws.String("replaced")})
	require.NoError(t, err)
	assert.Equal(t, []s3types.Tag{{Key: aws.String("stage"), Value: aws.String("copy")}}, tags.TagSet)
}

// TestS3_CopySourceConditions: CopyObject copies only when its
// x-amz-copy-source-if-* conditions hold, an If-Match that holds outweighing
// a failing If-Unmodified-Since, and answers 412 otherwise.
func TestS3_CopySourceConditions(t *testing.T) {
	t.Parallel()
	c := s3Client()
	bucket := uniquename.New("s3-copy-conditions")
	s3CreateBucket(t, c, bucket)
	put, err := c.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("source"), Body: strings.NewReader("data")})
	require.NoError(t, err)
	copyInput := func(key string) *s3.CopyObjectInput {
		return &s3.CopyObjectInput{Bucket: aws.String(bucket), Key: aws.String(key), CopySource: aws.String(bucket + "/source")}
	}
	past := time.Now().Add(-24 * time.Hour)

	in := copyInput("mismatch")
	in.CopySourceIfMatch = aws.String(`"0123456789abcdef0123456789abcdef"`)
	_, err = c.CopyObject(ctx, in)
	requireS3Error(t, err, "PreconditionFailed", http.StatusPreconditionFailed)

	in = copyInput("unchanged")
	in.CopySourceIfNoneMatch = put.ETag
	in.CopySourceIfModifiedSince = aws.Time(past)
	_, err = c.CopyObject(ctx, in)
	requireS3Error(t, err, "PreconditionFailed", http.StatusPreconditionFailed)

	in = copyInput("matched")
	in.CopySourceIfMatch = put.ETag
	in.CopySourceIfUnmodifiedSince = aws.Time(past)
	_, err = c.CopyObject(ctx, in)
	require.NoError(t, err, "a holding If-Match outweighs a failing If-Unmodified-Since")
	got, err := c.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(bucket), Key: aws.String("matched")})
	require.NoError(t, err)
	body, err := io.ReadAll(got.Body)
	_ = got.Body.Close()
	require.NoError(t, err)
	assert.Equal(t, "data", string(body))
}

// TestS3_MultipartUploadKeepsSystemMetadataAndTags: the object a multipart
// upload completes takes the system metadata and tags CreateMultipartUpload
// named.
func TestS3_MultipartUploadKeepsSystemMetadataAndTags(t *testing.T) {
	t.Parallel()
	c := s3Client()
	bucket := uniquename.New("s3-multipart-metadata")
	s3CreateBucket(t, c, bucket)
	created, err := c.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{
		Bucket: aws.String(bucket), Key: aws.String("assembled"),
		ContentDisposition: aws.String("attachment"), Tagging: aws.String("origin=multipart"),
	})
	require.NoError(t, err)
	part, err := c.UploadPart(ctx, &s3.UploadPartInput{Bucket: aws.String(bucket), Key: aws.String("assembled"),
		UploadId: created.UploadId, PartNumber: aws.Int32(1), Body: strings.NewReader("only part")})
	require.NoError(t, err)
	_, err = c.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{Bucket: aws.String(bucket), Key: aws.String("assembled"),
		UploadId:        created.UploadId,
		MultipartUpload: &s3types.CompletedMultipartUpload{Parts: []s3types.CompletedPart{{ETag: part.ETag, PartNumber: aws.Int32(1)}}}})
	require.NoError(t, err)

	head, err := c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: aws.String("assembled")})
	require.NoError(t, err)
	assert.Equal(t, "attachment", aws.ToString(head.ContentDisposition))
	tags, err := c.GetObjectTagging(ctx, &s3.GetObjectTaggingInput{Bucket: aws.String(bucket), Key: aws.String("assembled")})
	require.NoError(t, err)
	assert.Equal(t, []s3types.Tag{{Key: aws.String("origin"), Value: aws.String("multipart")}}, tags.TagSet)
}
