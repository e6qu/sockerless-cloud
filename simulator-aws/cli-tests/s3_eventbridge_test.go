package aws_cli_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestS3API_EventBridgeReceivesObjectEvents turns Amazon EventBridge on for a
// bucket and routes its aws.s3 events from the default bus to a queue: a
// put arrives as Object Created and a delete as Object Deleted, each naming
// the bucket, the key and the calling account.
func TestS3API_EventBridgeReceivesObjectEvents(t *testing.T) {
	t.Parallel()
	bucket := uniquename.New("cli-s3-eb")
	runCLI(t, awsCLI("s3api", "create-bucket", "--bucket", bucket))
	queueURL := strings.TrimSpace(runCLI(t, awsCLI("sqs", "create-queue", "--queue-name", uniquename.New("cli-s3-eb-q"),
		"--query", "QueueUrl", "--output", "text")))
	queueARN := strings.TrimSpace(runCLI(t, awsCLI("sqs", "get-queue-attributes", "--queue-url", queueURL,
		"--attribute-names", "QueueArn", "--query", "Attributes.QueueArn", "--output", "text")))
	rule := uniquename.New("cli-s3-eb-rule")
	ruleARN := strings.TrimSpace(runCLI(t, awsCLI("events", "put-rule", "--name", rule,
		"--event-pattern", `{"source":["aws.s3"],"detail":{"bucket":{"name":["`+bucket+`"]}}}`, "--query", "RuleArn", "--output", "text")))
	t.Cleanup(func() {
		runCLIIgnore(awsCLI("events", "remove-targets", "--rule", rule, "--ids", "queue"))
		runCLIIgnore(awsCLI("events", "delete-rule", "--name", rule))
	})
	setEBQueuePolicyCLI(t, queueURL, queueARN, ruleARN)
	runCLI(t, awsCLI("events", "put-targets", "--rule", rule, "--targets", `[{"Id":"queue","Arn":"`+queueARN+`"}]`))

	runCLI(t, awsCLI("s3api", "put-bucket-notification-configuration", "--bucket", bucket,
		"--notification-configuration", `{"EventBridgeConfiguration":{}}`))
	assert.Contains(t, runCLI(t, awsCLI("s3api", "get-bucket-notification-configuration", "--bucket", bucket)), "EventBridgeConfiguration")
	account := strings.TrimSpace(runCLI(t, awsCLI("sts", "get-caller-identity", "--query", "Account", "--output", "text")))

	local := writeJSONFile(t, bucket+".json", `{}`)
	runCLI(t, awsCLI("s3api", "put-object", "--bucket", bucket, "--key", "in/a.json", "--body", local))
	runCLI(t, awsCLI("s3api", "delete-object", "--bucket", bucket, "--key", "in/a.json"))

	type event struct {
		DetailType string `json:"detail-type"`
		Source     string `json:"source"`
		Detail     struct {
			Bucket struct {
				Name string `json:"name"`
			} `json:"bucket"`
			Object struct {
				Key string `json:"key"`
			} `json:"object"`
			Requester    string `json:"requester"`
			Reason       string `json:"reason"`
			DeletionType string `json:"deletion-type"`
		} `json:"detail"`
	}
	events := map[string]event{}
	for len(events) < 2 {
		var received struct {
			Messages []struct {
				Body          string `json:"Body"`
				ReceiptHandle string `json:"ReceiptHandle"`
			} `json:"Messages"`
		}
		require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("sqs", "receive-message", "--queue-url", queueURL,
			"--wait-time-seconds", "20", "--max-number-of-messages", "10"))), &received))
		require.NotEmpty(t, received.Messages, "EventBridge delivers both events; got %v", events)
		for _, message := range received.Messages {
			var e event
			require.NoError(t, json.Unmarshal([]byte(message.Body), &e))
			events[e.DetailType] = e
			runCLI(t, awsCLI("sqs", "delete-message", "--queue-url", queueURL, "--receipt-handle", message.ReceiptHandle))
		}
	}
	created := events["Object Created"]
	assert.Equal(t, "aws.s3", created.Source)
	assert.Equal(t, bucket, created.Detail.Bucket.Name)
	assert.Equal(t, "in/a.json", created.Detail.Object.Key)
	assert.Equal(t, "PutObject", created.Detail.Reason)
	assert.Equal(t, account, created.Detail.Requester)
	deleted := events["Object Deleted"]
	assert.Equal(t, "DeleteObject", deleted.Detail.Reason)
	assert.Equal(t, "Permanently Deleted", deleted.Detail.DeletionType)
}
