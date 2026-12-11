package cloudtraildelivery_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/cloudtrail"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs/types"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/e6qu/sockerless-cloud/simulator-aws/terraform-tests/internal/tfsim"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCloudTrailDeliveryTerraform creates a trail through aws_cloudtrail with
// an Amazon SNS topic and a CloudWatch Logs log group, under the bucket, topic
// and role policies the CloudTrail User Guide gives, then reads a delivery's
// notification off the topic's queue and its event out of the log group, where
// no event of a global service arrives. With log file integrity validation
// on, turning logging off delivers the chain's final digest, signed under a
// key ListPublicKeys returns, after the trail logs that StopLogging call.
func TestCloudTrailDeliveryTerraform(t *testing.T) {
	env := tfsim.Start(t, ".")
	creds := credentials.NewStaticCredentialsProvider("test", "test", "")
	ct := cloudtrail.New(cloudtrail.Options{Region: "us-east-1", BaseEndpoint: aws.String(env.Endpoint), HTTPClient: env.Client, Credentials: creds})
	queues := sqs.New(sqs.Options{Region: "us-east-1", BaseEndpoint: aws.String(env.Endpoint), HTTPClient: env.Client, Credentials: creds})
	logs := cloudwatchlogs.New(cloudwatchlogs.Options{Region: "us-east-1", BaseEndpoint: aws.String(env.Endpoint), HTTPClient: env.Client, Credentials: creds})
	buckets := s3.New(s3.Options{Region: "us-east-1", BaseEndpoint: aws.String(env.Endpoint), HTTPClient: env.Client, Credentials: creds})
	identities := iam.New(iam.Options{Region: "us-east-1", BaseEndpoint: aws.String(env.Endpoint), HTTPClient: env.Client, Credentials: creds})
	ctx := context.Background()

	env.Terraform(t, "init")
	env.Terraform(t, "apply", "-auto-approve")
	var outputs map[string]struct {
		Value string `json:"value"`
	}
	require.NoError(t, json.Unmarshal(env.Terraform(t, "output", "-json"), &outputs))
	assert.Equal(t, "arn:aws:sns:us-east-1:123456789012:tf-cloudtrail-deliveries", outputs["sns_topic_name"].Value)

	_, err := identities.ListRoles(ctx, &iam.ListRolesInput{})
	require.NoError(t, err)
	_, err = ct.GetTrail(ctx, &cloudtrail.GetTrailInput{Name: aws.String(outputs["trail_arn"].Value)})
	require.NoError(t, err)

	received, err := queues.ReceiveMessage(ctx, &sqs.ReceiveMessageInput{QueueUrl: aws.String(outputs["queue_url"].Value), WaitTimeSeconds: 20})
	require.NoError(t, err)
	require.NotEmpty(t, received.Messages)
	var notification struct {
		S3Bucket    string   `json:"s3Bucket"`
		S3ObjectKey []string `json:"s3ObjectKey"`
	}
	require.NoError(t, json.Unmarshal([]byte(aws.ToString(received.Messages[0].Body)), &notification))
	assert.Equal(t, outputs["bucket"].Value, notification.S3Bucket)
	assert.Len(t, notification.S3ObjectKey, 1)

	events, err := logs.GetLogEvents(ctx, &cloudwatchlogs.GetLogEventsInput{
		LogGroupName: aws.String(outputs["log_group"].Value), LogStreamName: aws.String("123456789012_CloudTrail_us-east-1"),
		StartFromHead: aws.Bool(true),
	})
	require.NoError(t, err)
	found, global := false, false
	for _, record := range ctLogRecords(t, events.Events) {
		found = found || record.EventName == "GetTrail"
		global = global || record.EventSource == "iam.amazonaws.com"
	}
	assert.True(t, found, "the trail's log group holds the GetTrail event")
	assert.False(t, global, "include_global_service_events = false keeps AWS Identity and Access Management events out")

	// -detailed-exitcode exits 2 on a diff: the trail reads back as written.
	env.Terraform(t, "plan", "-detailed-exitcode")

	env.Terraform(t, "apply", "-auto-approve", "-var", "enable_logging=false")
	status, err := ct.GetTrailStatus(ctx, &cloudtrail.GetTrailStatusInput{Name: aws.String(outputs["trail_arn"].Value)})
	require.NoError(t, err)
	assert.False(t, aws.ToBool(status.IsLogging))
	require.NotNil(t, status.LatestDigestDeliveryTime)
	events, err = logs.GetLogEvents(ctx, &cloudwatchlogs.GetLogEventsInput{
		LogGroupName: aws.String(outputs["log_group"].Value), LogStreamName: aws.String("123456789012_CloudTrail_us-east-1"),
		StartFromHead: aws.Bool(true),
	})
	require.NoError(t, err)
	stopped := false
	for _, record := range ctLogRecords(t, events.Events) {
		stopped = stopped || record.EventName == "StopLogging"
	}
	assert.True(t, stopped, "the trail logs the StopLogging call that stops it")
	digests, err := buckets.ListObjectsV2(ctx, &s3.ListObjectsV2Input{
		Bucket: aws.String(outputs["bucket"].Value), Prefix: aws.String("AWSLogs/123456789012/CloudTrail-Digest/us-east-1/"),
	})
	require.NoError(t, err)
	require.Len(t, digests.Contents, 1)
	digest, err := buckets.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(outputs["bucket"].Value), Key: digests.Contents[0].Key})
	require.NoError(t, err)
	assert.Equal(t, "SHA256withRSA", digest.Metadata["signature-algorithm"])
	assert.NotEmpty(t, digest.Metadata["signature"])
	keys, err := ct.ListPublicKeys(ctx, &cloudtrail.ListPublicKeysInput{})
	require.NoError(t, err)
	assert.NotEmpty(t, keys.PublicKeyList)
	env.Terraform(t, "plan", "-detailed-exitcode", "-var", "enable_logging=false")
	env.Terraform(t, "destroy", "-auto-approve")
}

type ctLogRecord struct {
	EventName   string `json:"eventName"`
	EventSource string `json:"eventSource"`
}

func ctLogRecords(t *testing.T, events []types.OutputLogEvent) []ctLogRecord {
	t.Helper()
	records := make([]ctLogRecord, 0, len(events))
	for _, event := range events {
		var record ctLogRecord
		require.NoError(t, json.Unmarshal([]byte(aws.ToString(event.Message)), &record))
		records = append(records, record)
	}
	return records
}
