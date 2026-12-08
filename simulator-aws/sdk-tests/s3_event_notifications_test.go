package aws_sdk_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	sqstypes "github.com/aws/aws-sdk-go-v2/service/sqs/types"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func queueArnAndURL(t *testing.T, sqsClient *sqs.Client, name string) (url, arn string) {
	t.Helper()
	name = uniquename.New(name)
	create, err := sqsClient.CreateQueue(ctx, &sqs.CreateQueueInput{QueueName: aws.String(name)})
	require.NoError(t, err)
	url = aws.ToString(create.QueueUrl)
	attrs, err := sqsClient.GetQueueAttributes(ctx, &sqs.GetQueueAttributesInput{
		QueueUrl:       aws.String(url),
		AttributeNames: []sqstypes.QueueAttributeName{sqstypes.QueueAttributeNameQueueArn},
	})
	require.NoError(t, err)
	arn = attrs.Attributes[string(sqstypes.QueueAttributeNameQueueArn)]
	require.NotEmpty(t, arn, "queue must expose its ARN")
	return url, arn
}

// receiveOne long-polls a queue for a single message body: S3 enqueues the
// event after the PutObject response, and the receive returns the moment it
// lands.
func receiveOne(t *testing.T, sqsClient *sqs.Client, url string, wait int32) (string, bool) {
	t.Helper()
	recv, err := sqsClient.ReceiveMessage(ctx, &sqs.ReceiveMessageInput{
		QueueUrl:            aws.String(url),
		MaxNumberOfMessages: 1,
		WaitTimeSeconds:     wait,
	})
	require.NoError(t, err)
	if len(recv.Messages) > 0 {
		return aws.ToString(recv.Messages[0].Body), true
	}
	return "", false
}

type s3EventRecord struct {
	EventVersion string `json:"eventVersion"`
	EventName    string `json:"eventName"`
	EventSource  string `json:"eventSource"`
	UserIdentity struct {
		PrincipalID string `json:"principalId"`
	} `json:"userIdentity"`
	S3 struct {
		ConfigurationID string `json:"configurationId"`
		Bucket          struct {
			Name string `json:"name"`
		} `json:"bucket"`
		Object struct {
			Key       string `json:"key"`
			VersionID string `json:"versionId"`
		} `json:"object"`
	} `json:"s3"`
	ReplicationEventData struct {
		ReplicationRuleID string `json:"replicationRuleId"`
		DestinationBucket string `json:"destinationBucket"`
		S3Operation       string `json:"s3Operation"`
		RequestTime       string `json:"requestTime"`
		FailureReason     string `json:"failureReason"`
	} `json:"replicationEventData"`
}

