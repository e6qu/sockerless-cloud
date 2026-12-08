package aws_sdk_test

import (
	"encoding/json"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudtrail"
	cttypes "github.com/aws/aws-sdk-go-v2/service/cloudtrail/types"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/sns"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	sqstypes "github.com/aws/aws-sdk-go-v2/service/sqs/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCloudTrail_TrailNotifiesAndSendsToLogsSDK gives a trail an Amazon SNS
// topic and a CloudWatch Logs log group: CloudTrail publishes a notification
// for each log file as cloudtrail.amazonaws.com, which the topic policy
// admits, and writes each event into the log group as the trail's role.
func TestCloudTrail_TrailNotifiesAndSendsToLogsSDK(t *testing.T) {
	t.Parallel()
	ct := cloudTrailClient()
	snsC := snsClient()
	sqsC := sqsClient()
	logs := cwLogsClient()
	const (
		bucket = "ct-notify-bucket"
		trail  = "ct-notify-trail"
		topic  = "ct-notify-topic"
		group  = "ct-notify-group"
		role   = "ct-notify-logs-role"
	)
	trailARN := "arn:aws:cloudtrail:us-east-1:123456789012:trail/" + trail
	groupARN := "arn:aws:logs:us-east-1:123456789012:log-group:" + group + ":*"
	roleARN := "arn:aws:iam::123456789012:role/" + role

	_, err := s3Client().CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket)})
	require.NoError(t, err)
	allowCloudTrail(t, bucket, "", trail)

	created, err := snsC.CreateTopic(ctx, &sns.CreateTopicInput{Name: aws.String(topic)})
	require.NoError(t, err)
	topicARN := aws.ToString(created.TopicArn)
	queue, err := sqsC.CreateQueue(ctx, &sqs.CreateQueueInput{QueueName: aws.String("ct-notify-queue")})
	require.NoError(t, err)
	attrs, err := sqsC.GetQueueAttributes(ctx, &sqs.GetQueueAttributesInput{
		QueueUrl: queue.QueueUrl, AttributeNames: []sqstypes.QueueAttributeName{sqstypes.QueueAttributeNameQueueArn},
	})
	require.NoError(t, err)
	queueARN := attrs.Attributes["QueueArn"]
	_, err = sqsC.SetQueueAttributes(ctx, &sqs.SetQueueAttributesInput{QueueUrl: queue.QueueUrl, Attributes: map[string]string{
		"Policy": `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"sns.amazonaws.com"},` +
			`"Action":"sqs:SendMessage","Resource":"` + queueARN + `","Condition":{"ArnEquals":{"aws:SourceArn":"` + topicARN + `"}}}]}`,
	}})
	require.NoError(t, err)
	_, err = snsC.Subscribe(ctx, &sns.SubscribeInput{
		TopicArn: aws.String(topicARN), Protocol: aws.String("sqs"), Endpoint: aws.String(queueARN),
		Attributes: map[string]string{"RawMessageDelivery": "true"},
	})
	require.NoError(t, err)
	awaitSubscription(ctx, t, snsC, topicARN, queueARN)

	_, err = ct.CreateTrail(ctx, &cloudtrail.CreateTrailInput{
		Name: aws.String(trail), S3BucketName: aws.String(bucket), SnsTopicName: aws.String(topic),
	})
	requireCloudTrailError(t, err, "InsufficientSnsTopicPolicyException")
	_, err = ct.CreateTrail(ctx, &cloudtrail.CreateTrailInput{
		Name: aws.String(trail), S3BucketName: aws.String(bucket), SnsTopicName: aws.String("not a topic name"),
	})
	requireCloudTrailError(t, err, "InvalidSnsTopicNameException")
	topicPolicy, err := json.Marshal(map[string]any{
		"Version": "2012-10-17",
		"Statement": []map[string]any{{
			"Sid":       "AWSCloudTrailSNSPolicy20131101",
			"Effect":    "Allow",
			"Principal": map[string]string{"Service": "cloudtrail.amazonaws.com"},
			"Action":    "SNS:Publish",
			"Resource":  topicARN,
			"Condition": map[string]any{"StringEquals": map[string]string{"aws:SourceArn": trailARN}},
		}},
	})
	require.NoError(t, err)
	_, err = snsC.SetTopicAttributes(ctx, &sns.SetTopicAttributesInput{
		TopicArn: aws.String(topicARN), AttributeName: aws.String("Policy"), AttributeValue: aws.String(string(topicPolicy)),
	})
	require.NoError(t, err)

	_, err = logs.CreateLogGroup(ctx, &cloudwatchlogs.CreateLogGroupInput{LogGroupName: aws.String(group)})
	require.NoError(t, err)
	_, err = ct.CreateTrail(ctx, &cloudtrail.CreateTrailInput{
		Name: aws.String(trail), S3BucketName: aws.String(bucket), CloudWatchLogsLogGroupArn: aws.String(groupARN),
	})
	requireCloudTrailError(t, err, "InvalidCloudWatchLogsRoleArnException")
	_, err = iamClient().CreateRole(ctx, &iam.CreateRoleInput{
		RoleName: aws.String(role),
		AssumeRolePolicyDocument: aws.String(`{"Version":"2012-10-17","Statement":[{"Effect":"Allow",` +
			`"Principal":{"Service":"cloudtrail.amazonaws.com"},"Action":"sts:AssumeRole"}]}`),
	})
	require.NoError(t, err)
	_, err = ct.CreateTrail(ctx, &cloudtrail.CreateTrailInput{
		Name: aws.String(trail), S3BucketName: aws.String(bucket),
		CloudWatchLogsLogGroupArn: aws.String(groupARN), CloudWatchLogsRoleArn: aws.String(roleARN),
	})
	requireCloudTrailError(t, err, "InvalidCloudWatchLogsRoleArnException")
	stream := "arn:aws:logs:us-east-1:123456789012:log-group:" + group + ":log-stream:123456789012_CloudTrail_us-east-1*"
	_, err = iamClient().PutRolePolicy(ctx, &iam.PutRolePolicyInput{
		RoleName: aws.String(role), PolicyName: aws.String("cloudtrail-logs"),
		PolicyDocument: aws.String(`{"Version":"2012-10-17","Statement":[` +
			`{"Sid":"AWSCloudTrailCreateLogStream2014110","Effect":"Allow","Action":["logs:CreateLogStream"],"Resource":["` + stream + `"]},` +
			`{"Sid":"AWSCloudTrailPutLogEvents20141101","Effect":"Allow","Action":["logs:PutLogEvents"],"Resource":["` + stream + `"]}]}`),
	})
	require.NoError(t, err)

	made, err := ct.CreateTrail(ctx, &cloudtrail.CreateTrailInput{
		Name: aws.String(trail), S3BucketName: aws.String(bucket), SnsTopicName: aws.String(topic),
		CloudWatchLogsLogGroupArn: aws.String(groupARN), CloudWatchLogsRoleArn: aws.String(roleARN),
	})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = ct.DeleteTrail(ctx, &cloudtrail.DeleteTrailInput{Name: aws.String(trail)}) })
	assert.Equal(t, topicARN, aws.ToString(made.SnsTopicARN))
	assert.Equal(t, topic, aws.ToString(made.SnsTopicName), "SnsTopicName reads back as CreateTrail named the topic")
	assert.Equal(t, groupARN, aws.ToString(made.CloudWatchLogsLogGroupArn))
	assert.Equal(t, roleARN, aws.ToString(made.CloudWatchLogsRoleArn))

	_, err = ct.StartLogging(ctx, &cloudtrail.StartLoggingInput{Name: aws.String(trail)})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = ct.StopLogging(ctx, &cloudtrail.StopLoggingInput{Name: aws.String(trail)}) })
	_, err = ct.AddTags(ctx, &cloudtrail.AddTagsInput{
		ResourceId: aws.String(trailARN), TagsList: []cttypes.Tag{{Key: aws.String("notify"), Value: aws.String("yes")}},
	})
	require.NoError(t, err)

	received, err := sqsC.ReceiveMessage(ctx, &sqs.ReceiveMessageInput{QueueUrl: queue.QueueUrl, WaitTimeSeconds: 20})
	require.NoError(t, err)
	require.NotEmpty(t, received.Messages)
	var notification struct {
		S3Bucket    string   `json:"s3Bucket"`
		S3ObjectKey []string `json:"s3ObjectKey"`
	}
	require.NoError(t, json.Unmarshal([]byte(aws.ToString(received.Messages[0].Body)), &notification))
	assert.Equal(t, bucket, notification.S3Bucket)
	require.Len(t, notification.S3ObjectKey, 1)
	assert.Regexp(t, `^AWSLogs/123456789012/CloudTrail/us-east-1/`, notification.S3ObjectKey[0])
	_, err = s3Client().HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: aws.String(notification.S3ObjectKey[0])})
	require.NoError(t, err)

	events, err := logs.GetLogEvents(ctx, &cloudwatchlogs.GetLogEventsInput{
		LogGroupName: aws.String(group), LogStreamName: aws.String("123456789012_CloudTrail_us-east-1"), StartFromHead: aws.Bool(true),
	})
	require.NoError(t, err)
	require.NotEmpty(t, events.Events)
	names := map[string]bool{}
	for _, event := range events.Events {
		var record struct {
			EventName   string `json:"eventName"`
			EventSource string `json:"eventSource"`
		}
		require.NoError(t, json.Unmarshal([]byte(aws.ToString(event.Message)), &record))
		names[record.EventSource+" "+record.EventName] = true
	}
	assert.True(t, names["cloudtrail.amazonaws.com AddTags"], "the log group holds the AddTags event: %v", names)
	assert.False(t, names["logs.amazonaws.com PutLogEvents"], "CloudTrail does not log PutLogEvents: %v", names)

	status, err := ct.GetTrailStatus(ctx, &cloudtrail.GetTrailStatusInput{Name: aws.String(trail)})
	require.NoError(t, err)
	assert.NotNil(t, status.LatestNotificationTime)
	assert.Empty(t, aws.ToString(status.LatestNotificationError))
	assert.NotNil(t, status.LatestCloudWatchLogsDeliveryTime)
	assert.Empty(t, aws.ToString(status.LatestCloudWatchLogsDeliveryError))
}
