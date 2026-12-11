package aws_sdk_test

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/eventbridge"
	ebtypes "github.com/aws/aws-sdk-go-v2/service/eventbridge/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type s3EventBridgeEvent struct {
	DetailType string   `json:"detail-type"`
	Source     string   `json:"source"`
	Account    string   `json:"account"`
	Resources  []string `json:"resources"`
	Detail     struct {
		Version      string `json:"version"`
		EventVersion string `json:"event-version"`
		Bucket       struct {
			Name string `json:"name"`
		} `json:"bucket"`
		Object struct {
			Key                 string `json:"key"`
			Size                *int64 `json:"size"`
			ETag                string `json:"etag"`
			VersionID           string `json:"version-id"`
			Sequencer           string `json:"sequencer"`
			HasObjectAnnotation *bool  `json:"has-object-annotation"`
		} `json:"object"`
		RequestID          string `json:"request-id"`
		Requester          string `json:"requester"`
		SourceIPAddress    string `json:"source-ip-address"`
		Reason             string `json:"reason"`
		DeletionType       string `json:"deletion-type"`
		SourceStorageClass string `json:"source-storage-class"`
		RestoreExpiryTime  string `json:"restore-expiry-time"`
		ObjectAnnotation   *struct {
			Name string `json:"name"`
			Size *int   `json:"size"`
			ETag string `json:"etag"`
		} `json:"object-annotation"`
		MultipartUploadEventData *struct {
			UploadID   string `json:"upload-id"`
			PartNumber int    `json:"part-number"`
		} `json:"multipart-upload-event-data"`
		ObjectRetentionEventData *struct {
			Mode            string `json:"mode"`
			RetainUntilDate string `json:"retain-until-date"`
		} `json:"object-retention-event-data"`
	} `json:"detail"`
}

