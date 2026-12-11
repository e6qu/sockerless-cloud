package aws_cli_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestS3API_NotificationObjectActivityEvents subscribes a queue to the
// tagging, ACL, multipart upload and restore event types and drives each
// through its s3api command. A put-object-acl that grants what the object
// already grants sends nothing.
func TestS3API_NotificationObjectActivityEvents(t *testing.T) {
	t.Parallel()
	bucket := uniquename.New("cli-activity")
	runCLI(t, awsCLI("s3api", "create-bucket", "--bucket", bucket, "--object-ownership", "ObjectWriter"))
	runCLI(t, awsCLI("s3api", "delete-public-access-block", "--bucket", bucket))
	queueURL := strings.TrimSpace(runCLI(t, awsCLI("sqs", "create-queue", "--queue-name", uniquename.New("cli-activity-q"),
		"--query", "QueueUrl", "--output", "text")))
	queueARN := strings.TrimSpace(runCLI(t, awsCLI("sqs", "get-queue-attributes", "--queue-url", queueURL,
		"--attribute-names", "QueueArn", "--query", "Attributes.QueueArn", "--output", "text")))
	policy, err := json.Marshal(map[string]string{"Policy": `{"Version":"2012-10-17","Statement":[{"Effect":"Allow",` +
		`"Principal":{"Service":"s3.amazonaws.com"},"Action":"sqs:SendMessage","Resource":"` + queueARN + `",` +
		`"Condition":{"ArnLike":{"aws:SourceArn":"arn:aws:s3:::` + bucket + `"}}}]}`})
	require.NoError(t, err)
	runCLI(t, awsCLI("sqs", "set-queue-attributes", "--queue-url", queueURL, "--attributes", string(policy)))
	runCLI(t, awsCLI("s3api", "put-bucket-notification-configuration", "--bucket", bucket, "--notification-configuration",
		`{"QueueConfigurations":[{"Id":"activity","QueueArn":"`+queueARN+`","Events":`+
			`["s3:ObjectTagging:*","s3:ObjectAcl:Put","s3:MultipartUpload:*","s3:ObjectRestore:*"]}]}`))

	local := writeJSONFile(t, "activity-object.json", `{}`)
	runCLI(t, awsCLI("s3api", "put-object", "--bucket", bucket, "--key", "doc", "--body", local))
	runCLI(t, awsCLI("s3api", "put-object-tagging", "--bucket", bucket, "--key", "doc", "--tagging", "TagSet=[{Key=stage,Value=draft}]"))
	runCLI(t, awsCLI("s3api", "put-object-acl", "--bucket", bucket, "--key", "doc", "--acl", "private"))
	runCLI(t, awsCLI("s3api", "put-object-acl", "--bucket", bucket, "--key", "doc", "--acl", "authenticated-read"))
	uploadID := strings.TrimSpace(runCLI(t, awsCLI("s3api", "create-multipart-upload", "--bucket", bucket, "--key", "parts",
		"--query", "UploadId", "--output", "text")))
	runCLI(t, awsCLI("s3api", "upload-part", "--bucket", bucket, "--key", "parts", "--upload-id", uploadID,
		"--part-number", "1", "--body", local))
	runCLI(t, awsCLI("s3api", "abort-multipart-upload", "--bucket", bucket, "--key", "parts", "--upload-id", uploadID))
	runCLI(t, awsCLI("s3api", "put-object", "--bucket", bucket, "--key", "cold", "--body", local, "--storage-class", "DEEP_ARCHIVE"))
	runCLI(t, awsCLI("s3api", "restore-object", "--bucket", bucket, "--key", "cold", "--restore-request", "Days=1"))

	type record struct {
		EventName string `json:"eventName"`
		S3        struct {
			ConfigurationID string `json:"configurationId"`
			Object          struct {
				Key string `json:"key"`
			} `json:"object"`
		} `json:"s3"`
		MultipartUploadEventData struct {
			UploadID   string `json:"uploadId"`
			PartNumber int    `json:"partNumber"`
			PartSize   int64  `json:"partSize"`
		} `json:"multipartUploadEventData"`
	}
	want := []string{"ObjectTagging:Put doc", "ObjectAcl:Put doc", "MultipartUpload:PartUploaded parts",
		"MultipartUpload:Aborted parts", "ObjectRestore:Post cold", "ObjectRestore:Completed cold"}
	seen := map[string]record{}
	for len(seen) < len(want) {
		var received struct {
			Messages []struct {
				Body string `json:"Body"`
			} `json:"Messages"`
		}
		require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("sqs", "receive-message", "--queue-url", queueURL,
			"--wait-time-seconds", "20", "--max-number-of-messages", "10"))), &received))
		require.NotEmpty(t, received.Messages, "seen %v", seen)
		for _, message := range received.Messages {
			var envelope struct {
				Records []record `json:"Records"`
			}
			if json.Unmarshal([]byte(message.Body), &envelope) != nil || len(envelope.Records) == 0 {
				continue
			}
			rec := envelope.Records[0]
			name := rec.EventName + " " + rec.S3.Object.Key
			require.NotContains(t, seen, name, "each operation notifies once")
			assert.Equal(t, "activity", rec.S3.ConfigurationID)
			seen[name] = rec
		}
	}
	names := make([]string, 0, len(seen))
	for name := range seen {
		names = append(names, name)
	}
	assert.ElementsMatch(t, want, names, "the private ACL the object already had sends nothing")
	part := seen["MultipartUpload:PartUploaded parts"].MultipartUploadEventData
	assert.Equal(t, uploadID, part.UploadID)
	assert.Equal(t, 1, part.PartNumber)
	assert.Equal(t, int64(len(`{}`)), part.PartSize)
	assert.Equal(t, uploadID, seen["MultipartUpload:Aborted parts"].MultipartUploadEventData.UploadID)
}
