package aws_sdk_test

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsmiddleware "github.com/aws/aws-sdk-go-v2/aws/middleware"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/aws/smithy-go/middleware"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type s3RequestRecord struct {
	EventVersion string `json:"eventVersion"`
	EventName    string `json:"eventName"`
	UserIdentity struct {
		PrincipalID string `json:"principalId"`
	} `json:"userIdentity"`
	RequestParameters struct {
		SourceIPAddress string `json:"sourceIPAddress"`
	} `json:"requestParameters"`
	ResponseElements struct {
		RequestID string `json:"x-amz-request-id"`
		HostID    string `json:"x-amz-id-2"`
	} `json:"responseElements"`
	S3 struct {
		Object struct {
			Key       string  `json:"key"`
			Sequencer *string `json:"sequencer"`
		} `json:"object"`
	} `json:"s3"`
	MultipartUploadEventData struct {
		UploadID string `json:"uploadId"`
	} `json:"multipartUploadEventData"`
	GlacierEventData *struct {
		RestoreEventData struct {
			LifecycleRestorationExpiryTime string `json:"lifecycleRestorationExpiryTime"`
			LifecycleRestoreStorageClass   string `json:"lifecycleRestoreStorageClass"`
		} `json:"restoreEventData"`
	} `json:"glacierEventData"`
	ObjectRetentionEventData *struct {
		Mode              string         `json:"mode"`
		RetainUntilDate   string         `json:"retainUntilDate"`
		EventHold         string         `json:"eventHold"`
		EventHoldDuration map[string]int `json:"eventHoldDuration"`
	} `json:"objectRetentionEventData"`
}

// s3ResponseIDs are the x-amz-request-id and x-amz-id-2 the SDK read from
// a response.
func s3ResponseIDs(t *testing.T, metadata middleware.Metadata) (string, string) {
	t.Helper()
	requestID, ok := awsmiddleware.GetRequestIDMetadata(metadata)
	require.True(t, ok, "Amazon S3 answers with x-amz-request-id")
	hostID, ok := s3.GetHostIDMetadata(metadata)
	require.True(t, ok, "Amazon S3 answers with x-amz-id-2")
	return requestID, hostID
}

