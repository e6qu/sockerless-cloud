package aws_sdk_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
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

type s3LifecycleRecord struct {
	EventName    string `json:"eventName"`
	UserIdentity struct {
		PrincipalID string `json:"principalId"`
	} `json:"userIdentity"`
	S3 struct {
		Object struct {
			Key       string `json:"key"`
			VersionID string `json:"versionId"`
		} `json:"object"`
	} `json:"s3"`
	LifecycleEventData *struct {
		TransitionEventData struct {
			DestinationStorageClass string `json:"destinationStorageClass"`
		} `json:"transitionEventData"`
	} `json:"lifecycleEventData"`
}

// s3PastMidnight is a lifecycle Date that has already passed, which makes
// every object a rule selects eligible at once (s3-intro-lifecycle-rules).
func s3PastMidnight() *time.Time {
	return aws.Time(time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -1))
}

func receiveLifecycleRecords(t *testing.T, url string, want int) map[string]s3LifecycleRecord {
	t.Helper()
	records := map[string]s3LifecycleRecord{}
	for len(records) < want {
		body, ok := receiveOne(t, sqsClient(), url, 20)
		require.True(t, ok, "S3 Lifecycle notifies each action; got %v", records)
		var envelope struct {
			Records []s3LifecycleRecord `json:"Records"`
		}
		require.NoError(t, json.Unmarshal([]byte(body), &envelope))
		require.Len(t, envelope.Records, 1)
		rec := envelope.Records[0]
		records[rec.EventName+" "+rec.S3.Object.Key] = rec
	}
	return records
}

// TestS3_Lifecycle_ActsOnPastDates writes a configuration whose actions are
// dated in the past to an unversioned bucket: S3 Lifecycle expires the
// objects under logs/ for good and moves those under archive/ to S3 Glacier
// Flexible Retrieval, notifying LifecycleExpiration:Delete and
// LifecycleTransition. An object under small/ stays put, below the 128 KB a
// rule without a size filter transitions, and an object no rule selects is
// left alone.
func TestS3_Lifecycle_ActsOnPastDates(t *testing.T) {
	t.Parallel()
	c := s3Client()
	bucket := uniquename.New("lc-dates")
	s3CreateBucket(t, c, bucket)
	url := s3NotifiedQueue(t, bucket, func(queueARN string) *s3types.NotificationConfiguration {
		return &s3types.NotificationConfiguration{QueueConfigurations: []s3types.QueueConfiguration{{
			QueueArn: aws.String(queueARN), Events: []s3types.Event{"s3:LifecycleExpiration:*", "s3:LifecycleTransition"},
		}}}
	})
	for _, key := range []string{"logs/a.txt", "archive/b.txt", "small/c.txt", "keep/d.txt"} {
		_, err := c.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String(key), Body: bytes.NewReader([]byte(key))})
		require.NoError(t, err)
	}

	past := s3PastMidnight()
	_, err := c.PutBucketLifecycleConfiguration(ctx, &s3.PutBucketLifecycleConfigurationInput{Bucket: aws.String(bucket),
		LifecycleConfiguration: &s3types.BucketLifecycleConfiguration{Rules: []s3types.LifecycleRule{
			{
				ID: aws.String("expire-logs"), Status: s3types.ExpirationStatusEnabled,
				Filter:     &s3types.LifecycleRuleFilter{Prefix: aws.String("logs/")},
				Expiration: &s3types.LifecycleExpiration{Date: past},
			},
			{
				ID: aws.String("archive"), Status: s3types.ExpirationStatusEnabled,
				Filter: &s3types.LifecycleRuleFilter{And: &s3types.LifecycleRuleAndOperator{
					Prefix: aws.String("archive/"), ObjectSizeGreaterThan: aws.Int64(0)}},
				Transitions: []s3types.Transition{
					{Date: past, StorageClass: s3types.TransitionStorageClassStandardIa},
					{Date: past, StorageClass: s3types.TransitionStorageClassGlacier},
				},
			},
			{
				ID: aws.String("small"), Status: s3types.ExpirationStatusEnabled,
				Filter:      &s3types.LifecycleRuleFilter{Prefix: aws.String("small/")},
				Transitions: []s3types.Transition{{Date: past, StorageClass: s3types.TransitionStorageClassGlacier}},
			},
			{
				ID: aws.String("disabled"), Status: s3types.ExpirationStatusDisabled,
				Filter:     &s3types.LifecycleRuleFilter{Prefix: aws.String("keep/")},
				Expiration: &s3types.LifecycleExpiration{Date: past},
			},
		}},
	})
	require.NoError(t, err)

	records := receiveLifecycleRecords(t, url, 2)
	expired, ok := records["LifecycleExpiration:Delete logs/a.txt"]
	require.True(t, ok, "S3 Lifecycle expires logs/a.txt; got %v", records)
	assert.Equal(t, "s3.amazonaws.com", expired.UserIdentity.PrincipalID)
	moved, ok := records["LifecycleTransition archive/b.txt"]
	require.True(t, ok, "S3 Lifecycle transitions archive/b.txt; got %v", records)
	require.NotNil(t, moved.LifecycleEventData)
	assert.Equal(t, "GLACIER", moved.LifecycleEventData.TransitionEventData.DestinationStorageClass,
		"of two due transitions S3 Lifecycle takes the colder")

	_, err = c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: aws.String("logs/a.txt")})
	var notFound *s3types.NotFound
	require.True(t, errors.As(err, &notFound), "an expired object in an unversioned bucket is gone: %v", err)
	head, err := c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: aws.String("archive/b.txt")})
	require.NoError(t, err)
	assert.Equal(t, s3types.StorageClassGlacier, head.StorageClass)
	_, err = c.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(bucket), Key: aws.String("archive/b.txt")})
	var apiErr smithy.APIError
	require.True(t, errors.As(err, &apiErr))
	assert.Equal(t, "InvalidObjectState", apiErr.ErrorCode(), "an archived object needs a restore before a read")
	for _, key := range []string{"small/c.txt", "keep/d.txt"} {
		head, err := c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: aws.String(key)})
		require.NoError(t, err, key)
		assert.Empty(t, head.StorageClass, "%s stays in S3 Standard", key)
	}
}

