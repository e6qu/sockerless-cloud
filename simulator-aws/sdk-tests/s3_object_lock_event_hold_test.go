package aws_sdk_test

import (
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// requireRetainUntilAround asserts that a variable retention's retain-until
// date lies duration after a time between before and after, the bounds of
// when S3 computed it.
func requireRetainUntilAround(t *testing.T, got *time.Time, before, after time.Time, duration func(time.Time) time.Time) {
	t.Helper()
	require.NotNil(t, got)
	low, high := duration(before).Add(-time.Second), duration(after).Add(time.Second)
	assert.False(t, got.Before(low), "%s before %s", got, low)
	assert.False(t, got.After(high), "%s after %s", got, high)
}

func thirtyDays(t time.Time) time.Time { return t.AddDate(0, 0, 30) }

// TestS3_ObjectLockEventHold: a version written with an event hold stays
// locked while the hold is on, its retain-until date the current time plus
// the hold's duration; shortening the duration does not move that date
// earlier, and releasing the hold fixes it.
func TestS3_ObjectLockEventHold(t *testing.T) {
	t.Parallel()
	c := s3Client()
	bucket := s3LockedBucket(t, c, "lock-event-hold")
	before := time.Now()
	_, err := c.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("case"),
		Body: strings.NewReader("evidence"), ChecksumAlgorithm: types.ChecksumAlgorithmCrc32,
		ObjectLockMode: types.ObjectLockModeCompliance, ObjectLockEventHold: types.ObjectLockEventHoldOn,
		ObjectLockEventHoldDurationDays: aws.Int32(30)})
	require.NoError(t, err)
	head, err := c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: aws.String("case")})
	require.NoError(t, err)
	assert.Equal(t, types.ObjectLockModeCompliance, head.ObjectLockMode)
	assert.Equal(t, types.ObjectLockEventHoldOn, head.ObjectLockEventHold)
	assert.Equal(t, int32(30), aws.ToInt32(head.ObjectLockEventHoldDurationDays))
	assert.Nil(t, head.ObjectLockEventHoldDurationYears)
	requireRetainUntilAround(t, head.ObjectLockRetainUntilDate, before, time.Now(), thirtyDays)
	version := aws.ToString(head.VersionId)
	assert.Equal(t, "AccessDenied", s3ErrorCode(t, s3DeleteVersion(c, bucket, "case", version, true)))

	retain := func(retention *types.ObjectLockRetention) error {
		_, err := c.PutObjectRetention(ctx, &s3.PutObjectRetentionInput{Bucket: aws.String(bucket), Key: aws.String("case"),
			VersionId: aws.String(version), Retention: retention})
		return err
	}
	before = time.Now()
	require.NoError(t, retain(&types.ObjectLockRetention{Mode: types.ObjectLockRetentionModeCompliance,
		EventHold: types.ObjectLockEventHoldOn, EventHoldDuration: &types.EventHoldDuration{Days: aws.Int32(1)}}))
	got, err := c.GetObjectRetention(ctx, &s3.GetObjectRetentionInput{Bucket: aws.String(bucket), Key: aws.String("case"), VersionId: aws.String(version)})
	require.NoError(t, err)
	assert.Equal(t, int32(1), aws.ToInt32(got.Retention.EventHoldDuration.Days))
	requireRetainUntilAround(t, got.Retention.RetainUntilDate, before, time.Now(), thirtyDays)

	require.NoError(t, retain(&types.ObjectLockRetention{Mode: types.ObjectLockRetentionModeCompliance, EventHold: types.ObjectLockEventHoldOff}))
	released, err := c.GetObjectRetention(ctx, &s3.GetObjectRetentionInput{Bucket: aws.String(bucket), Key: aws.String("case"), VersionId: aws.String(version)})
	require.NoError(t, err)
	assert.Equal(t, types.ObjectLockEventHoldOff, released.Retention.EventHold)
	assert.True(t, aws.ToTime(got.Retention.RetainUntilDate).Equal(aws.ToTime(released.Retention.RetainUntilDate)),
		"releasing a hold whose floor outlasts its duration keeps the floor")
	again, err := c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: aws.String("case"), VersionId: aws.String(version)})
	require.NoError(t, err)
	assert.True(t, aws.ToTime(released.Retention.RetainUntilDate).Equal(aws.ToTime(again.ObjectLockRetainUntilDate)), "a released hold's date stays fixed")
	assert.Equal(t, "AccessDenied", s3ErrorCode(t, s3DeleteVersion(c, bucket, "case", version, true)))
	assert.Equal(t, "InvalidRequest", s3ErrorCode(t, retain(&types.ObjectLockRetention{Mode: types.ObjectLockRetentionModeCompliance,
		EventHold: types.ObjectLockEventHoldOff})), "there is no hold left to release")
}

