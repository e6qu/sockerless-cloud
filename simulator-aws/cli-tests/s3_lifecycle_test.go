package aws_cli_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestS3API_LifecycleActsOnPastDates writes a lifecycle configuration whose
// actions are dated yesterday, which makes the objects it selects eligible at
// once: S3 Lifecycle expires one object and moves the other to S3 Glacier
// Flexible Retrieval, and Amazon EventBridge reports both as S3 Lifecycle's.
func TestS3API_LifecycleActsOnPastDates(t *testing.T) {
	t.Parallel()
	bucket := uniquename.New("cli-s3-lc")
	runCLI(t, awsCLI("s3api", "create-bucket", "--bucket", bucket))
	queueURL := strings.TrimSpace(runCLI(t, awsCLI("sqs", "create-queue", "--queue-name", uniquename.New("cli-s3-lc-q"),
		"--query", "QueueUrl", "--output", "text")))
	queueARN := strings.TrimSpace(runCLI(t, awsCLI("sqs", "get-queue-attributes", "--queue-url", queueURL,
		"--attribute-names", "QueueArn", "--query", "Attributes.QueueArn", "--output", "text")))
	rule := uniquename.New("cli-s3-lc-rule")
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

	local := writeJSONFile(t, bucket+".json", `{}`)
	runCLI(t, awsCLI("s3api", "put-object", "--bucket", bucket, "--key", "tmp/a.json", "--body", local))
	runCLI(t, awsCLI("s3api", "put-object", "--bucket", bucket, "--key", "cold/b.json", "--body", local))

	yesterday := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -1).Format(time.RFC3339)
	runCLI(t, awsCLI("s3api", "put-bucket-lifecycle-configuration", "--bucket", bucket, "--lifecycle-configuration",
		`{"Rules":[`+
			`{"ID":"tmp","Status":"Enabled","Filter":{"Prefix":"tmp/"},"Expiration":{"Date":"`+yesterday+`"}},`+
			`{"ID":"cold","Status":"Enabled","Filter":{"And":{"Prefix":"cold/","ObjectSizeGreaterThan":0}},`+
			`"Transitions":[{"Date":"`+yesterday+`","StorageClass":"GLACIER"}]}]}`))

	type event struct {
		DetailType string `json:"detail-type"`
		Detail     struct {
			Object struct {
				Key string `json:"key"`
			} `json:"object"`
			Requester               string `json:"requester"`
			Reason                  string `json:"reason"`
			DeletionType            string `json:"deletion-type"`
			DestinationStorageClass string `json:"destination-storage-class"`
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
		require.NotEmpty(t, received.Messages, "EventBridge delivers both S3 Lifecycle events; got %v", events)
		for _, message := range received.Messages {
			var e event
			require.NoError(t, json.Unmarshal([]byte(message.Body), &e))
			events[e.DetailType] = e
			runCLI(t, awsCLI("sqs", "delete-message", "--queue-url", queueURL, "--receipt-handle", message.ReceiptHandle))
		}
	}
	deleted := events["Object Deleted"]
	assert.Equal(t, "tmp/a.json", deleted.Detail.Object.Key)
	assert.Equal(t, "Lifecycle Expiration", deleted.Detail.Reason)
	assert.Equal(t, "Permanently Deleted", deleted.Detail.DeletionType)
	assert.Equal(t, "s3.amazonaws.com", deleted.Detail.Requester)
	moved := events["Object Storage Class Changed"]
	assert.Equal(t, "cold/b.json", moved.Detail.Object.Key)
	assert.Equal(t, "GLACIER", moved.Detail.DestinationStorageClass)

	assert.Equal(t, "GLACIER", strings.TrimSpace(runCLI(t, awsCLI("s3api", "head-object", "--bucket", bucket, "--key", "cold/b.json",
		"--query", "StorageClass", "--output", "text"))))
	listed := runCLI(t, awsCLI("s3api", "list-objects-v2", "--bucket", bucket, "--query", "Contents[].Key", "--output", "text"))
	assert.Equal(t, "cold/b.json", strings.TrimSpace(listed), "S3 Lifecycle expired tmp/a.json for good")
}

// TestS3API_LifecycleExpirationHeader reads the rule that will expire an
// object back from head-object's Expiration.
func TestS3API_LifecycleExpirationHeader(t *testing.T) {
	t.Parallel()
	bucket := uniquename.New("cli-s3-lc-exp")
	runCLI(t, awsCLI("s3api", "create-bucket", "--bucket", bucket))
	runCLI(t, awsCLI("s3api", "put-bucket-lifecycle-configuration", "--bucket", bucket, "--lifecycle-configuration",
		`{"Rules":[{"ID":"week","Status":"Enabled","Filter":{"Prefix":"tmp/"},"Expiration":{"Days":7}}]}`))
	local := writeJSONFile(t, bucket+".json", `{}`)
	runCLI(t, awsCLI("s3api", "put-object", "--bucket", bucket, "--key", "tmp/a.json", "--body", local))
	expiration := strings.TrimSpace(runCLI(t, awsCLI("s3api", "head-object", "--bucket", bucket, "--key", "tmp/a.json",
		"--query", "Expiration", "--output", "text")))
	assert.Regexp(t, `^expiry-date="[A-Z][a-z]{2}, \d{2} [A-Z][a-z]{2} \d{4} 00:00:00 GMT", rule-id="week"$`, expiration)
}
