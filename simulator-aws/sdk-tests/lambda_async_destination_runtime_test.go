package aws_sdk_test

import (
	"encoding/json"
	"fmt"
	"regexp"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	"github.com/aws/aws-sdk-go-v2/service/eventbridge"
	ebtypes "github.com/aws/aws-sdk-go-v2/service/eventbridge/types"
	"github.com/aws/aws-sdk-go-v2/service/lambda"
	lambdatypes "github.com/aws/aws-sdk-go-v2/service/lambda/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	sqstypes "github.com/aws/aws-sdk-go-v2/service/sqs/types"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestLambda_AsyncFailureDestinationRuntime_SDK expects a failing function with
// zero retries to send its invocation record to the Amazon SQS OnFailure
// destination, as the execution role, whose policy allows sqs:SendMessage.
func TestLambda_AsyncFailureDestinationRuntime_SDK(t *testing.T) {
	t.Parallel()
	lambdaClient := lambdaClient()
	sqsClient := sqsClient()
	functionName := "async-failure-destination"
	queueName := "lambda-async-failure-destination"

	_, err := lambdaClient.CreateFunction(ctx, &lambda.CreateFunctionInput{
		FunctionName: aws.String(functionName),
		Role:         aws.String(lambdaRole(t, "sqs:SendMessage")),
		Runtime:      lambdatypes.RuntimeNodejs20x,
		Handler:      aws.String("index.handler"),
		Code: &lambdatypes.FunctionCode{ZipFile: lambdaNodeSourceZip(t,
			`exports.handler = async () => { throw new Error("destination failure"); };`)},
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = lambdaClient.DeleteFunction(ctx, &lambda.DeleteFunctionInput{FunctionName: aws.String(functionName)})
	})

	queue, err := sqsClient.CreateQueue(ctx, &sqs.CreateQueueInput{QueueName: aws.String(queueName)})
	require.NoError(t, err)
	queueURL := aws.ToString(queue.QueueUrl)
	t.Cleanup(func() {
		_, _ = sqsClient.DeleteQueue(ctx, &sqs.DeleteQueueInput{QueueUrl: aws.String(queueURL)})
	})
	attributes, err := sqsClient.GetQueueAttributes(ctx, &sqs.GetQueueAttributesInput{
		QueueUrl:       aws.String(queueURL),
		AttributeNames: []sqstypes.QueueAttributeName{sqstypes.QueueAttributeNameQueueArn},
	})
	require.NoError(t, err)
	queueARN := attributes.Attributes[string(sqstypes.QueueAttributeNameQueueArn)]

	_, err = lambdaClient.PutFunctionEventInvokeConfig(ctx, &lambda.PutFunctionEventInvokeConfigInput{
		FunctionName:         aws.String(functionName),
		MaximumRetryAttempts: aws.Int32(0),
		DestinationConfig: &lambdatypes.DestinationConfig{
			OnFailure: &lambdatypes.OnFailure{Destination: aws.String(queueARN)},
		},
	})
	require.NoError(t, err)

	invocationPayload := []byte(`{"source":"official-sdk","value":42}`)
	invoked, err := lambdaClient.Invoke(ctx, &lambda.InvokeInput{
		FunctionName:   aws.String(functionName),
		InvocationType: lambdatypes.InvocationTypeEvent,
		Payload:        invocationPayload,
	})
	require.NoError(t, err)
	assert.Equal(t, int32(202), invoked.StatusCode)

	destinationMessage := aws.ToString(receiveSQSMessages(t, sqsClient, aws.String(queueURL), 1, 20*time.Second)[0].Body)

	var record struct {
		Version         string         `json:"version"`
		RequestContext  map[string]any `json:"requestContext"`
		RequestPayload  map[string]any `json:"requestPayload"`
		ResponseContext map[string]any `json:"responseContext"`
		ResponsePayload map[string]any `json:"responsePayload"`
	}
	require.NoError(t, json.Unmarshal([]byte(destinationMessage), &record))
	assert.Equal(t, "1.0", record.Version)
	assert.Equal(t, "official-sdk", record.RequestPayload["source"])
	assert.Equal(t, "RetriesExhausted", record.RequestContext["condition"])
	assert.Equal(t, float64(1), record.RequestContext["approximateInvokeCount"])
	assert.Equal(t, "Unhandled", record.ResponseContext["functionError"])
	assert.Contains(t, record.ResponsePayload["errorMessage"], "destination failure")
}

// TestLambda_AsyncDestinationNeedsTheRolesPermission_SDK expects AWS Lambda to
// send an invocation record as the execution role: a role not allowed
// sqs:SendMessage delivers nothing, and DestinationDeliveryFailures counts the
// refusal.
func TestLambda_AsyncDestinationNeedsTheRolesPermission_SDK(t *testing.T) {
	t.Parallel()
	lambdaAPI := lambdaClient()
	sqsAPI := sqsClient()
	functionName := uniquename.New("async-destination-denied")

	_, err := lambdaAPI.CreateFunction(ctx, &lambda.CreateFunctionInput{
		FunctionName: aws.String(functionName),
		Role:         aws.String(serviceRole(t, "lambda.amazonaws.com")),
		Runtime:      lambdatypes.RuntimeNodejs20x,
		Handler:      aws.String("index.handler"),
		Code: &lambdatypes.FunctionCode{ZipFile: lambdaNodeSourceZip(t,
			`exports.handler = async () => ({ delivered: true });`)},
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = lambdaAPI.DeleteFunction(ctx, &lambda.DeleteFunctionInput{FunctionName: aws.String(functionName)})
	})

	queue, err := sqsAPI.CreateQueue(ctx, &sqs.CreateQueueInput{QueueName: aws.String(uniquename.New("lambda-destination-denied"))})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = sqsAPI.DeleteQueue(ctx, &sqs.DeleteQueueInput{QueueUrl: queue.QueueUrl}) })
	attributes, err := sqsAPI.GetQueueAttributes(ctx, &sqs.GetQueueAttributesInput{
		QueueUrl:       queue.QueueUrl,
		AttributeNames: []sqstypes.QueueAttributeName{sqstypes.QueueAttributeNameQueueArn},
	})
	require.NoError(t, err)

	// Both outcomes name the queue, so whichever record Lambda sends, the role may
	// not send it.
	queueARN := aws.String(attributes.Attributes[string(sqstypes.QueueAttributeNameQueueArn)])
	_, err = lambdaAPI.PutFunctionEventInvokeConfig(ctx, &lambda.PutFunctionEventInvokeConfigInput{
		FunctionName:         aws.String(functionName),
		MaximumRetryAttempts: aws.Int32(0),
		DestinationConfig: &lambdatypes.DestinationConfig{
			OnSuccess: &lambdatypes.OnSuccess{Destination: queueARN},
			OnFailure: &lambdatypes.OnFailure{Destination: queueARN},
		},
	})
	require.NoError(t, err)

	invokedAt := time.Now().UTC().Add(-time.Minute)
	invoked, err := lambdaAPI.Invoke(ctx, &lambda.InvokeInput{
		FunctionName:   aws.String(functionName),
		InvocationType: lambdatypes.InvocationTypeEvent,
		Payload:        []byte(`{"source":"denied-destination"}`),
	})
	require.NoError(t, err)
	assert.Equal(t, int32(202), invoked.StatusCode)

	// CloudWatch has nothing to wait on for a metric, so poll until the attempt is
	// counted.
	require.Eventually(t, func() bool {
		return lambdaDestinationDeliveryFailures(t, functionName, invokedAt) >= 1
	}, 2*time.Minute, time.Second, "the refused delivery must count in DestinationDeliveryFailures")

	received, err := sqsAPI.ReceiveMessage(ctx, &sqs.ReceiveMessageInput{
		QueueUrl: queue.QueueUrl, MaxNumberOfMessages: 10, WaitTimeSeconds: 2,
	})
	require.NoError(t, err)
	assert.Empty(t, received.Messages, "a role that may not send to the queue must deliver no record")
}