// TestS3_ObjectLockEventHoldMinimumDate: a retain-until date written with an
// event hold is the floor the version stays locked until, and a GOVERNANCE
// hold yields to a request bypassing governance retention.
func TestS3_ObjectLockEventHoldMinimumDate(t *testing.T) {
	t.Parallel()
	c := s3Client()
	bucket := s3LockedBucket(t, c, "lock-event-hold-floor")
	floor := time.Now().UTC().AddDate(0, 0, 10).Truncate(time.Second)
	put, err := c.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("draft"),
		Body: strings.NewReader("draft"), ChecksumAlgorithm: types.ChecksumAlgorithmCrc32,
		ObjectLockMode: types.ObjectLockModeGovernance, ObjectLockRetainUntilDate: aws.Time(floor),
		ObjectLockEventHold: types.ObjectLockEventHoldOn, ObjectLockEventHoldDurationDays: aws.Int32(1)})
	require.NoError(t, err)
	head, err := c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: aws.String("draft")})
	require.NoError(t, err)
	assert.True(t, floor.Equal(aws.ToTime(head.ObjectLockRetainUntilDate)), "%s", aws.ToTime(head.ObjectLockRetainUntilDate))

	_, err = c.PutObjectRetention(ctx, &s3.PutObjectRetentionInput{Bucket: aws.String(bucket), Key: aws.String("draft"),
		Retention: &types.ObjectLockRetention{Mode: types.ObjectLockRetentionModeGovernance, EventHold: types.ObjectLockEventHoldOff}})
	require.NoError(t, err)
	got, err := c.GetObjectRetention(ctx, &s3.GetObjectRetentionInput{Bucket: aws.String(bucket), Key: aws.String("draft")})
	require.NoError(t, err)
	assert.True(t, floor.Equal(aws.ToTime(got.Retention.RetainUntilDate)), "the floor outlasts release plus one day")
	assert.Equal(t, "AccessDenied", s3ErrorCode(t, s3DeleteVersion(c, bucket, "draft", aws.ToString(put.VersionId), false)))
	require.NoError(t, s3DeleteVersion(c, bucket, "draft", aws.ToString(put.VersionId), true))
}

// TestS3_ObjectLockDefaultEventHold: a bucket whose default retention turns on
// an event hold gives every version written without retention of its own that
// hold, and the hold's parameters are validated.
func TestS3_ObjectLockDefaultEventHold(t *testing.T) {
	t.Parallel()
	c := s3Client()
	bucket := s3LockedBucket(t, c, "lock-default-event-hold")
	configure := func(retention *types.DefaultRetention) error {
		_, err := c.PutObjectLockConfiguration(ctx, &s3.PutObjectLockConfigurationInput{Bucket: aws.String(bucket),
			ObjectLockConfiguration: &types.ObjectLockConfiguration{ObjectLockEnabled: types.ObjectLockEnabledEnabled,
				Rule: &types.ObjectLockRule{DefaultRetention: retention}}})
		return err
	}
	assert.Equal(t, "InvalidArgument", s3ErrorCode(t, configure(&types.DefaultRetention{Mode: types.ObjectLockRetentionModeGovernance,
		DefaultEventHold: &types.EventHoldDuration{Days: aws.Int32(1), Years: aws.Int32(1)}})))
	require.NoError(t, configure(&types.DefaultRetention{Mode: types.ObjectLockRetentionModeGovernance,
		DefaultEventHold: &types.EventHoldDuration{Years: aws.Int32(1)}}))
	config, err := c.GetObjectLockConfiguration(ctx, &s3.GetObjectLockConfigurationInput{Bucket: aws.String(bucket)})
	require.NoError(t, err)
	assert.Equal(t, int32(1), aws.ToInt32(config.ObjectLockConfiguration.Rule.DefaultRetention.DefaultEventHold.Years))

	before := time.Now()
	s3Put(t, c, bucket, "report", "quarterly")
	head, err := c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: aws.String("report")})
	require.NoError(t, err)
	assert.Equal(t, types.ObjectLockModeGovernance, head.ObjectLockMode)
	assert.Equal(t, types.ObjectLockEventHoldOn, head.ObjectLockEventHold)
	assert.Equal(t, int32(1), aws.ToInt32(head.ObjectLockEventHoldDurationYears))
	requireRetainUntilAround(t, head.ObjectLockRetainUntilDate, before, time.Now(), func(t time.Time) time.Time { return t.AddDate(1, 0, 0) })

	write := func(in *s3.PutObjectInput) error {
		in.Bucket, in.Key, in.Body, in.ChecksumAlgorithm = aws.String(bucket), aws.String("bad"), strings.NewReader("x"), types.ChecksumAlgorithmCrc32
		_, err := c.PutObject(ctx, in)
		return err
	}
	assert.Equal(t, "InvalidArgument", s3ErrorCode(t, write(&s3.PutObjectInput{ObjectLockMode: types.ObjectLockModeGovernance,
		ObjectLockEventHold: types.ObjectLockEventHoldOn})), "an event hold needs a duration")
	assert.Equal(t, "InvalidArgument", s3ErrorCode(t, write(&s3.PutObjectInput{ObjectLockMode: types.ObjectLockModeGovernance,
		ObjectLockEventHold: types.ObjectLockEventHoldOn, ObjectLockEventHoldDurationDays: aws.Int32(1), ObjectLockEventHoldDurationYears: aws.Int32(1)})))
	assert.Equal(t, "InvalidArgument", s3ErrorCode(t, write(&s3.PutObjectInput{ObjectLockEventHold: types.ObjectLockEventHoldOn,
		ObjectLockEventHoldDurationDays: aws.Int32(1)})), "an event hold needs a mode")
	assert.Equal(t, "InvalidArgument", s3ErrorCode(t, write(&s3.PutObjectInput{ObjectLockMode: types.ObjectLockModeGovernance,
		ObjectLockEventHold: types.ObjectLockEventHoldOn, ObjectLockEventHoldDurationDays: aws.Int32(36501)})))

	_, err = c.CopyObject(ctx, &s3.CopyObjectInput{Bucket: aws.String(bucket), Key: aws.String("copied"),
		CopySource: aws.String(bucket + "/report"), ObjectLockMode: types.ObjectLockModeCompliance,
		ObjectLockEventHold: types.ObjectLockEventHoldOn, ObjectLockEventHoldDurationDays: aws.Int32(30)})
	require.NoError(t, err)
	copied, err := c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: aws.String("copied")})
	require.NoError(t, err)
	assert.Equal(t, types.ObjectLockModeCompliance, copied.ObjectLockMode)
	assert.Equal(t, int32(30), aws.ToInt32(copied.ObjectLockEventHoldDurationDays))
}
