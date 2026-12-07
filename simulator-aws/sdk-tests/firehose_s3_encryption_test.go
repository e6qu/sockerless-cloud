package aws_sdk_test

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/firehose"
	firehosetypes "github.com/aws/aws-sdk-go-v2/service/firehose/types"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	sqstypes "github.com/aws/aws-sdk-go-v2/service/sqs/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestFirehose_S3DeliveryEncryptsWithTheDestinationKey: a destination whose
// EncryptionConfiguration names an AWS KMS key delivers SSE-KMS objects under
// it, writing as the stream's role, so delivery waits until the role may
// call kms:GenerateDataKey through Amazon S3 as firehose-controlling-access
// grants it.
func TestFirehose_S3DeliveryEncryptsWithTheDestinationKey(t *testing.T) {
	t.Parallel()
	const name = "sdk-firehose-sse-kms"
	bucket := s3SSEBucket(t, "firehose-sse-kms")
	bucketARN := "arn:aws:s3:::" + bucket
	keyArn := s3SSEKey(t)
	s3c := s3Client()
	sqsc := sqsClient()
	iamc := iamClient()

	queueURL, queueARN := queueArnAndURL(t, sqsc, "firehose-sse-kms-q")
	_, err := sqsc.SetQueueAttributes(ctx, &sqs.SetQueueAttributesInput{
		QueueUrl: aws.String(queueURL),
		Attributes: map[string]string{string(sqstypes.QueueAttributeNamePolicy): fmt.Sprintf(`{"Version":"2012-10-17","Statement":[{
			"Effect":"Allow","Principal":{"Service":"s3.amazonaws.com"},"Action":"sqs:SendMessage","Resource":%q,
			"Condition":{"ArnLike":{"aws:SourceArn":%q}}}]}`, queueARN, bucketARN)},
	})
	require.NoError(t, err)
	_, err = s3c.PutBucketNotificationConfiguration(ctx, &s3.PutBucketNotificationConfigurationInput{
		Bucket: aws.String(bucket),
		NotificationConfiguration: &s3types.NotificationConfiguration{QueueConfigurations: []s3types.QueueConfiguration{{
			QueueArn: aws.String(queueARN), Events: []s3types.Event{"s3:ObjectCreated:*"},
		}}},
	})
	require.NoError(t, err)
	_, got := receiveOne(t, sqsc, queueURL, 20)
	require.True(t, got, "Amazon S3 sends the validated queue a test event")

	roleARN := createFirehoseServiceRole(t, name+"-delivery", "firehose.amazonaws.com",
		[]string{"s3:GetBucketLocation", "s3:ListBucket", "s3:PutObject"},
		[]string{bucketARN, bucketARN + "/*"})
	client := firehoseClient()
	_, err = client.CreateDeliveryStream(ctx, &firehose.CreateDeliveryStreamInput{
		DeliveryStreamName: aws.String(name),
		ExtendedS3DestinationConfiguration: &firehosetypes.ExtendedS3DestinationConfiguration{
			BucketARN:      aws.String(bucketARN),
			RoleARN:        aws.String(roleARN),
			BufferingHints: &firehosetypes.BufferingHints{IntervalInSeconds: aws.Int32(0), SizeInMBs: aws.Int32(1)},
			EncryptionConfiguration: &firehosetypes.EncryptionConfiguration{
				KMSEncryptionConfig: &firehosetypes.KMSEncryptionConfig{AWSKMSKeyARN: aws.String(keyArn)},
			},
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = client.DeleteDeliveryStream(ctx, &firehose.DeleteDeliveryStreamInput{
			DeliveryStreamName: aws.String(name), AllowForceDelete: aws.Bool(true),
		})
	})
	described, err := client.DescribeDeliveryStream(ctx, &firehose.DescribeDeliveryStreamInput{DeliveryStreamName: aws.String(name)})
	require.NoError(t, err)
	require.Len(t, described.DeliveryStreamDescription.Destinations, 1)
	destination := described.DeliveryStreamDescription.Destinations[0].ExtendedS3DestinationDescription
	require.NotNil(t, destination)
	require.NotNil(t, destination.EncryptionConfiguration.KMSEncryptionConfig)
	assert.Equal(t, keyArn, aws.ToString(destination.EncryptionConfiguration.KMSEncryptionConfig.AWSKMSKeyARN))

	_, err = client.PutRecord(ctx, &firehose.PutRecordInput{
		DeliveryStreamName: aws.String(name), Record: &firehosetypes.Record{Data: []byte("sealed\n")},
	})
	require.NoError(t, err)
	listed, err := s3c.ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: aws.String(bucket)})
	require.NoError(t, err)
	assert.Empty(t, listed.Contents, "the role may not generate a data key under the destination key yet")

	policy, err := json.Marshal(map[string]any{
		"Version": "2012-10-17",
		"Statement": []map[string]any{
			{"Effect": "Allow", "Action": []string{"s3:GetBucketLocation", "s3:ListBucket", "s3:PutObject"},
				"Resource": []string{bucketARN, bucketARN + "/*"}},
			{"Effect": "Allow", "Action": []string{"kms:GenerateDataKey", "kms:Decrypt"}, "Resource": keyArn,
				"Condition": map[string]any{"StringEquals": map[string]string{"kms:ViaService": "s3.us-east-1.amazonaws.com"}}},
		},
	})
	require.NoError(t, err)
	_, err = iamc.PutRolePolicy(ctx, &iam.PutRolePolicyInput{
		RoleName: aws.String(name + "-delivery"), PolicyName: aws.String("delivery"), PolicyDocument: aws.String(string(policy)),
	})
	require.NoError(t, err)
	_, got = receiveOne(t, sqsc, queueURL, 20)
	require.True(t, got, "Firehose delivers the held record once the role may use the key")

	assert.Equal(t, "sealed\n", readOnlyS3ObjectWithPrefix(t, bucket, ""))
	listed, err = s3c.ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: aws.String(bucket)})
	require.NoError(t, err)
	require.Len(t, listed.Contents, 1)
	head, err := s3c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: listed.Contents[0].Key})
	require.NoError(t, err)
	assert.Equal(t, s3types.ServerSideEncryptionAwsKms, head.ServerSideEncryption)
	assert.Equal(t, keyArn, aws.ToString(head.SSEKMSKeyId))
}