// lambdaDestinationDeliveryFailures sums the function's
// DestinationDeliveryFailures metric since start.
func lambdaDestinationDeliveryFailures(t *testing.T, functionName string, start time.Time) float64 {
	t.Helper()
	stats, err := cloudwatchClient().GetMetricStatistics(ctx, &cloudwatch.GetMetricStatisticsInput{
		Namespace:  aws.String("AWS/Lambda"),
		MetricName: aws.String("DestinationDeliveryFailures"),
		Dimensions: []cwtypes.Dimension{{Name: aws.String("FunctionName"), Value: aws.String(functionName)}},
		StartTime:  aws.Time(start),
		EndTime:    aws.Time(time.Now().UTC().Add(time.Minute)),
		Period:     aws.Int32(300),
		Statistics: []cwtypes.Statistic{cwtypes.StatisticSum},
	})
	require.NoError(t, err)
	var sum float64
	for _, datapoint := range stats.Datapoints {
		sum += aws.ToFloat64(datapoint.Sum)
	}
	return sum
}

// TestLambda_AsyncFailureDestinationS3_SDK expects a failing function's
// invocation record in its Amazon S3 OnFailure bucket, written as the
// execution role under the key invocation-async-retain-records names.
func TestLambda_AsyncFailureDestinationS3_SDK(t *testing.T) {
	t.Parallel()
	lambdaAPI := lambdaClient()
	s3API := s3Client()
	sqsAPI := sqsClient()
	functionName := uniquename.New("async-s3-destination")
	bucket := uniquename.New("lambda-async-records")
	bucketARN := "arn:aws:s3:::" + bucket

	_, err := s3API.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket)})
	require.NoError(t, err)
	t.Cleanup(func() {
		listed, _ := s3API.ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: aws.String(bucket)})
		if listed != nil {
			for _, object := range listed.Contents {
				_, _ = s3API.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(bucket), Key: object.Key})
			}
		}
		_, _ = s3API.DeleteBucket(ctx, &s3.DeleteBucketInput{Bucket: aws.String(bucket)})
	})
	queueURL, queueARN := queueArnAndURL(t, sqsAPI, "lambda-async-records-q")
	_, err = sqsAPI.SetQueueAttributes(ctx, &sqs.SetQueueAttributesInput{
		QueueUrl: aws.String(queueURL),
		Attributes: map[string]string{string(sqstypes.QueueAttributeNamePolicy): fmt.Sprintf(`{"Version":"2012-10-17","Statement":[{
			"Effect":"Allow","Principal":{"Service":"s3.amazonaws.com"},"Action":"sqs:SendMessage","Resource":%q,
			"Condition":{"ArnLike":{"aws:SourceArn":%q}}}]}`, queueARN, bucketARN)},
	})
	require.NoError(t, err)
	_, err = s3API.PutBucketNotificationConfiguration(ctx, &s3.PutBucketNotificationConfigurationInput{
		Bucket: aws.String(bucket),
		NotificationConfiguration: &s3types.NotificationConfiguration{QueueConfigurations: []s3types.QueueConfiguration{{
			QueueArn: aws.String(queueARN), Events: []s3types.Event{"s3:ObjectCreated:*"},
		}}},
	})
	require.NoError(t, err)
	_, got := receiveOne(t, sqsAPI, queueURL, 20)
	require.True(t, got, "Amazon S3 sends the validated queue a test event")

	_, err = lambdaAPI.CreateFunction(ctx, &lambda.CreateFunctionInput{
		FunctionName: aws.String(functionName),
		Role:         aws.String(lambdaRole(t, "s3:PutObject", "s3:ListBucket")),
		Runtime:      lambdatypes.RuntimeNodejs20x,
		Handler:      aws.String("index.handler"),
		Code: &lambdatypes.FunctionCode{ZipFile: lambdaNodeSourceZip(t,
			`exports.handler = async () => { throw new Error("recorded in s3"); };`)},
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = lambdaAPI.DeleteFunction(ctx, &lambda.DeleteFunctionInput{FunctionName: aws.String(functionName)})
	})
	_, err = lambdaAPI.PutFunctionEventInvokeConfig(ctx, &lambda.PutFunctionEventInvokeConfigInput{
		FunctionName:         aws.String(functionName),
		MaximumRetryAttempts: aws.Int32(0),
		DestinationConfig: &lambdatypes.DestinationConfig{
			OnFailure: &lambdatypes.OnFailure{Destination: aws.String(bucketARN)},
		},
	})
	require.NoError(t, err)

	_, err = lambdaAPI.Invoke(ctx, &lambda.InvokeInput{
		FunctionName:   aws.String(functionName),
		InvocationType: lambdatypes.InvocationTypeEvent,
		Payload:        []byte(`{"source":"s3-destination"}`),
	})
	require.NoError(t, err)

	body, got := receiveOne(t, sqsAPI, queueURL, 20)
	require.True(t, got, "Lambda writes the invocation record to the bucket")
	var notification struct {
		Records []struct {
			S3 struct {
				Object struct {
					Key string `json:"key"`
				} `json:"object"`
			} `json:"s3"`
		}
	}
	require.NoError(t, json.Unmarshal([]byte(body), &notification), body)
	require.Len(t, notification.Records, 1, body)
	key := notification.Records[0].S3.Object.Key
	assert.Regexp(t, `^aws/lambda/async/`+regexp.QuoteMeta(functionName)+
		`/\d{4}/\d{2}/\d{2}/\d{4}-\d{2}-\d{2}T\d{2}\.\d{2}\.\d{2}-[0-9a-f-]{36}$`, key)

	object, err := s3API.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(bucket), Key: aws.String(key)})
	require.NoError(t, err)
	defer func() { _ = object.Body.Close() }()
	var record struct {
		RequestContext  map[string]any `json:"requestContext"`
		RequestPayload  map[string]any `json:"requestPayload"`
		ResponseContext map[string]any `json:"responseContext"`
	}
	require.NoError(t, json.NewDecoder(object.Body).Decode(&record))
	assert.Equal(t, "s3-destination", record.RequestPayload["source"])
	assert.Equal(t, "RetriesExhausted", record.RequestContext["condition"])
	assert.Equal(t, "Unhandled", record.ResponseContext["functionError"])
}

