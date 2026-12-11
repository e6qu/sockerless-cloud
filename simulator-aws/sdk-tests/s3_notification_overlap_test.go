package aws_sdk_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	sqstypes "github.com/aws/aws-sdk-go-v2/service/sqs/types"
	"github.com/aws/smithy-go"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestS3_EventNotification_RefusesOverlappingFilters puts the valid and
// invalid configurations notification-how-to-filtering prints: two
// configurations that can both hear one event about one key are refused with
// InvalidArgument, whatever queues they name, and the bucket keeps the
// configuration it had.
func TestS3_EventNotification_RefusesOverlappingFilters(t *testing.T) {
	t.Parallel()
	c := s3Client()
	bucket := uniquename.New("evt-overlap")
	_, err := c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket)})
	require.NoError(t, err)
	sqsc := sqsClient()
	var queues [2]string
	for i := range queues {
		url, arn := queueArnAndURL(t, sqsc, "evt-overlap-q")
		_, err := sqsc.SetQueueAttributes(ctx, &sqs.SetQueueAttributesInput{QueueUrl: aws.String(url),
			Attributes: map[string]string{string(sqstypes.QueueAttributeNamePolicy): fmt.Sprintf(
				`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"s3.amazonaws.com"},`+
					`"Action":"sqs:SendMessage","Resource":%q}]}`, arn)}})
		require.NoError(t, err)
		queues[i] = arn
	}
	queue := func(i int, events []s3types.Event, rules ...s3types.FilterRule) s3types.QueueConfiguration {
		config := s3types.QueueConfiguration{QueueArn: aws.String(queues[i]), Events: events}
		if len(rules) > 0 {
			config.Filter = &s3types.NotificationConfigurationFilter{Key: &s3types.S3KeyFilter{FilterRules: rules}}
		}
		return config
	}
	prefix := func(v string) s3types.FilterRule {
		return s3types.FilterRule{Name: s3types.FilterRuleNamePrefix, Value: aws.String(v)}
	}
	suffix := func(v string) s3types.FilterRule {
		return s3types.FilterRule{Name: s3types.FilterRuleNameSuffix, Value: aws.String(v)}
	}
	created := []s3types.Event{"s3:ObjectCreated:*"}
	put := []s3types.Event{"s3:ObjectCreated:Put"}
	apply := func(configs ...s3types.QueueConfiguration) error {
		_, err := c.PutBucketNotificationConfiguration(ctx, &s3.PutBucketNotificationConfigurationInput{Bucket: aws.String(bucket),
			NotificationConfiguration: &s3types.NotificationConfiguration{QueueConfigurations: configs}})
		return err
	}

	valid := map[string][]s3types.QueueConfiguration{
		"non-overlapping prefixes":                 {queue(0, put, prefix("images/")), queue(1, put, prefix("logs/"))},
		"non-overlapping suffixes":                 {queue(0, created, suffix(".jpg")), queue(1, created, suffix(".png"))},
		"one prefix with non-overlapping suffixes": {queue(0, created, prefix("images/"), suffix(".jpg")), queue(1, created, prefix("images/"), suffix(".png"))},
		"one filter for different event types":     {queue(0, put, prefix("image/")), queue(1, []s3types.Event{"s3:ObjectRemoved:*"}, prefix("image/"))},
	}
	for name, configs := range valid {
		require.NoError(t, apply(configs...), name)
	}
	_, err = c.PutBucketNotificationConfiguration(ctx, &s3.PutBucketNotificationConfigurationInput{Bucket: aws.String(bucket),
		NotificationConfiguration: &s3types.NotificationConfiguration{QueueConfigurations: valid["non-overlapping prefixes"]}})
	require.NoError(t, err)

	invalid := map[string][]s3types.QueueConfiguration{
		"the root prefix overlaps every prefix": {queue(0, created), queue(1, created, prefix("images"))},
		"jpg and pg overlap":                    {queue(0, created, suffix("jpg")), queue(1, put, suffix("pg"))},
		"overlapping prefixes and suffixes":     {queue(0, created, prefix("images"), suffix("jpg")), queue(1, put, suffix("jpg"))},
		"two queues for one event":              {queue(0, put), queue(1, put)},
	}
	for name, configs := range invalid {
		err := apply(configs...)
		var apiErr smithy.APIError
		require.True(t, errors.As(err, &apiErr), "%s: %v", name, err)
		assert.Equal(t, "InvalidArgument", apiErr.ErrorCode(), name)
	}
	stored, err := c.GetBucketNotificationConfiguration(ctx, &s3.GetBucketNotificationConfigurationInput{Bucket: aws.String(bucket)})
	require.NoError(t, err)
	require.Len(t, stored.QueueConfigurations, 2, "a refused configuration leaves the stored one in place")
	assert.Equal(t, "images/", aws.ToString(stored.QueueConfigurations[0].Filter.Key.FilterRules[0].Value))
}
