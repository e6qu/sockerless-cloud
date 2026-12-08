package aws_cli_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCloudTrailCLI_TrailNotifiesAndSendsToLogs gives a trail an Amazon SNS
// topic and a CloudWatch Logs log group from the CLI, then reads a delivery's
// notification off the topic's queue and its event out of the log group.
func TestCloudTrailCLI_TrailNotifiesAndSendsToLogs(t *testing.T) {
	t.Parallel()
	const (
		bucket = "cli-ct-notify-bucket"
		trail  = "cli-ct-notify-trail"
		group  = "cli-ct-notify-group"
		role   = "cli-ct-notify-logs-role"
	)
	trailARN := "arn:aws:cloudtrail:us-east-1:123456789012:trail/" + trail
	groupARN := "arn:aws:logs:us-east-1:123456789012:log-group:" + group + ":*"
	roleARN := "arn:aws:iam::123456789012:role/" + role

	runCLI(t, awsCLI("s3api", "create-bucket", "--bucket", bucket))
	cliAllowCloudTrail(t, bucket, "", trail)
	topicARN := strings.TrimSpace(runCLI(t, awsCLI("sns", "create-topic", "--name", "cli-ct-notify-topic",
		"--query", "TopicArn", "--output", "text")))
	queueURL := strings.TrimSpace(runCLI(t, awsCLI("sqs", "create-queue", "--queue-name", "cli-ct-notify-queue",
		"--query", "QueueUrl", "--output", "text")))
	queueARN := strings.TrimSpace(runCLI(t, awsCLI("sqs", "get-queue-attributes", "--queue-url", queueURL,
		"--attribute-names", "QueueArn", "--query", "Attributes.QueueArn", "--output", "text")))
	queuePolicy, err := json.Marshal(map[string]string{"Policy": `{"Version":"2012-10-17","Statement":[{"Effect":"Allow",` +
		`"Principal":{"Service":"sns.amazonaws.com"},"Action":"sqs:SendMessage","Resource":"` + queueARN + `",` +
		`"Condition":{"ArnEquals":{"aws:SourceArn":"` + topicARN + `"}}}]}`})
	require.NoError(t, err)
	runCLI(t, awsCLI("sqs", "set-queue-attributes", "--queue-url", queueURL, "--attributes", string(queuePolicy)))
	runCLI(t, awsCLI("sns", "subscribe", "--topic-arn", topicARN, "--protocol", "sqs", "--notification-endpoint", queueARN,
		"--attributes", "RawMessageDelivery=true"))

	refused := runCLIExpectError(t, awsCLI("cloudtrail", "create-trail", "--name", trail, "--s3-bucket-name", bucket,
		"--sns-topic-name", topicARN))
	assert.Contains(t, refused, "InsufficientSnsTopicPolicyException")
	runCLI(t, awsCLI("sns", "set-topic-attributes", "--topic-arn", topicARN, "--attribute-name", "Policy", "--attribute-value",
		`{"Version":"2012-10-17","Statement":[{"Sid":"AWSCloudTrailSNSPolicy20131101","Effect":"Allow",`+
			`"Principal":{"Service":"cloudtrail.amazonaws.com"},"Action":"SNS:Publish","Resource":"`+topicARN+`",`+
			`"Condition":{"StringEquals":{"aws:SourceArn":"`+trailARN+`"}}}]}`))

	runCLI(t, awsCLI("logs", "create-log-group", "--log-group-name", group))
	runCLI(t, awsCLI("iam", "create-role", "--role-name", role, "--assume-role-policy-document",
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"cloudtrail.amazonaws.com"},"Action":"sts:AssumeRole"}]}`))
	refused = runCLIExpectError(t, awsCLI("cloudtrail", "create-trail", "--name", trail, "--s3-bucket-name", bucket,
		"--cloud-watch-logs-log-group-arn", groupARN, "--cloud-watch-logs-role-arn", roleARN))
	assert.Contains(t, refused, "InvalidCloudWatchLogsRoleArnException")
	stream := "arn:aws:logs:us-east-1:123456789012:log-group:" + group + ":log-stream:123456789012_CloudTrail_us-east-1*"
	runCLI(t, awsCLI("iam", "put-role-policy", "--role-name", role, "--policy-name", "cloudtrail-logs", "--policy-document",
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":["logs:CreateLogStream","logs:PutLogEvents"],"Resource":["`+stream+`"]}]}`))

	var created struct {
		SnsTopicARN               string `json:"SnsTopicARN"`
		CloudWatchLogsLogGroupArn string `json:"CloudWatchLogsLogGroupArn"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("cloudtrail", "create-trail", "--name", trail, "--s3-bucket-name", bucket,
		"--sns-topic-name", topicARN, "--cloud-watch-logs-log-group-arn", groupARN, "--cloud-watch-logs-role-arn", roleARN))), &created))
	t.Cleanup(func() { _ = awsCLI("cloudtrail", "delete-trail", "--name", trail).Run() })
	assert.Equal(t, topicARN, created.SnsTopicARN)
	assert.Equal(t, groupARN, created.CloudWatchLogsLogGroupArn)

	runCLI(t, awsCLI("cloudtrail", "start-logging", "--name", trail))
	t.Cleanup(func() { _ = awsCLI("cloudtrail", "stop-logging", "--name", trail).Run() })
	runCLI(t, awsCLI("cloudtrail", "get-trail", "--name", trail))

	var received struct {
		Messages []struct {
			Body string `json:"Body"`
		} `json:"Messages"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("sqs", "receive-message", "--queue-url", queueURL,
		"--wait-time-seconds", "20"))), &received))
	require.NotEmpty(t, received.Messages)
	var notification struct {
		S3Bucket    string   `json:"s3Bucket"`
		S3ObjectKey []string `json:"s3ObjectKey"`
	}
	require.NoError(t, json.Unmarshal([]byte(received.Messages[0].Body), &notification))
	assert.Equal(t, bucket, notification.S3Bucket)
	assert.Len(t, notification.S3ObjectKey, 1)

	messages := runCLI(t, awsCLI("logs", "get-log-events", "--log-group-name", group,
		"--log-stream-name", "123456789012_CloudTrail_us-east-1", "--start-from-head", "--query", "events[].message"))
	assert.Contains(t, messages, `\"eventName\":\"GetTrail\"`)

	status := runCLI(t, awsCLI("cloudtrail", "get-trail-status", "--name", trail))
	assert.Contains(t, status, "LatestNotificationTime")
	assert.Contains(t, status, "LatestCloudWatchLogsDeliveryTime")
}