func s3EventRecordOf(t *testing.T, body string) s3EventRecord {
	t.Helper()
	var envelope struct {
		Records []s3EventRecord `json:"Records"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &envelope))
	require.Len(t, envelope.Records, 1)
	return envelope.Records[0]
}

// s3NotifiedQueue makes a queue whose policy admits Amazon S3 from bucket,
// gives bucket the notification configuration configure builds for the
// queue's ARN, and takes the s3:TestEvent the configuration sends.
func s3NotifiedQueue(t *testing.T, bucket string, configure func(queueARN string) *s3types.NotificationConfiguration) string {
	t.Helper()
	sqsc := sqsClient()
	url, arn := queueArnAndURL(t, sqsc, "evt-q")
	_, err := sqsc.SetQueueAttributes(ctx, &sqs.SetQueueAttributesInput{
		QueueUrl: aws.String(url),
		Attributes: map[string]string{string(sqstypes.QueueAttributeNamePolicy): fmt.Sprintf(
			`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"s3.amazonaws.com"},`+
				`"Action":"sqs:SendMessage","Resource":%q,"Condition":{"ArnLike":{"aws:SourceArn":%q}}}]}`, arn, "arn:aws:s3:::"+bucket)},
	})
	require.NoError(t, err)
	_, err = s3Client().PutBucketNotificationConfiguration(ctx, &s3.PutBucketNotificationConfigurationInput{
		Bucket: aws.String(bucket), NotificationConfiguration: configure(arn),
	})
	require.NoError(t, err)
	_, got := receiveOne(t, sqsc, url, 20)
	require.True(t, got, "S3 sends the validated queue a test event")
	return url
}

// TestS3_EventNotification_FiltersAndCreateEvents gives a queue configuration
// no Id, which Amazon S3 assigns and names in each record's
// configurationId, and a prefix and suffix filter, which keep the queue from
// hearing about other keys. CopyObject and CompleteMultipartUpload notify
// under their own event names.
func TestS3_EventNotification_FiltersAndCreateEvents(t *testing.T) {
	t.Parallel()
	c := s3Client()
	bucket := uniquename.New("evt-filter-bucket")
	s3CreateBucket(t, c, bucket)
	url := s3NotifiedQueue(t, bucket, func(queueARN string) *s3types.NotificationConfiguration {
		return &s3types.NotificationConfiguration{QueueConfigurations: []s3types.QueueConfiguration{{
			QueueArn: aws.String(queueARN), Events: []s3types.Event{"s3:ObjectCreated:*"},
			Filter: &s3types.NotificationConfigurationFilter{Key: &s3types.S3KeyFilter{FilterRules: []s3types.FilterRule{
				{Name: s3types.FilterRuleNamePrefix, Value: aws.String("in/")},
				{Name: s3types.FilterRuleNameSuffix, Value: aws.String(".txt")},
			}}},
		}}}
	})
	stored, err := c.GetBucketNotificationConfiguration(ctx, &s3.GetBucketNotificationConfigurationInput{Bucket: aws.String(bucket)})
	require.NoError(t, err)
	require.Len(t, stored.QueueConfigurations, 1)
	assignedID := aws.ToString(stored.QueueConfigurations[0].Id)
	assert.NotEmpty(t, assignedID, "Amazon S3 assigns an Id to a configuration that names none")
	require.NotNil(t, stored.QueueConfigurations[0].Filter)
	assert.Len(t, stored.QueueConfigurations[0].Filter.Key.FilterRules, 2)

	put := func(key string) {
		_, err := c.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String(key), Body: bytes.NewReader([]byte("x"))})
		require.NoError(t, err)
	}
	put("out/a.txt")
	put("in/a.bin")
	put("in/source.txt")
	_, err = c.CopyObject(ctx, &s3.CopyObjectInput{Bucket: aws.String(bucket), Key: aws.String("in/copy.txt"),
		CopySource: aws.String(bucket + "/in/source.txt")})
	require.NoError(t, err)
	upload, err := c.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{Bucket: aws.String(bucket), Key: aws.String("in/parts.txt")})
	require.NoError(t, err)
	part, err := c.UploadPart(ctx, &s3.UploadPartInput{Bucket: aws.String(bucket), Key: aws.String("in/parts.txt"),
		UploadId: upload.UploadId, PartNumber: aws.Int32(1), Body: bytes.NewReader([]byte("part"))})
	require.NoError(t, err)
	_, err = c.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{Bucket: aws.String(bucket), Key: aws.String("in/parts.txt"),
		UploadId: upload.UploadId, MultipartUpload: &s3types.CompletedMultipartUpload{
			Parts: []s3types.CompletedPart{{ETag: part.ETag, PartNumber: aws.Int32(1)}},
		}})
	require.NoError(t, err)

	want := map[string]string{
		"in/source.txt": "ObjectCreated:Put",
		"in/copy.txt":   "ObjectCreated:Copy",
		"in/parts.txt":  "ObjectCreated:CompleteMultipartUpload",
	}
	got := map[string]string{}
	for len(got) < len(want) {
		body, ok := receiveOne(t, sqsClient(), url, 20)
		require.True(t, ok, "S3 delivers every write the filter admits; got %v", got)
		rec := s3EventRecordOf(t, body)
		assert.Equal(t, assignedID, rec.S3.ConfigurationID)
		got[rec.S3.Object.Key] = rec.EventName
	}
	assert.Equal(t, want, got, "the filter keeps out/a.txt and in/a.bin from the queue")
}

// TestS3_EventNotification_SQSDelivery expects a QueueConfiguration on
// s3:ObjectCreated:* to deliver an S3 event record to a queue whose policy
// admits s3.amazonaws.com (Principal Service with ArnLike SourceArn), and
// nothing to a queue without that policy.
func TestS3_EventNotification_SQSDelivery(t *testing.T) {
	t.Parallel()
	s3c := s3Client()
	sqsc := sqsClient()

	bucket := uniquename.New("evt-notify-bucket")
	_, err := s3c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket)})
	require.NoError(t, err)
	bucketArn := "arn:aws:s3:::" + bucket

	allowedURL, allowedARN := queueArnAndURL(t, sqsc, "evt-allowed-q")
	policy := fmt.Sprintf(`{
      "Version": "2012-10-17",
      "Statement": [{
        "Effect": "Allow",
        "Principal": {"Service": "s3.amazonaws.com"},
        "Action": "sqs:SendMessage",
        "Resource": %q,
        "Condition": {"ArnLike": {"aws:SourceArn": %q}}
      }]
    }`, allowedARN, bucketArn)
	_, err = sqsc.SetQueueAttributes(ctx, &sqs.SetQueueAttributesInput{
		QueueUrl:   aws.String(allowedURL),
		Attributes: map[string]string{string(sqstypes.QueueAttributeNamePolicy): policy},
	})
	require.NoError(t, err)

	// Without a queue policy, Amazon S3 may not deliver.
	deniedURL, deniedARN := queueArnAndURL(t, sqsc, "evt-denied-q")
	both := &s3types.NotificationConfiguration{
		QueueConfigurations: []s3types.QueueConfiguration{
			{
				Id:       aws.String("allowed"),
				QueueArn: aws.String(allowedARN),
				Events:   []s3types.Event{"s3:ObjectCreated:*"},
				Filter:   &s3types.NotificationConfigurationFilter{Key: &s3types.S3KeyFilter{FilterRules: []s3types.FilterRule{{Name: s3types.FilterRuleNamePrefix, Value: aws.String("allowed/")}}}},
			},
			{
				Id:       aws.String("denied"),
				QueueArn: aws.String(deniedARN),
				Events:   []s3types.Event{"s3:ObjectCreated:*"},
				Filter:   &s3types.NotificationConfigurationFilter{Key: &s3types.S3KeyFilter{FilterRules: []s3types.FilterRule{{Name: s3types.FilterRuleNamePrefix, Value: aws.String("denied/")}}}},
			},
		},
	}

	// Amazon S3 validates every destination before it stores a
	// configuration, and refuses the whole configuration when one of them
	// does not admit it.
	_, err = s3c.PutBucketNotificationConfiguration(ctx, &s3.PutBucketNotificationConfigurationInput{
		Bucket:                    aws.String(bucket),
		NotificationConfiguration: both,
	})
	requireAWSErrorCode(t, err, "InvalidArgument")
	assert.Contains(t, err.Error(), "Unable to validate the following destination configurations")
	stored, err := s3c.GetBucketNotificationConfiguration(ctx, &s3.GetBucketNotificationConfigurationInput{Bucket: aws.String(bucket)})
	require.NoError(t, err)
	assert.Empty(t, stored.QueueConfigurations, "a refused configuration must not be stored")

	// A validated configuration sends each destination an s3:TestEvent.
	_, err = s3c.PutBucketNotificationConfiguration(ctx, &s3.PutBucketNotificationConfigurationInput{
		Bucket: aws.String(bucket),
		NotificationConfiguration: &s3types.NotificationConfiguration{
			QueueConfigurations: both.QueueConfigurations[:1],
		},
	})
	require.NoError(t, err)
	testEvent, got := receiveOne(t, sqsc, allowedURL, 20)
	require.True(t, got, "S3 must send the validated queue a test event")
	var probe struct {
		Service string `json:"Service"`
		Event   string `json:"Event"`
		Bucket  string `json:"Bucket"`
	}
	require.NoError(t, json.Unmarshal([]byte(testEvent), &probe))
	assert.Equal(t, "Amazon S3", probe.Service)
	assert.Equal(t, "s3:TestEvent", probe.Event)
	assert.Equal(t, bucket, probe.Bucket)

	// Skipping destination validation stores the configuration as given; the
	// policy-less queue is then refused at delivery time instead.
	_, err = s3c.PutBucketNotificationConfiguration(ctx, &s3.PutBucketNotificationConfigurationInput{
		Bucket:                    aws.String(bucket),
		SkipDestinationValidation: aws.Bool(true),
		NotificationConfiguration: both,
	})
	require.NoError(t, err)

	// Amazon S3 refuses two configurations that can both hear one event about
	// one key, so each queue filters on a prefix of its own. The denied
	// queue's write goes first: PutObject dispatches its notifications before
	// it returns.
	for _, key := range []string{"denied/object.txt", "allowed/object.txt"} {
		_, err = s3c.PutObject(ctx, &s3.PutObjectInput{
			Bucket: aws.String(bucket),
			Key:    aws.String(key),
			Body:   bytes.NewReader([]byte("payload")),
		})
		require.NoError(t, err)
	}

	body, got := receiveOne(t, sqsc, allowedURL, 20)
	require.True(t, got, "S3 must deliver the event to the authorized queue")

	rec := s3EventRecordOf(t, body)
	assert.Equal(t, "aws:s3", rec.EventSource)
	assert.Equal(t, "ObjectCreated:Put", rec.EventName)
	assert.Equal(t, bucket, rec.S3.Bucket.Name)
	assert.Equal(t, "allowed/object.txt", rec.S3.Object.Key)
	assert.Equal(t, "allowed", rec.S3.ConfigurationID)

	// Negative: the policy-less queue receives nothing. S3 dispatched its
	// event before the authorized queue's, which has already delivered.
	_, got = receiveOne(t, sqsc, deniedURL, 1)
	assert.False(t, got, "S3 must NOT deliver to a queue whose policy does not admit it")
}