// TestLambda_AsyncSuccessDestinationEventBridge_SDK expects a successful
// invocation's record on its Amazon EventBridge OnSuccess event bus, from
// source lambda with the success detail-type and the function and bus ARNs
// as resources.
func TestLambda_AsyncSuccessDestinationEventBridge_SDK(t *testing.T) {
	t.Parallel()
	lambdaAPI := lambdaClient()
	eb := eventbridgeClient()
	sqsAPI := sqsClient()
	functionName := uniquename.New("async-eb-destination")
	busName := uniquename.New("lambda-results")

	bus, err := eb.CreateEventBus(ctx, &eventbridge.CreateEventBusInput{Name: aws.String(busName)})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = eb.DeleteEventBus(ctx, &eventbridge.DeleteEventBusInput{Name: aws.String(busName)}) })
	ruleName := uniquename.New("lambda-results-rule")
	rule, err := eb.PutRule(ctx, &eventbridge.PutRuleInput{
		Name: aws.String(ruleName), EventBusName: aws.String(busName),
		EventPattern: aws.String(`{"source":["lambda"]}`),
	})
	require.NoError(t, err)
	queueURL, queueARN := queueArnAndURL(t, sqsAPI, "lambda-results-q")
	setEBQueuePolicy(t, sqsAPI, aws.String(queueURL), queueARN, aws.ToString(rule.RuleArn))
	_, err = eb.PutTargets(ctx, &eventbridge.PutTargetsInput{
		Rule: aws.String(ruleName), EventBusName: aws.String(busName),
		Targets: []ebtypes.Target{{Id: aws.String("queue"), Arn: aws.String(queueARN)}},
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = eb.RemoveTargets(ctx, &eventbridge.RemoveTargetsInput{Rule: aws.String(ruleName), EventBusName: aws.String(busName), Ids: []string{"queue"}})
		_, _ = eb.DeleteRule(ctx, &eventbridge.DeleteRuleInput{Name: aws.String(ruleName), EventBusName: aws.String(busName)})
	})

	created, err := lambdaAPI.CreateFunction(ctx, &lambda.CreateFunctionInput{
		FunctionName: aws.String(functionName),
		Role:         aws.String(lambdaRole(t, "events:PutEvents")),
		Runtime:      lambdatypes.RuntimeNodejs20x,
		Handler:      aws.String("index.handler"),
		Code: &lambdatypes.FunctionCode{ZipFile: lambdaNodeSourceZip(t,
			`exports.handler = async () => ({ answered: true });`)},
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = lambdaAPI.DeleteFunction(ctx, &lambda.DeleteFunctionInput{FunctionName: aws.String(functionName)})
	})
	_, err = lambdaAPI.PutFunctionEventInvokeConfig(ctx, &lambda.PutFunctionEventInvokeConfigInput{
		FunctionName: aws.String(functionName),
		DestinationConfig: &lambdatypes.DestinationConfig{
			OnSuccess: &lambdatypes.OnSuccess{Destination: bus.EventBusArn},
		},
	})
	require.NoError(t, err)

	_, err = lambdaAPI.Invoke(ctx, &lambda.InvokeInput{
		FunctionName:   aws.String(functionName),
		InvocationType: lambdatypes.InvocationTypeEvent,
		Payload:        []byte(`{"source":"eventbridge-destination"}`),
	})
	require.NoError(t, err)

	body, got := receiveOne(t, sqsAPI, queueURL, 20)
	require.True(t, got, "Lambda puts the invocation record on the event bus")
	var event struct {
		Source     string   `json:"source"`
		DetailType string   `json:"detail-type"`
		Resources  []string `json:"resources"`
		Detail     struct {
			ResponsePayload map[string]any `json:"responsePayload"`
		} `json:"detail"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &event), body)
	assert.Equal(t, "lambda", event.Source)
	assert.Equal(t, "Lambda Function Invocation Result - Success", event.DetailType)
	assert.Equal(t, []string{aws.ToString(created.FunctionArn), aws.ToString(bus.EventBusArn)}, event.Resources)
	assert.Equal(t, true, event.Detail.ResponsePayload["answered"])
}
