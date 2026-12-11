package aws_sdk_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	ddbtypes "github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/aws/aws-sdk-go-v2/service/dynamodbstreams"
	streamstypes "github.com/aws/aws-sdk-go-v2/service/dynamodbstreams/types"
	"github.com/aws/aws-sdk-go-v2/service/lambda"
	lambdatypes "github.com/aws/aws-sdk-go-v2/service/lambda/types"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	sqstypes "github.com/aws/aws-sdk-go-v2/service/sqs/types"
	"github.com/aws/smithy-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func ddbStreamsClient() *dynamodbstreams.Client {
	return dynamodbstreams.NewFromConfig(sdkConfig(), func(o *dynamodbstreams.Options) {
		o.BaseEndpoint = aws.String(baseURL)
	})
}

// ddbStreamRecordBody is the dynamodb member of a stream record as AWS Lambda
// hands it to a function.
type ddbStreamRecordBody struct {
	Keys           map[string]map[string]string `json:"Keys"`
	NewImage       map[string]map[string]string `json:"NewImage"`
	OldImage       map[string]map[string]string `json:"OldImage"`
	SequenceNumber string                       `json:"SequenceNumber"`
	StreamViewType string                       `json:"StreamViewType"`
}

// createStreamTable creates a table keyed by pk with a stream of viewType and
// gives the stream's ARN.
func createStreamTable(t *testing.T, name string, viewType ddbtypes.StreamViewType) string {
	t.Helper()
	c := ddbClient()
	created, err := c.CreateTable(ctx, &dynamodb.CreateTableInput{
		TableName:            aws.String(name),
		AttributeDefinitions: []ddbtypes.AttributeDefinition{{AttributeName: aws.String("pk"), AttributeType: ddbtypes.ScalarAttributeTypeS}},
		KeySchema:            []ddbtypes.KeySchemaElement{{AttributeName: aws.String("pk"), KeyType: ddbtypes.KeyTypeHash}},
		BillingMode:          ddbtypes.BillingModePayPerRequest,
		StreamSpecification:  &ddbtypes.StreamSpecification{StreamEnabled: aws.Bool(true), StreamViewType: viewType},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = c.DeleteTable(ctx, &dynamodb.DeleteTableInput{TableName: aws.String(name)}) })
	require.NotNil(t, created.TableDescription.StreamSpecification)
	assert.Equal(t, viewType, created.TableDescription.StreamSpecification.StreamViewType)
	require.NotEmpty(t, aws.ToString(created.TableDescription.LatestStreamLabel))
	return aws.ToString(created.TableDescription.LatestStreamArn)
}

func putStreamItem(t *testing.T, table, pk, value string) {
	t.Helper()
	_, err := ddbClient().PutItem(ctx, &dynamodb.PutItemInput{
		TableName: aws.String(table),
		Item: map[string]ddbtypes.AttributeValue{
			"pk": &ddbtypes.AttributeValueMemberS{Value: pk},
			"v":  &ddbtypes.AttributeValueMemberS{Value: value},
		},
	})
	require.NoError(t, err)
}

// readStream reads the stream's only shard from TRIM_HORIZON to the last
// record it holds.
func readStream(t *testing.T, streamARN string) (records []streamstypes.Record, next *string) {
	t.Helper()
	sc := ddbStreamsClient()
	described, err := sc.DescribeStream(ctx, &dynamodbstreams.DescribeStreamInput{StreamArn: aws.String(streamARN)})
	require.NoError(t, err)
	require.Len(t, described.StreamDescription.Shards, 1)
	iterator, err := sc.GetShardIterator(ctx, &dynamodbstreams.GetShardIteratorInput{
		StreamArn: aws.String(streamARN), ShardId: described.StreamDescription.Shards[0].ShardId,
		ShardIteratorType: streamstypes.ShardIteratorTypeTrimHorizon,
	})
	require.NoError(t, err)
	page, err := sc.GetRecords(ctx, &dynamodbstreams.GetRecordsInput{ShardIterator: iterator.ShardIterator})
	require.NoError(t, err)
	return page.Records, page.NextShardIterator
}

func streamValue(image map[string]streamstypes.AttributeValue, name string) string {
	if v, ok := image[name].(*streamstypes.AttributeValueMemberS); ok {
		return v.Value
	}
	return ""
}