// TestS3_Lifecycle_VersionedBucket expires a versioned bucket's current
// version, which leaves its versions behind a delete marker, and removes a
// delete marker that has no version left to hide.
func TestS3_Lifecycle_VersionedBucket(t *testing.T) {
	t.Parallel()
	c := s3Client()
	bucket := uniquename.New("lc-versions")
	s3CreateBucket(t, c, bucket)
	_, err := c.PutBucketVersioning(ctx, &s3.PutBucketVersioningInput{Bucket: aws.String(bucket),
		VersioningConfiguration: &s3types.VersioningConfiguration{Status: s3types.BucketVersioningStatusEnabled}})
	require.NoError(t, err)
	url := s3NotifiedQueue(t, bucket, func(queueARN string) *s3types.NotificationConfiguration {
		return &s3types.NotificationConfiguration{QueueConfigurations: []s3types.QueueConfiguration{{
			QueueArn: aws.String(queueARN), Events: []s3types.Event{"s3:LifecycleExpiration:*"},
		}}}
	})
	for _, body := range []string{"one", "two"} {
		_, err := c.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("doc"), Body: bytes.NewReader([]byte(body))})
		require.NoError(t, err)
	}
	_, err = c.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(bucket), Key: aws.String("gone")})
	require.NoError(t, err)

	_, err = c.PutBucketLifecycleConfiguration(ctx, &s3.PutBucketLifecycleConfigurationInput{Bucket: aws.String(bucket),
		LifecycleConfiguration: &s3types.BucketLifecycleConfiguration{Rules: []s3types.LifecycleRule{
			{
				ID: aws.String("expire-doc"), Status: s3types.ExpirationStatusEnabled,
				Filter:     &s3types.LifecycleRuleFilter{Prefix: aws.String("doc")},
				Expiration: &s3types.LifecycleExpiration{Date: s3PastMidnight()},
			},
			{
				ID: aws.String("markers"), Status: s3types.ExpirationStatusEnabled,
				Filter:     &s3types.LifecycleRuleFilter{Prefix: aws.String("gone")},
				Expiration: &s3types.LifecycleExpiration{ExpiredObjectDeleteMarker: aws.Bool(true)},
			},
		}},
	})
	require.NoError(t, err)

	records := receiveLifecycleRecords(t, url, 1)
	marker, ok := records["LifecycleExpiration:DeleteMarkerCreated doc"]
	require.True(t, ok, "S3 Lifecycle puts a delete marker over doc; got %v", records)
	assert.NotEmpty(t, marker.S3.Object.VersionID)

	versions, err := c.ListObjectVersions(ctx, &s3.ListObjectVersionsInput{Bucket: aws.String(bucket), Prefix: aws.String("doc")})
	require.NoError(t, err)
	assert.Len(t, versions.Versions, 2, "expiring the current version keeps both versions")
	require.Len(t, versions.DeleteMarkers, 1)
	assert.True(t, aws.ToBool(versions.DeleteMarkers[0].IsLatest))
	assert.Equal(t, marker.S3.Object.VersionID, aws.ToString(versions.DeleteMarkers[0].VersionId))

	// Removing a delete marker sends no event, so poll the key's versions.
	require.Eventually(t, func() bool {
		gone, err := c.ListObjectVersions(ctx, &s3.ListObjectVersionsInput{Bucket: aws.String(bucket), Prefix: aws.String("gone")})
		return err == nil && len(gone.DeleteMarkers) == 0 && len(gone.Versions) == 0
	}, 10*time.Second, 100*time.Millisecond, "S3 Lifecycle removes the expired object delete marker")
}