// TestS3_EventNotification_RecordNamesTheRequest has an IAM user write, copy
// out of a multipart upload, set retention on and restore objects, and reads
// each event as s3-notification-content-structure lays it out: version 2.7,
// the user's unique ID, the caller's address, the x-amz-request-id and
// x-amz-id-2 the request was answered with, a URL-encoded key, a sequencer
// only for a write, and each event type's own event data.
func TestS3_EventNotification_RecordNamesTheRequest(t *testing.T) {
	t.Parallel()
	bucket := uniquename.New("evt-request")
	_, err := s3Client().CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket), ObjectLockEnabledForBucket: aws.Bool(true)})
	require.NoError(t, err)
	url := s3NotifiedQueue(t, bucket, func(queueARN string) *s3types.NotificationConfiguration {
		return &s3types.NotificationConfiguration{QueueConfigurations: []s3types.QueueConfiguration{{
			QueueArn: aws.String(queueARN),
			Events:   []s3types.Event{"s3:ObjectCreated:*", "s3:ObjectRetention:Put", "s3:ObjectRestore:Completed"},
		}}}
	})
	writerConfig := scopedCredentials(t, "evt-writer", "write",
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:*","Resource":"arn:aws:s3:::`+bucket+`/*"}]}`)
	writer := s3.NewFromConfig(writerConfig, simS3)
	identity, err := sts.NewFromConfig(writerConfig, func(o *sts.Options) {
		o.BaseEndpoint, o.HTTPClient = aws.String(baseURL), sdkHTTPClient
	}).GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
	require.NoError(t, err)

	put, err := writer.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("red flower/a=b.txt"),
		Body: bytes.NewReader([]byte("petals"))})
	require.NoError(t, err)
	putRequestID, putHostID := s3ResponseIDs(t, put.ResultMetadata)

	upload, err := writer.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{Bucket: aws.String(bucket), Key: aws.String("parts")})
	require.NoError(t, err)
	part, err := writer.UploadPart(ctx, &s3.UploadPartInput{Bucket: aws.String(bucket), Key: aws.String("parts"), UploadId: upload.UploadId,
		PartNumber: aws.Int32(1), Body: bytes.NewReader([]byte("part"))})
	require.NoError(t, err)
	_, err = writer.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{Bucket: aws.String(bucket), Key: aws.String("parts"),
		UploadId: upload.UploadId, MultipartUpload: &s3types.CompletedMultipartUpload{Parts: []s3types.CompletedPart{{PartNumber: aws.Int32(1), ETag: part.ETag}}}})
	require.NoError(t, err)

	retainUntil := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	_, err = writer.PutObjectRetention(ctx, &s3.PutObjectRetentionInput{Bucket: aws.String(bucket), Key: aws.String("parts"),
		Retention: &s3types.ObjectLockRetention{Mode: s3types.ObjectLockRetentionModeGovernance, RetainUntilDate: aws.Time(retainUntil)}})
	require.NoError(t, err)

	_, err = writer.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("cold"), Body: bytes.NewReader([]byte("cold")),
		StorageClass: s3types.StorageClassGlacier})
	require.NoError(t, err)
	_, err = writer.RestoreObject(ctx, &s3.RestoreObjectInput{Bucket: aws.String(bucket), Key: aws.String("cold"),
		RestoreRequest: &s3types.RestoreRequest{Days: aws.Int32(1)}})
	require.NoError(t, err)

	records := map[string]s3RequestRecord{}
	for len(records) < 5 {
		body, ok := receiveOne(t, sqsClient(), url, 20)
		require.True(t, ok, "got %v", records)
		var envelope struct {
			Records []s3RequestRecord `json:"Records"`
		}
		require.NoError(t, json.Unmarshal([]byte(body), &envelope))
		require.Len(t, envelope.Records, 1)
		rec := envelope.Records[0]
		records[rec.EventName+" "+rec.S3.Object.Key] = rec
	}
	require.ElementsMatch(t, []string{"ObjectCreated:Put red+flower/a%3Db.txt", "ObjectCreated:CompleteMultipartUpload parts",
		"ObjectRetention:Put parts", "ObjectCreated:Put cold", "ObjectRestore:Completed cold"}, func() []string {
		names := []string{}
		for name := range records {
			names = append(names, name)
		}
		return names
	}())

	written := records["ObjectCreated:Put red+flower/a%3Db.txt"]
	assert.Equal(t, "2.7", written.EventVersion)
	assert.Equal(t, putRequestID, written.ResponseElements.RequestID)
	assert.Equal(t, putHostID, written.ResponseElements.HostID)
	assert.NotEmpty(t, written.RequestParameters.SourceIPAddress)
	assert.NotNil(t, written.S3.Object.Sequencer)

	assert.Equal(t, aws.ToString(upload.UploadId), records["ObjectCreated:CompleteMultipartUpload parts"].MultipartUploadEventData.UploadID)

	retention := records["ObjectRetention:Put parts"]
	assert.Nil(t, retention.S3.Object.Sequencer, "only a PUT or DELETE carries a sequencer")
	require.NotNil(t, retention.ObjectRetentionEventData)
	assert.Equal(t, "GOVERNANCE", retention.ObjectRetentionEventData.Mode)
	until, err := time.Parse(time.RFC3339, retention.ObjectRetentionEventData.RetainUntilDate)
	require.NoError(t, err)
	assert.True(t, until.Equal(retainUntil))

	restored := records["ObjectRestore:Completed cold"]
	require.NotNil(t, restored.GlacierEventData)
	assert.Equal(t, "GLACIER", restored.GlacierEventData.RestoreEventData.LifecycleRestoreStorageClass)
	expiry, err := time.Parse(time.RFC3339, restored.GlacierEventData.RestoreEventData.LifecycleRestorationExpiryTime)
	require.NoError(t, err)
	assert.True(t, expiry.After(time.Now()))

	for name, rec := range records {
		assert.Equal(t, aws.ToString(identity.UserId), rec.UserIdentity.PrincipalID, "the writer's unique ID: %s", name)
	}
}