// A stream records every modification of an item in order, with the images
// its StreamViewType names, and records nothing for a write that changes
// nothing (ddb-streams.md.gz). Disabling the stream closes its shard, which
// stays readable; enabling it again opens a new stream
// (ddb-api-streamspecification.md.gz).
func TestDynamoDBStreams_RecordsEveryItemModification(t *testing.T) {
	t.Parallel()
	const table = "ddb-streams-flow"
	c := ddbClient()
	sc := ddbStreamsClient()
	streamARN := createStreamTable(t, table, ddbtypes.StreamViewTypeNewAndOldImages)

	putStreamItem(t, table, "a", "1")
	putStreamItem(t, table, "a", "1")
	putStreamItem(t, table, "a", "2")
	_, err := c.DeleteItem(ctx, &dynamodb.DeleteItemInput{
		TableName: aws.String(table), Key: map[string]ddbtypes.AttributeValue{"pk": &ddbtypes.AttributeValueMemberS{Value: "a"}},
	})
	require.NoError(t, err)

	listed, err := sc.ListStreams(ctx, &dynamodbstreams.ListStreamsInput{TableName: aws.String(table)})
	require.NoError(t, err)
	require.Len(t, listed.Streams, 1)
	assert.Equal(t, streamARN, aws.ToString(listed.Streams[0].StreamArn))
	assert.Equal(t, table, aws.ToString(listed.Streams[0].TableName))

	described, err := sc.DescribeStream(ctx, &dynamodbstreams.DescribeStreamInput{StreamArn: aws.String(streamARN)})
	require.NoError(t, err)
	assert.Equal(t, streamstypes.StreamStatusEnabled, described.StreamDescription.StreamStatus)
	assert.Equal(t, streamstypes.StreamViewTypeNewAndOldImages, described.StreamDescription.StreamViewType)
	require.Len(t, described.StreamDescription.KeySchema, 1)
	assert.Equal(t, "pk", aws.ToString(described.StreamDescription.KeySchema[0].AttributeName))
	require.Len(t, described.StreamDescription.Shards, 1)
	assert.Nil(t, described.StreamDescription.Shards[0].SequenceNumberRange.EndingSequenceNumber, "an enabled stream's shard is open")

	records, next := readStream(t, streamARN)
	require.Len(t, records, 3, "the write that changed nothing wrote no record")
	assert.NotNil(t, next, "an open shard always gives a next iterator")
	names := []streamstypes.OperationType{records[0].EventName, records[1].EventName, records[2].EventName}
	assert.Equal(t, []streamstypes.OperationType{streamstypes.OperationTypeInsert, streamstypes.OperationTypeModify, streamstypes.OperationTypeRemove}, names)
	assert.Equal(t, "aws:dynamodb", aws.ToString(records[0].EventSource))
	assert.Equal(t, "a", streamValue(records[0].Dynamodb.Keys, "pk"))
	assert.Equal(t, "1", streamValue(records[0].Dynamodb.NewImage, "v"))
	assert.Nil(t, records[0].Dynamodb.OldImage, "an insert has no old image")
	assert.Equal(t, "1", streamValue(records[1].Dynamodb.OldImage, "v"))
	assert.Equal(t, "2", streamValue(records[1].Dynamodb.NewImage, "v"))
	assert.Equal(t, "2", streamValue(records[2].Dynamodb.OldImage, "v"))
	assert.Nil(t, records[2].Dynamodb.NewImage, "a remove has no new image")
	assert.Less(t, aws.ToString(records[0].Dynamodb.SequenceNumber), aws.ToString(records[1].Dynamodb.SequenceNumber))
	assert.Positive(t, aws.ToInt64(records[0].Dynamodb.SizeBytes))

	var validation *smithy.GenericAPIError
	_, err = c.UpdateTable(ctx, &dynamodb.UpdateTableInput{
		TableName:           aws.String(table),
		StreamSpecification: &ddbtypes.StreamSpecification{StreamEnabled: aws.Bool(true), StreamViewType: ddbtypes.StreamViewTypeKeysOnly},
	})
	require.True(t, errors.As(err, &validation), "enabling an enabled stream fails: %v", err)
	assert.Equal(t, "ValidationException", validation.ErrorCode())

	_, err = c.UpdateTable(ctx, &dynamodb.UpdateTableInput{
		TableName: aws.String(table), StreamSpecification: &ddbtypes.StreamSpecification{StreamEnabled: aws.Bool(false)},
	})
	require.NoError(t, err)
	described, err = sc.DescribeStream(ctx, &dynamodbstreams.DescribeStreamInput{StreamArn: aws.String(streamARN)})
	require.NoError(t, err)
	assert.Equal(t, streamstypes.StreamStatusDisabled, described.StreamDescription.StreamStatus)
	assert.NotNil(t, described.StreamDescription.Shards[0].SequenceNumberRange.EndingSequenceNumber, "disabling closes the shard")
	records, next = readStream(t, streamARN)
	assert.Len(t, records, 3, "a disabled stream stays readable")
	assert.Nil(t, next, "a closed shard read to its end gives no next iterator")

	_, err = c.UpdateTable(ctx, &dynamodb.UpdateTableInput{
		TableName: aws.String(table), StreamSpecification: &ddbtypes.StreamSpecification{StreamEnabled: aws.Bool(false)},
	})
	require.True(t, errors.As(err, &validation), "disabling a disabled stream fails: %v", err)
	assert.Equal(t, "ValidationException", validation.ErrorCode())

	updated, err := c.UpdateTable(ctx, &dynamodb.UpdateTableInput{
		TableName:           aws.String(table),
		StreamSpecification: &ddbtypes.StreamSpecification{StreamEnabled: aws.Bool(true), StreamViewType: ddbtypes.StreamViewTypeKeysOnly},
	})
	require.NoError(t, err)
	assert.NotEqual(t, streamARN, aws.ToString(updated.TableDescription.LatestStreamArn), "enabling again opens a new stream")
	listed, err = sc.ListStreams(ctx, &dynamodbstreams.ListStreamsInput{TableName: aws.String(table)})
	require.NoError(t, err)
	assert.Len(t, listed.Streams, 2, "the disabled stream stays listed beside the new one")
}