// TestS3_Lifecycle_ExpirationHeader reads x-amz-expiration back from
// PutObject, HeadObject and GetObject: the midnight UTC Days rounds the
// object's age up to and the URL-encoded ID of the rule, for an object an
// enabled expiration rule selects and for no other.
func TestS3_Lifecycle_ExpirationHeader(t *testing.T) {
	t.Parallel()
	c := s3Client()
	bucket := uniquename.New("lc-header")
	s3CreateBucket(t, c, bucket)
	_, err := c.PutBucketLifecycleConfiguration(ctx, &s3.PutBucketLifecycleConfigurationInput{Bucket: aws.String(bucket),
		LifecycleConfiguration: &s3types.BucketLifecycleConfiguration{Rules: []s3types.LifecycleRule{
			{
				ID: aws.String("thirty days"), Status: s3types.ExpirationStatusEnabled,
				Filter:     &s3types.LifecycleRuleFilter{Prefix: aws.String("tmp/")},
				Expiration: &s3types.LifecycleExpiration{Days: aws.Int32(30)},
			},
			{
				ID: aws.String("paused"), Status: s3types.ExpirationStatusDisabled,
				Filter:     &s3types.LifecycleRuleFilter{Prefix: aws.String("keep/")},
				Expiration: &s3types.LifecycleExpiration{Days: aws.Int32(1)},
			},
		}},
	})
	require.NoError(t, err)

	put, err := c.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("tmp/a"), Body: bytes.NewReader([]byte("a"))})
	require.NoError(t, err)
	head, err := c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: aws.String("tmp/a")})
	require.NoError(t, err)
	due := head.LastModified.UTC().AddDate(0, 0, 30)
	if midnight := due.Truncate(24 * time.Hour); midnight.Before(due) {
		due = midnight.Add(24 * time.Hour)
	}
	want := `expiry-date="` + due.Format(http.TimeFormat) + `", rule-id="thirty+days"`
	assert.Equal(t, want, aws.ToString(put.Expiration))
	assert.Equal(t, want, aws.ToString(head.Expiration))
	got, err := c.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(bucket), Key: aws.String("tmp/a")})
	require.NoError(t, err)
	_ = got.Body.Close()
	assert.Equal(t, want, aws.ToString(got.Expiration))

	_, err = c.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("keep/b"), Body: bytes.NewReader([]byte("b"))})
	require.NoError(t, err)
	kept, err := c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: aws.String("keep/b")})
	require.NoError(t, err)
	assert.Nil(t, kept.Expiration, "a disabled rule expires nothing")
}
