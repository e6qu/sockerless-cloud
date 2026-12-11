package aws_sdk_test

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudtrail"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type cloudTrailLogRecord struct {
	EventSource string `json:"eventSource"`
	EventName   string `json:"eventName"`
	AwsRegion   string `json:"awsRegion"`
}

// cloudTrailDeliveredRecords reads every record of every log file a trail
// delivered to bucket.
func cloudTrailDeliveredRecords(t *testing.T, bucket string) []cloudTrailLogRecord {
	t.Helper()
	s3c := s3Client()
	var records []cloudTrailLogRecord
	paginator := s3.NewListObjectsV2Paginator(s3c, &s3.ListObjectsV2Input{Bucket: aws.String(bucket), Prefix: aws.String("AWSLogs/")})
	for paginator.HasMorePages() {
		page, err := paginator.NextPage(ctx)
		require.NoError(t, err)
		for _, object := range page.Contents {
			got, err := s3c.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(bucket), Key: object.Key})
			require.NoError(t, err)
			compressed, err := io.ReadAll(got.Body)
			require.NoError(t, got.Body.Close())
			require.NoError(t, err)
			unzipped, err := gzip.NewReader(bytes.NewReader(compressed))
			require.NoError(t, err)
			var file struct {
				Records []cloudTrailLogRecord `json:"Records"`
			}
			require.NoError(t, json.NewDecoder(unzipped).Decode(&file))
			records = append(records, file.Records...)
		}
	}
	return records
}

func cloudTrailHasRecord(records []cloudTrailLogRecord, source, name string) bool {
	for _, record := range records {
		if record.EventSource == source && (name == "" || record.EventName == name) {
			return true
		}
	}
	return false
}

// TestCloudTrail_GlobalServiceEventsSDK logs AWS Identity and Access
// Management, a global service whose events record in us-east-1, to a trail
// that includes global service events and not to one that excludes them,
// which still logs the regional events around them. A multi-Region trail
// must include them.
func TestCloudTrail_GlobalServiceEventsSDK(t *testing.T) {
	t.Parallel()
	ct := cloudTrailClient()
	start := func(includeGlobal *bool) (trail, bucket string) {
		trail, bucket = uniquename.New("ct-global-trail"), uniquename.New("ct-global-bucket")
		s3CreateBucket(t, s3Client(), bucket)
		allowCloudTrail(t, bucket, "", trail)
		_, err := ct.CreateTrail(ctx, &cloudtrail.CreateTrailInput{
			Name: aws.String(trail), S3BucketName: aws.String(bucket), IncludeGlobalServiceEvents: includeGlobal,
		})
		require.NoError(t, err)
		t.Cleanup(func() { _, _ = ct.DeleteTrail(ctx, &cloudtrail.DeleteTrailInput{Name: aws.String(trail)}) })
		_, err = ct.StartLogging(ctx, &cloudtrail.StartLoggingInput{Name: aws.String(trail)})
		require.NoError(t, err)
		t.Cleanup(func() { _, _ = ct.StopLogging(ctx, &cloudtrail.StopLoggingInput{Name: aws.String(trail)}) })
		return trail, bucket
	}
	_, included := start(nil)
	excludedTrail, excluded := start(aws.Bool(false))

	got, err := ct.GetTrail(ctx, &cloudtrail.GetTrailInput{Name: aws.String(excludedTrail)})
	require.NoError(t, err)
	assert.False(t, aws.ToBool(got.Trail.IncludeGlobalServiceEvents))
	_, err = ct.UpdateTrail(ctx, &cloudtrail.UpdateTrailInput{Name: aws.String(excludedTrail), IsMultiRegionTrail: aws.Bool(true)})
	requireCloudTrailError(t, err, "InvalidParameterCombinationException")
	_, err = ct.CreateTrail(ctx, &cloudtrail.CreateTrailInput{
		Name: aws.String(uniquename.New("ct-global-refused")), S3BucketName: aws.String(excluded),
		IsMultiRegionTrail: aws.Bool(true), IncludeGlobalServiceEvents: aws.Bool(false),
	})
	requireCloudTrailError(t, err, "InvalidParameterCombinationException")

	user := uniquename.New("ct-global-user")
	_, err = iamClient().CreateUser(ctx, &iam.CreateUserInput{UserName: aws.String(user)})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = iamClient().DeleteUser(ctx, &iam.DeleteUserInput{UserName: aws.String(user)}) })
	_, err = ct.GetTrailStatus(ctx, &cloudtrail.GetTrailStatusInput{Name: aws.String(excludedTrail)})
	require.NoError(t, err)

	records := cloudTrailDeliveredRecords(t, included)
	require.True(t, cloudTrailHasRecord(records, "iam.amazonaws.com", "CreateUser"))
	for _, record := range records {
		if record.EventSource == "iam.amazonaws.com" {
			assert.Equal(t, "us-east-1", record.AwsRegion)
		}
	}
	records = cloudTrailDeliveredRecords(t, excluded)
	assert.True(t, cloudTrailHasRecord(records, "cloudtrail.amazonaws.com", "GetTrailStatus"),
		"the trail logs the regional call made after the global one")
	assert.False(t, cloudTrailHasRecord(records, "iam.amazonaws.com", ""), "the trail excludes global service events")

	_, err = ct.UpdateTrail(ctx, &cloudtrail.UpdateTrailInput{Name: aws.String(excludedTrail), IncludeGlobalServiceEvents: aws.Bool(true)})
	require.NoError(t, err)
	_, err = iamClient().GetUser(ctx, &iam.GetUserInput{UserName: aws.String(user)})
	require.NoError(t, err)
	assert.True(t, cloudTrailHasRecord(cloudTrailDeliveredRecords(t, excluded), "iam.amazonaws.com", "GetUser"))
}