// GetRecords refuses an iterator that names no stream with
// ResourceNotFoundException, and GetShardIterator a shard the stream does not
// have (ddb-streams-api-getsharditerator.md.gz).
func TestDynamoDBStreams_RefusesAnUnknownShard(t *testing.T) {
	t.Parallel()
	const table = "ddb-streams-unknown-shard"
	streamARN := createStreamTable(t, table, ddbtypes.StreamViewTypeKeysOnly)
	_, err := ddbStreamsClient().GetShardIterator(ctx, &dynamodbstreams.GetShardIteratorInput{
		StreamArn: aws.String(streamARN), ShardId: aws.String("shardId-00000000000000000000-00000000"),
		ShardIteratorType: streamstypes.ShardIteratorTypeTrimHorizon,
	})
	var notFound *streamstypes.ResourceNotFoundException
	assert.True(t, errors.As(err, &notFound), "an unknown shard is not found: %v", err)
}

func createDynamoDBMappingFixture(t *testing.T, name string, callback *invocationCallback) (streamARN string) {
	t.Helper()
	streamARN = createStreamTable(t, name, ddbtypes.StreamViewTypeNewAndOldImages)
	lc := lambdaClient()
	_, err := lc.CreateFunction(ctx, &lambda.CreateFunctionInput{
		FunctionName: aws.String(name),
		Role: aws.String(lambdaRole(t, "dynamodb:DescribeStream", "dynamodb:GetShardIterator", "dynamodb:GetRecords",
			"dynamodb:ListStreams", "sqs:SendMessage")),
		PackageType:   lambdatypes.PackageTypeImage,
		Code:          &lambdatypes.FunctionCode{ImageUri: aws.String(lambdaHandlerImageName)},
		Architectures: nativeLambdaArchitectures(),
		Timeout:       aws.Int32(60),
		Environment:   &lambdatypes.Environment{Variables: map[string]string{"INVOCATION_CALLBACK_URL": callback.url}},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = lc.DeleteFunction(ctx, &lambda.DeleteFunctionInput{FunctionName: aws.String(name)}) })
	return streamARN
}

func (e streamEvent) newValues() []string {
	var out []string
	for _, record := range e.Records {
		out = append(out, record.DynamoDB.NewImage["v"]["S"])
	}
	return out
}

// An event source mapping over a DynamoDB stream hands the function each
// item modification in order, and checkpoints what the function handled
// (with-ddb.md.gz).
func TestLambda_DynamoDBEventSourceMappingDeliversModificationsInOrder(t *testing.T) {
	t.Parallel()
	const name = "esm-ddb-order"
	callback := newInvocationCallback(t)
	streamARN := createDynamoDBMappingFixture(t, name, callback)
	putStreamItem(t, name, "a", "1")
	putStreamItem(t, name, "a", "2")
	putStreamItem(t, name, "b", "3")

	lc := lambdaClient()
	mapping, err := lc.CreateEventSourceMapping(ctx, &lambda.CreateEventSourceMappingInput{
		FunctionName: aws.String(name), EventSourceArn: aws.String(streamARN),
		StartingPosition: lambdatypes.EventSourcePositionTrimHorizon, BatchSize: aws.Int32(10),
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = lc.DeleteEventSourceMapping(ctx, &lambda.DeleteEventSourceMappingInput{UUID: mapping.UUID})
	})
	assert.Equal(t, int32(-1), aws.ToInt32(mapping.MaximumRetryAttempts))

	first := callback.next(t, http.StatusOK)
	assert.Equal(t, []string{"1", "2", "3"}, first.newValues())
	assert.Equal(t, "INSERT", first.Records[0].EventName)
	assert.Equal(t, "MODIFY", first.Records[1].EventName)
	assert.Equal(t, "1", first.Records[1].DynamoDB.OldImage["v"]["S"])
	assert.Equal(t, "aws:dynamodb", first.Records[0].EventSource)
	assert.Equal(t, streamARN, first.Records[0].EventSourceARN)
	assert.Equal(t, "a", first.Records[0].DynamoDB.Keys["pk"]["S"])

	putStreamItem(t, name, "c", "4")
	assert.Equal(t, []string{"4"}, callback.next(t, http.StatusOK).newValues(), "the handled batch is checkpointed")
}

