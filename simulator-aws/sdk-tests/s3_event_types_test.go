package aws_sdk_test

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type s3ActivityRecord struct {
	EventName string `json:"eventName"`
	S3        struct {
		Object struct {
			Key                 string `json:"key"`
			HasObjectAnnotation *bool  `json:"hasObjectAnnotation"`
		} `json:"object"`
	} `json:"s3"`
	ObjectAnnotation *struct {
		Name string `json:"name"`
		Size *int   `json:"size"`
		ETag string `json:"eTag"`
	} `json:"objectAnnotation"`
	MultipartUploadEventData *struct {
		UploadID   string `json:"uploadId"`
		PartNumber int    `json:"partNumber"`
		PartSize   int64  `json:"partSize"`
		PartETag   string `json:"partETag"`
	} `json:"multipartUploadEventData"`
}

// TestS3_EventNotification_ObjectActivityEvents subscribes a queue to the
// tagging, ACL, retention, annotation, multipart upload and restore event
// types notification-how-to-event-types-and-destinations lists and drives
// each through its operation. A PutObjectAcl that leaves the grants as they
// were, and a DeleteObjectTagging of an object without tags, send nothing.
func TestS3_EventNotification_ObjectActivityEvents(t *testing.T) {
	t.Parallel()
	c := s3Client()
	bucket := uniquename.New("evt-activity")
	_, err := c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket), ObjectLockEnabledForBucket: aws.Bool(true),
		ObjectOwnership: s3types.ObjectOwnershipObjectWriter})
	require.NoError(t, err)
	s3AllowPublicAccess(t, c, bucket)
	url := s3NotifiedQueue(t, bucket, func(queueARN string) *s3types.NotificationConfiguration {
		return &s3types.NotificationConfiguration{QueueConfigurations: []s3types.QueueConfiguration{{
			QueueArn: aws.String(queueARN),
			Events: []s3types.Event{"s3:ObjectTagging:*", "s3:ObjectAcl:Put", "s3:ObjectRetention:Put",
				"s3:ObjectAnnotation:*", "s3:MultipartUpload:*", "s3:ObjectRestore:*", "s3:ObjectCreated:Copy"},
		}}}
	})

	put, err := c.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("doc"), Body: bytes.NewReader([]byte("document"))})
	require.NoError(t, err)
	_, err = c.DeleteObjectTagging(ctx, &s3.DeleteObjectTaggingInput{Bucket: aws.String(bucket), Key: aws.String("doc")})
	require.NoError(t, err)
	_, err = c.PutObjectTagging(ctx, &s3.PutObjectTaggingInput{Bucket: aws.String(bucket), Key: aws.String("doc"),
		Tagging: &s3types.Tagging{TagSet: []s3types.Tag{{Key: aws.String("stage"), Value: aws.String("draft")}}}})
	require.NoError(t, err)
	_, err = c.DeleteObjectTagging(ctx, &s3.DeleteObjectTaggingInput{Bucket: aws.String(bucket), Key: aws.String("doc")})
	require.NoError(t, err)
	for _, acl := range []s3types.ObjectCannedACL{s3types.ObjectCannedACLPrivate, s3types.ObjectCannedACLPublicRead, s3types.ObjectCannedACLPublicRead} {
		_, err = c.PutObjectAcl(ctx, &s3.PutObjectAclInput{Bucket: aws.String(bucket), Key: aws.String("doc"), ACL: acl})
		require.NoError(t, err)
	}
	annotate(t, c, bucket, "doc", "review", `{"state":"open"}`)
	_, err = c.CopyObject(ctx, &s3.CopyObjectInput{Bucket: aws.String(bucket), Key: aws.String("copy"), CopySource: aws.String(bucket + "/doc")})
	require.NoError(t, err)
	_, err = c.DeleteObjectAnnotation(ctx, &s3.DeleteObjectAnnotationInput{Bucket: aws.String(bucket), Key: aws.String("doc"), AnnotationName: aws.String("review")})
	require.NoError(t, err)
	_, err = c.PutObjectRetention(ctx, &s3.PutObjectRetentionInput{Bucket: aws.String(bucket), Key: aws.String("doc"),
		Retention: &s3types.ObjectLockRetention{Mode: s3types.ObjectLockRetentionModeGovernance, RetainUntilDate: aws.Time(time.Now().Add(time.Hour))}})
	require.NoError(t, err)

	upload, err := c.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{Bucket: aws.String(bucket), Key: aws.String("parts")})
	require.NoError(t, err)
	part, err := c.UploadPart(ctx, &s3.UploadPartInput{Bucket: aws.String(bucket), Key: aws.String("parts"), UploadId: upload.UploadId,
		PartNumber: aws.Int32(1), Body: bytes.NewReader([]byte("part"))})
	require.NoError(t, err)
	copied, err := c.UploadPartCopy(ctx, &s3.UploadPartCopyInput{Bucket: aws.String(bucket), Key: aws.String("parts"), UploadId: upload.UploadId,
		PartNumber: aws.Int32(2), CopySource: aws.String(bucket + "/doc?versionId=" + aws.ToString(put.VersionId))})
	require.NoError(t, err)
	_, err = c.AbortMultipartUpload(ctx, &s3.AbortMultipartUploadInput{Bucket: aws.String(bucket), Key: aws.String("parts"), UploadId: upload.UploadId})
	require.NoError(t, err)

	_, err = c.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("cold"), Body: bytes.NewReader([]byte("cold")),
		StorageClass: s3types.StorageClassGlacier})
	require.NoError(t, err)
	_, err = c.RestoreObject(ctx, &s3.RestoreObjectInput{Bucket: aws.String(bucket), Key: aws.String("cold"),
		RestoreRequest: &s3types.RestoreRequest{Days: aws.Int32(1)}})
	require.NoError(t, err)

	want := []string{
		"ObjectTagging:Put doc", "ObjectTagging:Delete doc", "ObjectAcl:Put doc", "ObjectRetention:Put doc",
		"ObjectAnnotation:Put doc", "ObjectCreated:Copy copy", "ObjectAnnotation:Delete doc",
		"MultipartUpload:PartUploaded parts", "MultipartUpload:PartCopied parts", "MultipartUpload:Aborted parts",
		"ObjectRestore:Post cold", "ObjectRestore:Completed cold",
	}
	records := map[string]s3ActivityRecord{}
	for len(records) < len(want) {
		body, ok := receiveOne(t, sqsClient(), url, 20)
		require.True(t, ok, "every operation notifies; got %v", records)
		var envelope struct {
			Records []s3ActivityRecord `json:"Records"`
		}
		require.NoError(t, json.Unmarshal([]byte(body), &envelope))
		require.Len(t, envelope.Records, 1)
		rec := envelope.Records[0]
		name := rec.EventName + " " + rec.S3.Object.Key
		require.NotContains(t, records, name, "each operation notifies once")
		records[name] = rec
	}
	assert.ElementsMatch(t, want, func() []string {
		names := make([]string, 0, len(records))
		for name := range records {
			names = append(names, name)
		}
		return names
	}())
	_, extra := receiveOne(t, sqsClient(), url, 1)
	assert.False(t, extra, "an unchanged ACL and a delete of absent tags send nothing")

	hasAnnotation := records["ObjectCreated:Copy copy"].S3.Object.HasObjectAnnotation
	require.NotNil(t, hasAnnotation, "a copy's object block says whether the copy has annotations")
	assert.True(t, *hasAnnotation, "the copied object has an annotation")
	annotated := records["ObjectAnnotation:Put doc"].ObjectAnnotation
	require.NotNil(t, annotated)
	assert.Equal(t, "review", annotated.Name)
	require.NotNil(t, annotated.Size)
	assert.Equal(t, len(`{"state":"open"}`), *annotated.Size)
	assert.NotEmpty(t, annotated.ETag)
	removed := records["ObjectAnnotation:Delete doc"].ObjectAnnotation
	require.NotNil(t, removed)
	assert.Equal(t, "review", removed.Name)
	assert.Nil(t, removed.Size, "a delete names the annotation only")
	uploaded := records["MultipartUpload:PartUploaded parts"].MultipartUploadEventData
	require.NotNil(t, uploaded)
	assert.Equal(t, aws.ToString(upload.UploadId), uploaded.UploadID)
	assert.Equal(t, 1, uploaded.PartNumber)
	assert.Equal(t, int64(4), uploaded.PartSize)
	assert.Equal(t, aws.ToString(part.ETag), `"`+uploaded.PartETag+`"`)
	partCopied := records["MultipartUpload:PartCopied parts"].MultipartUploadEventData
	require.NotNil(t, partCopied)
	assert.Equal(t, 2, partCopied.PartNumber)
	assert.Equal(t, int64(len("document")), partCopied.PartSize)
	assert.Equal(t, aws.ToString(copied.CopyPartResult.ETag), `"`+partCopied.PartETag+`"`)
	aborted := records["MultipartUpload:Aborted parts"].MultipartUploadEventData
	require.NotNil(t, aborted)
	assert.Equal(t, aws.ToString(upload.UploadId), aborted.UploadID)
}
