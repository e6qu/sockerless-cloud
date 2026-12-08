package aws_cli_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestS3API_NotificationRecordNamesTheRequest puts an object whose key needs
// encoding and reads its event: version 2.7, the key URL-encoded, the
// caller's unique ID and address, and the request's x-amz-request-id.
func TestS3API_NotificationRecordNamesTheRequest(t *testing.T) {
	t.Parallel()
	bucket := uniquename.New("cli-record")
	runCLI(t, awsCLI("s3api", "create-bucket", "--bucket", bucket))
	queueURL := strings.TrimSpace(runCLI(t, awsCLI("sqs", "create-queue", "--queue-name", uniquename.New("cli-record-q"),
		"--query", "QueueUrl", "--output", "text")))
	queueARN := strings.TrimSpace(runCLI(t, awsCLI("sqs", "get-queue-attributes", "--queue-url", queueURL,
		"--attribute-names", "QueueArn", "--query", "Attributes.QueueArn", "--output", "text")))
	policy, err := json.Marshal(map[string]string{"Policy": `{"Version":"2012-10-17","Statement":[{"Effect":"Allow",` +
		`"Principal":{"Service":"s3.amazonaws.com"},"Action":"sqs:SendMessage","Resource":"` + queueARN + `",` +
		`"Condition":{"ArnLike":{"aws:SourceArn":"arn:aws:s3:::` + bucket + `"}}}]}`})
	require.NoError(t, err)
	runCLI(t, awsCLI("sqs", "set-queue-attributes", "--queue-url", queueURL, "--attributes", string(policy)))
	runCLI(t, awsCLI("s3api", "put-bucket-notification-configuration", "--bucket", bucket, "--notification-configuration",
		`{"QueueConfigurations":[{"Id":"writes","QueueArn":"`+queueARN+`","Events":["s3:ObjectCreated:Put"]}]}`))
	callerID := strings.TrimSpace(runCLI(t, awsCLI("sts", "get-caller-identity", "--query", "UserId", "--output", "text")))

	local := writeJSONFile(t, bucket+".json", `{}`)
	runCLI(t, awsCLI("s3api", "put-object", "--bucket", bucket, "--key", "red flower/a b.json", "--body", local))

	type record struct {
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
				Key string `json:"key"`
			} `json:"object"`
		} `json:"s3"`
	}
	var rec record
	for rec.EventName == "" {
		var received struct {
			Messages []struct {
				Body string `json:"Body"`
			} `json:"Messages"`
		}
		require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("sqs", "receive-message", "--queue-url", queueURL,
			"--wait-time-seconds", "20"))), &received))
		require.NotEmpty(t, received.Messages, "the put reaches the queue")
		var envelope struct {
			Records []record `json:"Records"`
		}
		if json.Unmarshal([]byte(received.Messages[0].Body), &envelope) == nil && len(envelope.Records) == 1 {
			rec = envelope.Records[0]
		}
	}
	assert.Equal(t, "ObjectCreated:Put", rec.EventName)
	assert.Equal(t, "2.7", rec.EventVersion)
	assert.Equal(t, "red+flower/a+b.json", rec.S3.Object.Key)
	assert.Equal(t, callerID, rec.UserIdentity.PrincipalID)
	assert.NotEmpty(t, rec.RequestParameters.SourceIPAddress)
	assert.NotEmpty(t, rec.ResponseElements.RequestID)
	assert.NotEmpty(t, rec.ResponseElements.HostID)
}
