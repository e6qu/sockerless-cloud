package s3notificationevents_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/e6qu/sockerless-cloud/simulator-aws/terraform-tests/internal/tfsim"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestS3NotificationEventsTerraform applies aws_s3_bucket_notification with a
// queue whose configuration names no id, which Amazon S3 assigns and the
// provider reads back, and a replication rule with S3 Replication metrics on.
// A copy under the filter's prefix and the failed replication of a write
// reach the queue, each naming its configuration, as do a tagging change and
// an aborted multipart upload under the tagging configuration's prefix. A
// caller's record names the caller and the request. With eventbridge on, every
// event also reaches the default bus, whose rule routes it to a second queue.
// A second configuration
// whose filters overlap is refused and leaves the first in place.
func TestS3NotificationEventsTerraform(t *testing.T) {
	env := tfsim.Start(t, ".")
	creds := credentials.NewStaticCredentialsProvider("test", "test", "")
	objects := s3.New(s3.Options{Region: "us-east-1", BaseEndpoint: aws.String(env.Endpoint), HTTPClient: env.Client, Credentials: creds})
	queues := sqs.New(sqs.Options{Region: "us-east-1", BaseEndpoint: aws.String(env.Endpoint), HTTPClient: env.Client, Credentials: creds})
	ctx := context.Background()

	env.Terraform(t, "init")
	env.Terraform(t, "apply", "-auto-approve")
	var outputs map[string]struct {
		Value string `json:"value"`
	}
	require.NoError(t, json.Unmarshal(env.Terraform(t, "output", "-json"), &outputs))
	assignedID := outputs["assigned_id"].Value
	require.NotEmpty(t, assignedID, "Amazon S3 assigns the configuration an id")
	// -detailed-exitcode exits 2 on a diff: the assigned id and the filter
	// read back as written.
	env.Terraform(t, "plan", "-detailed-exitcode")

	queueURL := aws.String(outputs["queue_url"].Value)
	for {
		drained, err := queues.ReceiveMessage(ctx, &sqs.ReceiveMessageInput{QueueUrl: queueURL, MaxNumberOfMessages: 10})
		require.NoError(t, err)
		if len(drained.Messages) == 0 {
			break
		}
	}
	_, err := objects.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String("tf-notify-source"), Key: aws.String("in/a.txt"),
		Body: strings.NewReader("a")})
	require.NoError(t, err)
	_, err = objects.CopyObject(ctx, &s3.CopyObjectInput{Bucket: aws.String("tf-notify-source"), Key: aws.String("in/copy.txt"),
		CopySource: aws.String("tf-notify-source/in/a.txt")})
	require.NoError(t, err)

	_, err = objects.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String("tf-notify-source"), Key: aws.String("tagged/b.txt"),
		Body: strings.NewReader("b")})
	require.NoError(t, err)
	_, err = objects.PutObjectTagging(ctx, &s3.PutObjectTaggingInput{Bucket: aws.String("tf-notify-source"), Key: aws.String("tagged/b.txt"),
		Tagging: &s3types.Tagging{TagSet: []s3types.Tag{{Key: aws.String("stage"), Value: aws.String("draft")}}}})
	require.NoError(t, err)
	upload, err := objects.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{Bucket: aws.String("tf-notify-source"), Key: aws.String("tagged/parts")})
	require.NoError(t, err)
	_, err = objects.AbortMultipartUpload(ctx, &s3.AbortMultipartUploadInput{Bucket: aws.String("tf-notify-source"), Key: aws.String("tagged/parts"),
		UploadId: upload.UploadId})
	require.NoError(t, err)

	type record struct {
		EventVersion string `json:"eventVersion"`
		EventName    string `json:"eventName"`
		UserIdentity struct {
			PrincipalID string `json:"principalId"`
		} `json:"userIdentity"`
		ResponseElements struct {
			RequestID string `json:"x-amz-request-id"`
		} `json:"responseElements"`
		S3 struct {
			ConfigurationID string `json:"configurationId"`
			Object          struct {
				Key string `json:"key"`
			} `json:"object"`
		} `json:"s3"`
		ReplicationEventData struct {
			FailureReason string `json:"failureReason"`
		} `json:"replicationEventData"`
	}
	required := []string{"ObjectCreated:Copy in/copy.txt", "Replication:OperationFailedReplication in/a.txt",
		"Replication:OperationFailedReplication in/copy.txt", "ObjectTagging:Put tagged/b.txt", "MultipartUpload:Aborted tagged/parts"}
	seen := map[string]record{}
	for !func() bool {
		for _, name := range required {
			if _, ok := seen[name]; !ok {
				return false
			}
		}
		return true
	}() {
		received, err := queues.ReceiveMessage(ctx, &sqs.ReceiveMessageInput{QueueUrl: queueURL, MaxNumberOfMessages: 10, WaitTimeSeconds: 20})
		require.NoError(t, err)
		require.NotEmpty(t, received.Messages, "seen %v", seen)
		for _, message := range received.Messages {
			var envelope struct {
				Records []record `json:"Records"`
			}
			require.NoError(t, json.Unmarshal([]byte(aws.ToString(message.Body)), &envelope))
			require.Len(t, envelope.Records, 1)
			rec := envelope.Records[0]
			seen[rec.EventName+" "+rec.S3.Object.Key] = rec
		}
	}
	copied := seen["ObjectCreated:Copy in/copy.txt"]
	assert.Equal(t, assignedID, copied.S3.ConfigurationID)
	assert.Equal(t, "2.7", copied.EventVersion)
	assert.NotEmpty(t, copied.UserIdentity.PrincipalID, "the record names the caller")
	assert.NotEmpty(t, copied.ResponseElements.RequestID, "the record repeats the request's x-amz-request-id")
	for _, key := range []string{"in/a.txt", "in/copy.txt"} {
		failed, ok := seen["Replication:OperationFailedReplication "+key]
		require.True(t, ok, "the failed replication of %s reaches the queue", key)
		assert.Equal(t, "replication-failures", failed.S3.ConfigurationID)
		assert.Equal(t, "DstPutObjectNotPermitted", failed.ReplicationEventData.FailureReason)
	}

	for _, name := range []string{"ObjectTagging:Put tagged/b.txt", "MultipartUpload:Aborted tagged/parts"} {
		assert.Equal(t, "tagging", seen[name].S3.ConfigurationID, name)
	}

	busQueue := aws.String(outputs["bus_queue_url"].Value)
	busEvents := map[string]string{}
	arrived := func(name string) bool {
		_, ok := busEvents[name]
		return ok
	}
	for !arrived("Object Created in/copy.txt") || !arrived("Object Tags Added tagged/b.txt") {
		received, err := queues.ReceiveMessage(ctx, &sqs.ReceiveMessageInput{QueueUrl: busQueue, MaxNumberOfMessages: 10, WaitTimeSeconds: 20})
		require.NoError(t, err)
		require.NotEmpty(t, received.Messages, "Amazon EventBridge delivers the bucket's events; seen %v", busEvents)
		for _, message := range received.Messages {
			var event struct {
				DetailType string `json:"detail-type"`
				Source     string `json:"source"`
				Detail     struct {
					Object struct {
						Key string `json:"key"`
					} `json:"object"`
					Reason string `json:"reason"`
				} `json:"detail"`
			}
			require.NoError(t, json.Unmarshal([]byte(aws.ToString(message.Body)), &event))
			assert.Equal(t, "aws.s3", event.Source)
			busEvents[event.DetailType+" "+event.Detail.Object.Key] = event.Detail.Reason
		}
	}
	assert.Equal(t, "CopyObject", busEvents["Object Created in/copy.txt"])
	assert.Equal(t, "PutObject", busEvents["Object Created in/a.txt"])

	overlapping := env.In("overlapping")
	overlapping.Terraform(t, "init")
	refused := string(overlapping.TerraformFails(t, "apply", "-auto-approve"))
	assert.Contains(t, refused, "InvalidArgument", "Amazon S3 refuses filters a key can satisfy both of")
	env.Terraform(t, "plan", "-detailed-exitcode")

	env.Terraform(t, "destroy", "-auto-approve")
}