// TestS3_EventBridge_DeliversEveryEventType turns Amazon EventBridge on for a
// bucket and routes the default bus's aws.s3 events for it to a queue. With
// no event type chosen, each write, delete, tag, ACL, annotation, retention,
// multipart and restore change arrives under the detail type
// ev-mapping-troubleshooting gives it, shaped as ev-events prints.
func TestS3_EventBridge_DeliversEveryEventType(t *testing.T) {
	t.Parallel()
	c := s3Client()
	eb := eventbridgeClient()
	sqsc := sqsClient()
	bucket := uniquename.New("s3-eb-events")
	_, err := c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket), ObjectLockEnabledForBucket: aws.Bool(true),
		ObjectOwnership: s3types.ObjectOwnershipObjectWriter})
	require.NoError(t, err)
	s3AllowPublicAccess(t, c, bucket)

	rule := uniquename.New("s3-eb-rule")
	pattern, err := json.Marshal(map[string]any{"source": []string{"aws.s3"}, "detail": map[string]any{"bucket": map[string]any{"name": []string{bucket}}}})
	require.NoError(t, err)
	created, err := eb.PutRule(ctx, &eventbridge.PutRuleInput{Name: aws.String(rule), EventPattern: aws.String(string(pattern))})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = eb.RemoveTargets(ctx, &eventbridge.RemoveTargetsInput{Rule: aws.String(rule), Ids: []string{"queue"}})
		_, _ = eb.DeleteRule(ctx, &eventbridge.DeleteRuleInput{Name: aws.String(rule)})
	})
	queueURL, queueARN := queueArnAndURL(t, sqsc, "s3-eb-q")
	setEBQueuePolicy(t, sqsc, aws.String(queueURL), queueARN, aws.ToString(created.RuleArn))
	_, err = eb.PutTargets(ctx, &eventbridge.PutTargetsInput{Rule: aws.String(rule), Targets: []ebtypes.Target{{Id: aws.String("queue"), Arn: aws.String(queueARN)}}})
	require.NoError(t, err)

	_, err = c.PutBucketNotificationConfiguration(ctx, &s3.PutBucketNotificationConfigurationInput{Bucket: aws.String(bucket),
		NotificationConfiguration: &s3types.NotificationConfiguration{EventBridgeConfiguration: &s3types.EventBridgeConfiguration{}}})
	require.NoError(t, err)
	stored, err := c.GetBucketNotificationConfiguration(ctx, &s3.GetBucketNotificationConfigurationInput{Bucket: aws.String(bucket)})
	require.NoError(t, err)
	require.NotNil(t, stored.EventBridgeConfiguration, "the bucket reports EventBridge on")

	put, err := c.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("docs/report-1.txt"), Body: bytes.NewReader([]byte("report"))})
	require.NoError(t, err)
	key := "docs/report-1.txt"
	_, err = c.PutObjectTagging(ctx, &s3.PutObjectTaggingInput{Bucket: aws.String(bucket), Key: aws.String(key),
		Tagging: &s3types.Tagging{TagSet: []s3types.Tag{{Key: aws.String("stage"), Value: aws.String("draft")}}}})
	require.NoError(t, err)
	_, err = c.DeleteObjectTagging(ctx, &s3.DeleteObjectTaggingInput{Bucket: aws.String(bucket), Key: aws.String(key)})
	require.NoError(t, err)
	_, err = c.PutObjectAcl(ctx, &s3.PutObjectAclInput{Bucket: aws.String(bucket), Key: aws.String(key), ACL: s3types.ObjectCannedACLPublicRead})
	require.NoError(t, err)
	annotate(t, c, bucket, key, "review", `{"state":"open"}`)
	copyOut, err := c.CopyObject(ctx, &s3.CopyObjectInput{Bucket: aws.String(bucket), Key: aws.String("copy"), CopySource: aws.String(bucket + "/docs/report-1.txt")})
	require.NoError(t, err)
	_, err = c.DeleteObjectAnnotation(ctx, &s3.DeleteObjectAnnotationInput{Bucket: aws.String(bucket), Key: aws.String(key), AnnotationName: aws.String("review")})
	require.NoError(t, err)
	_, err = c.PutObjectRetention(ctx, &s3.PutObjectRetentionInput{Bucket: aws.String(bucket), Key: aws.String(key),
		Retention: &s3types.ObjectLockRetention{Mode: s3types.ObjectLockRetentionModeGovernance, RetainUntilDate: aws.Time(time.Now().Add(time.Hour))}})
	require.NoError(t, err)

	upload, err := c.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{Bucket: aws.String(bucket), Key: aws.String("parts")})
	require.NoError(t, err)
	part, err := c.UploadPart(ctx, &s3.UploadPartInput{Bucket: aws.String(bucket), Key: aws.String("parts"), UploadId: upload.UploadId,
		PartNumber: aws.Int32(1), Body: bytes.NewReader([]byte("part"))})
	require.NoError(t, err)
	_, err = c.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{Bucket: aws.String(bucket), Key: aws.String("parts"), UploadId: upload.UploadId,
		MultipartUpload: &s3types.CompletedMultipartUpload{Parts: []s3types.CompletedPart{{ETag: part.ETag, PartNumber: aws.Int32(1)}}}})
	require.NoError(t, err)
	aborted, err := c.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{Bucket: aws.String(bucket), Key: aws.String("abandoned")})
	require.NoError(t, err)
	_, err = c.AbortMultipartUpload(ctx, &s3.AbortMultipartUploadInput{Bucket: aws.String(bucket), Key: aws.String("abandoned"), UploadId: aborted.UploadId})
	require.NoError(t, err)

	_, err = c.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("cold"), Body: bytes.NewReader([]byte("cold")),
		StorageClass: s3types.StorageClassGlacier})
	require.NoError(t, err)
	_, err = c.RestoreObject(ctx, &s3.RestoreObjectInput{Bucket: aws.String(bucket), Key: aws.String("cold"),
		RestoreRequest: &s3types.RestoreRequest{Days: aws.Int32(1)}})
	require.NoError(t, err)

	marker, err := c.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(bucket), Key: aws.String("copy")})
	require.NoError(t, err)
	_, err = c.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(bucket), Key: aws.String("copy"), VersionId: copyOut.VersionId})
	require.NoError(t, err)

	want := []string{
		"Object Created PutObject " + key, "Object Tags Added " + key, "Object Tags Deleted " + key, "Object ACL Updated " + key,
		"Object Annotation Created PutObjectAnnotation " + key, "Object Created CopyObject copy",
		"Object Annotation Removed DeleteObjectAnnotation " + key, "Object Retention Updated " + key,
		"Object Multipart Upload Part Created UploadPart parts", "Object Created CompleteMultipartUpload parts",
		"Object Multipart Upload Aborted abandoned", "Object Created PutObject cold",
		"Object Restore Initiated cold", "Object Restore Completed cold",
		"Object Deleted DeleteObject copy Delete Marker Created", "Object Deleted DeleteObject copy Permanently Deleted",
	}
	events := map[string]s3EventBridgeEvent{}
	for len(events) < len(want) {
		body, ok := receiveOne(t, sqsc, queueURL, 20)
		require.True(t, ok, "EventBridge delivers every event; got %v", events)
		var event s3EventBridgeEvent
		require.NoError(t, json.Unmarshal([]byte(body), &event))
		name := event.DetailType
		if event.Detail.Reason != "" {
			name += " " + event.Detail.Reason
		}
		name += " " + event.Detail.Object.Key
		if event.Detail.DeletionType != "" {
			name += " " + event.Detail.DeletionType
		}
		require.NotContains(t, events, name, "each operation sends one event")
		events[name] = event
	}
	assert.ElementsMatch(t, want, func() []string {
		names := make([]string, 0, len(events))
		for name := range events {
			names = append(names, name)
		}
		return names
	}())

	identity, err := stsClient().GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
	require.NoError(t, err)
	created1 := events["Object Created PutObject "+key]
	assert.Equal(t, "aws.s3", created1.Source)
	assert.Equal(t, aws.ToString(identity.Account), created1.Account)
	assert.Equal(t, []string{"arn:aws:s3:::" + bucket}, created1.Resources)
	assert.Equal(t, "0", created1.Detail.Version)
	assert.Equal(t, "1.3", created1.Detail.EventVersion)
	assert.Equal(t, bucket, created1.Detail.Bucket.Name)
	require.NotNil(t, created1.Detail.Object.Size)
	assert.EqualValues(t, len("report"), *created1.Detail.Object.Size)
	assert.Equal(t, aws.ToString(put.ETag), `"`+created1.Detail.Object.ETag+`"`)
	assert.Equal(t, aws.ToString(put.VersionId), created1.Detail.Object.VersionID)
	assert.NotEmpty(t, created1.Detail.Object.Sequencer)
	assert.NotEmpty(t, created1.Detail.RequestID)
	assert.Equal(t, aws.ToString(identity.Account), created1.Detail.Requester, "the requester is the caller's account")
	assert.NotEmpty(t, created1.Detail.SourceIPAddress)

	copied := events["Object Created CopyObject copy"]
	require.NotNil(t, copied.Detail.Object.HasObjectAnnotation)
	assert.True(t, *copied.Detail.Object.HasObjectAnnotation, "the copied object has an annotation")

	annotated := events["Object Annotation Created PutObjectAnnotation "+key].Detail.ObjectAnnotation
	require.NotNil(t, annotated)
	assert.Equal(t, "review", annotated.Name)
	require.NotNil(t, annotated.Size)
	assert.Equal(t, len(`{"state":"open"}`), *annotated.Size)
	assert.NotEmpty(t, annotated.ETag)
	removed := events["Object Annotation Removed DeleteObjectAnnotation "+key].Detail.ObjectAnnotation
	require.NotNil(t, removed)
	assert.Equal(t, "review", removed.Name)
	assert.Nil(t, removed.Size, "a removed annotation names itself only")

	retention := events["Object Retention Updated "+key].Detail.ObjectRetentionEventData
	require.NotNil(t, retention)
	assert.Equal(t, "GOVERNANCE", retention.Mode)
	assert.NotEmpty(t, retention.RetainUntilDate)

	partCreated := events["Object Multipart Upload Part Created UploadPart parts"].Detail.MultipartUploadEventData
	require.NotNil(t, partCreated)
	assert.Equal(t, aws.ToString(upload.UploadId), partCreated.UploadID)
	assert.Equal(t, 1, partCreated.PartNumber)
	completed := events["Object Created CompleteMultipartUpload parts"].Detail.MultipartUploadEventData
	require.NotNil(t, completed)
	assert.Equal(t, aws.ToString(upload.UploadId), completed.UploadID)
	abort := events["Object Multipart Upload Aborted abandoned"].Detail.MultipartUploadEventData
	require.NotNil(t, abort)
	assert.Equal(t, aws.ToString(aborted.UploadId), abort.UploadID)

	initiated := events["Object Restore Initiated cold"]
	assert.Equal(t, "GLACIER", initiated.Detail.SourceStorageClass)
	restored := events["Object Restore Completed cold"]
	assert.Equal(t, "GLACIER", restored.Detail.SourceStorageClass)
	assert.Equal(t, "s3.amazonaws.com", restored.Detail.Requester, "Amazon S3 completes the restore itself")
	assert.Empty(t, restored.Detail.SourceIPAddress)
	expiry, err := time.Parse(time.RFC3339, restored.Detail.RestoreExpiryTime)
	require.NoError(t, err)
	assert.True(t, expiry.After(time.Now()), "the restored copy expires after its day")

	markerEvent := events["Object Deleted DeleteObject copy Delete Marker Created"]
	assert.Equal(t, aws.ToString(marker.VersionId), markerEvent.Detail.Object.VersionID)
	assert.Equal(t, "d41d8cd98f00b204e9800998ecf8427e", markerEvent.Detail.Object.ETag)
	permanent := events["Object Deleted DeleteObject copy Permanently Deleted"]
	assert.Equal(t, aws.ToString(copyOut.VersionId), permanent.Detail.Object.VersionID)
	assert.Empty(t, permanent.Detail.Object.ETag, "a permanent delete names no etag")
	assert.Nil(t, permanent.Detail.Object.Size)
}