// A mapping over a DynamoDB stream refuses a StartingPosition of AT_TIMESTAMP,
// which only Amazon Kinesis takes (services-ddb-params.md.gz), and a stream
// that does not exist.
func TestLambda_DynamoDBEventSourceMappingValidatesItsSource(t *testing.T) {
	t.Parallel()
	const name = "esm-ddb-validate"
	callback := newInvocationCallback(t)
	streamARN := createDynamoDBMappingFixture(t, name, callback)
	lc := lambdaClient()
	_, err := lc.CreateEventSourceMapping(ctx, &lambda.CreateEventSourceMappingInput{
		FunctionName: aws.String(name), EventSourceArn: aws.String(streamARN),
		StartingPosition: lambdatypes.EventSourcePositionAtTimestamp, StartingPositionTimestamp: aws.Time(time.Now()),
	})
	var invalid *lambdatypes.InvalidParameterValueException
	assert.True(t, errors.As(err, &invalid), "AT_TIMESTAMP is refused: %v", err)

	_, err = lc.CreateEventSourceMapping(ctx, &lambda.CreateEventSourceMappingInput{
		FunctionName: aws.String(name), EventSourceArn: aws.String(streamARN + "0"),
		StartingPosition: lambdatypes.EventSourcePositionTrimHorizon,
	})
	var missing *lambdatypes.ResourceNotFoundException
	assert.True(t, errors.As(err, &missing), "a missing stream is refused: %v", err)
}

// A batch the function keeps failing goes, once its retries are spent, to the
// on-failure destination with its DDBStreamBatchInfo, and the shard moves on
// (services-ddb-batchfailurereporting.md.gz).
func TestLambda_DynamoDBEventSourceMappingDiscardsAfterItsRetries(t *testing.T) {
	t.Parallel()
	const name = "esm-ddb-retries"
	callback := newInvocationCallback(t)
	streamARN := createDynamoDBMappingFixture(t, name, callback)
	sqsC := sqsClient()
	queue, err := sqsC.CreateQueue(ctx, &sqs.CreateQueueInput{QueueName: aws.String(name + "-failures")})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = sqsC.DeleteQueue(ctx, &sqs.DeleteQueueInput{QueueUrl: queue.QueueUrl}) })
	attributes, err := sqsC.GetQueueAttributes(ctx, &sqs.GetQueueAttributesInput{
		QueueUrl: queue.QueueUrl, AttributeNames: []sqstypes.QueueAttributeName{sqstypes.QueueAttributeNameQueueArn},
	})
	require.NoError(t, err)
	putStreamItem(t, name, "poison", "1")

	lc := lambdaClient()
	mapping, err := lc.CreateEventSourceMapping(ctx, &lambda.CreateEventSourceMappingInput{
		FunctionName: aws.String(name), EventSourceArn: aws.String(streamARN),
		StartingPosition: lambdatypes.EventSourcePositionTrimHorizon, MaximumRetryAttempts: aws.Int32(1),
		DestinationConfig: &lambdatypes.DestinationConfig{OnFailure: &lambdatypes.OnFailure{
			Destination: aws.String(attributes.Attributes[string(sqstypes.QueueAttributeNameQueueArn)]),
		}},
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = lc.DeleteEventSourceMapping(ctx, &lambda.DeleteEventSourceMappingInput{UUID: mapping.UUID})
	})

	assert.Equal(t, []string{"1"}, callback.next(t, http.StatusInternalServerError).newValues())
	assert.Equal(t, []string{"1"}, callback.next(t, http.StatusInternalServerError).newValues(), "one retry")

	body := aws.ToString(receiveSQSMessages(t, sqsC, queue.QueueUrl, 1, 2*time.Minute)[0].Body)
	var record struct {
		RequestContext     map[string]any `json:"requestContext"`
		DDBStreamBatchInfo map[string]any `json:"DDBStreamBatchInfo"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &record))
	assert.Equal(t, "RetryAttemptsExhausted", record.RequestContext["condition"])
	assert.Equal(t, streamARN, record.DDBStreamBatchInfo["streamArn"])
	assert.Equal(t, float64(1), record.DDBStreamBatchInfo["batchSize"])

	putStreamItem(t, name, "healthy", "2")
	assert.Equal(t, []string{"2"}, callback.next(t, http.StatusOK).newValues(), "the shard moves past the discarded batch")
}
