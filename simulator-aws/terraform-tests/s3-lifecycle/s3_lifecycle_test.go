package s3lifecycle_test

import (
	"context"
	"encoding/json"
	"errors"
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

// TestS3LifecycleTerraform applies aws_s3_bucket_lifecycle_configuration
// with rules dated in the past over two objects the stack wrote first: S3
// Lifecycle expires the one under stale/ and moves the one under archive/ to
// S3 Glacier Deep Archive, and notifies the bucket's queue of each. The
// aws_s3_object data source reads a later object's expiration back.
func TestS3LifecycleTerraform(t *testing.T) {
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

	type record struct {
		EventName string `json:"eventName"`
		S3        struct {
			Object struct {
				Key string `json:"key"`
			} `json:"object"`
		} `json:"s3"`
	}
	events := map[string]string{}
	for len(events) < 2 {
		received, err := queues.ReceiveMessage(ctx, &sqs.ReceiveMessageInput{QueueUrl: aws.String(outputs["queue_url"].Value),
			MaxNumberOfMessages: 10, WaitTimeSeconds: 20})
		require.NoError(t, err)
		require.NotEmpty(t, received.Messages, "S3 Lifecycle notifies both actions; got %v", events)
		for _, message := range received.Messages {
			var envelope struct {
				Records []record `json:"Records"`
			}
			require.NoError(t, json.Unmarshal([]byte(aws.ToString(message.Body)), &envelope))
			for _, rec := range envelope.Records {
				events[rec.S3.Object.Key] = rec.EventName
			}
		}
	}
	assert.Equal(t, "LifecycleExpiration:Delete", events["stale/app.log"])
	assert.Equal(t, "LifecycleTransition", events["archive/app.log"])

	_, err := objects.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String("tf-lifecycle-logs"), Key: aws.String("stale/app.log")})
	var notFound *s3types.NotFound
	assert.True(t, errors.As(err, &notFound), "S3 Lifecycle deleted stale/app.log for good: %v", err)
	head, err := objects.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String("tf-lifecycle-logs"), Key: aws.String("archive/app.log")})
	require.NoError(t, err)
	assert.Equal(t, s3types.StorageClassDeepArchive, head.StorageClass)

	assert.Regexp(t, `^expiry-date="[A-Z][a-z]{2}, \d{2} [A-Z][a-z]{2} \d{4} 00:00:00 GMT", rule-id="expire-recent"$`,
		outputs["recent_expiration"].Value, "the data source reads x-amz-expiration back")
}
