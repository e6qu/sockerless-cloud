package aws_sdk_test

import (
	"crypto/md5"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/kinesis"
	"github.com/aws/aws-sdk-go-v2/service/lambda"
	lambdatypes "github.com/aws/aws-sdk-go-v2/service/lambda/types"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	sqstypes "github.com/aws/aws-sdk-go-v2/service/sqs/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// streamEvent is the event AWS Lambda hands a function for a batch of an
// Amazon Kinesis data stream or an Amazon DynamoDB stream.
type streamEvent struct {
	Records []struct {
		Kinesis struct {
			Data           string `json:"data"`
			SequenceNumber string `json:"sequenceNumber"`
			PartitionKey   string `json:"partitionKey"`
		} `json:"kinesis"`
		DynamoDB     ddbStreamRecordBody `json:"dynamodb"`
		EventName    string              `json:"eventName"`
		UserIdentity *struct {
			Type        string `json:"type"`
			PrincipalID string `json:"principalId"`
		} `json:"userIdentity"`
		EventSource    string `json:"eventSource"`
		EventSourceARN string `json:"eventSourceARN"`
		EventID        string `json:"eventID"`
	} `json:"Records"`
	Window *struct {
		Start string `json:"start"`
		End   string `json:"end"`
	} `json:"window"`
	State                   json.RawMessage `json:"state"`
	ShardID                 string          `json:"shardId"`
	IsFinalInvokeForWindow  bool            `json:"isFinalInvokeForWindow"`
	IsWindowTerminatedEarly bool            `json:"isWindowTerminatedEarly"`
}

func (e streamEvent) data(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, record := range e.Records {
		decoded, err := base64.StdEncoding.DecodeString(record.Kinesis.Data)
		require.NoError(t, err)
		out = append(out, string(decoded))
	}
	return out
}

// invocationCallback answers the function: the test handler forwards every
// event to it and replies with what the test returns.
type invocationCallback struct {
	url    string
	events chan streamEvent
	answer chan callbackAnswer
}

// callbackAnswer is the status and body the function answers an event with.
type callbackAnswer struct {
	status int
	body   string
}

func newInvocationCallback(t *testing.T) *invocationCallback {
	t.Helper()
	ln, err := net.Listen("tcp", "0.0.0.0:0")
	require.NoError(t, err)
	c := &invocationCallback{events: make(chan streamEvent), answer: make(chan callbackAnswer)}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var event streamEvent
		if err := json.Unmarshal(body, &event); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		select {
		case c.events <- event:
		case <-r.Context().Done():
			return
		}
		answer := <-c.answer
		w.WriteHeader(answer.status)
		_, _ = w.Write([]byte(answer.body))
	})}
	go func() { _ = server.Serve(ln) }()
	t.Cleanup(func() { _ = server.Close() })
	c.url = fmt.Sprintf("http://host.docker.internal:%d/invoke", ln.Addr().(*net.TCPAddr).Port)
	return c
}

// next waits for the function's next event and answers it with status.
func (c *invocationCallback) next(t *testing.T, status int) streamEvent {
	t.Helper()
	event := c.receive(t)
	c.reply(status)
	return event
}

// receive waits for the function's next event and leaves it unanswered, the
// invocation still running, until reply.
func (c *invocationCallback) receive(t *testing.T) streamEvent {
	t.Helper()
	select {
	case event := <-c.events:
		return event
	case <-time.After(2 * time.Minute):
		t.Fatal("the function never received the next batch")
		return streamEvent{}
	}
}

// reply answers one invocation that receive left running.
func (c *invocationCallback) reply(status int) {
	c.answer <- callbackAnswer{status: status, body: `{}`}
}

// returns answers one invocation that receive left running with body.
func (c *invocationCallback) returns(body string) {
	c.answer <- callbackAnswer{status: http.StatusOK, body: body}
}

func createKinesisMappingFixture(t *testing.T, name string, callback *invocationCallback, actions ...string) (streamARN string) {
	t.Helper()
	kc := kinesisClient()
	lc := lambdaClient()
	_, err := kc.CreateStream(ctx, &kinesis.CreateStreamInput{StreamName: aws.String(name), ShardCount: aws.Int32(1)})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = kc.DeleteStream(ctx, &kinesis.DeleteStreamInput{StreamName: aws.String(name)}) })
	require.NoError(t, kinesis.NewStreamExistsWaiter(kc, func(o *kinesis.StreamExistsWaiterOptions) {
		o.MinDelay, o.MaxDelay = waiterMinDelay, waiterMaxDelay
	}).Wait(ctx, &kinesis.DescribeStreamInput{StreamName: aws.String(name)}, 2*time.Minute))
	described, err := kc.DescribeStreamSummary(ctx, &kinesis.DescribeStreamSummaryInput{StreamName: aws.String(name)})
	require.NoError(t, err)

	_, err = lc.CreateFunction(ctx, &lambda.CreateFunctionInput{
		FunctionName:  aws.String(name),
		Role:          aws.String(lambdaRole(t, append([]string{"kinesis:GetShardIterator", "kinesis:GetRecords", "sqs:SendMessage"}, actions...)...)),
		PackageType:   lambdatypes.PackageTypeImage,
		Code:          &lambdatypes.FunctionCode{ImageUri: aws.String(lambdaHandlerImageName)},
		Architectures: nativeLambdaArchitectures(),
		Timeout:       aws.Int32(60),
		Environment:   &lambdatypes.Environment{Variables: map[string]string{"INVOCATION_CALLBACK_URL": callback.url}},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = lc.DeleteFunction(ctx, &lambda.DeleteFunctionInput{FunctionName: aws.String(name)}) })
	return aws.ToString(described.StreamDescriptionSummary.StreamARN)
}

func putKinesisRecords(t *testing.T, stream string, records ...string) {
	t.Helper()
	kc := kinesisClient()
	for _, record := range records {
		_, err := kc.PutRecord(ctx, &kinesis.PutRecordInput{StreamName: aws.String(stream), PartitionKey: aws.String("p"), Data: []byte(record)})
		require.NoError(t, err)
	}
}

// "Lambda processes records in each shard in order", checkpointing what the
// function handled, so a later batch carries only what arrived since
// (with-kinesis.md.gz).
func TestLambda_KinesisEventSourceMappingDeliversRecordsInOrder(t *testing.T) {
	t.Parallel()
	const name = "esm-kinesis-order"
	callback := newInvocationCallback(t)
	streamARN := createKinesisMappingFixture(t, name, callback)
	putKinesisRecords(t, name, "one", "two", "three")

	lc := lambdaClient()
	mapping, err := lc.CreateEventSourceMapping(ctx, &lambda.CreateEventSourceMappingInput{
		FunctionName: aws.String(name), EventSourceArn: aws.String(streamARN),
		StartingPosition: lambdatypes.EventSourcePositionTrimHorizon, BatchSize: aws.Int32(10),
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = lc.DeleteEventSourceMapping(ctx, &lambda.DeleteEventSourceMappingInput{UUID: mapping.UUID})
	})
	assert.Equal(t, int32(-1), aws.ToInt32(mapping.MaximumRetryAttempts), "MaximumRetryAttempts defaults to -1, infinite")
	assert.Equal(t, int32(-1), aws.ToInt32(mapping.MaximumRecordAgeInSeconds))
	assert.Equal(t, int32(1), aws.ToInt32(mapping.ParallelizationFactor))

	first := callback.next(t, http.StatusOK)
	assert.Equal(t, []string{"one", "two", "three"}, first.data(t))
	assert.Equal(t, "aws:kinesis", first.Records[0].EventSource)
	assert.Equal(t, streamARN, first.Records[0].EventSourceARN)

	putKinesisRecords(t, name, "four")
	second := callback.next(t, http.StatusOK)
	assert.Equal(t, []string{"four"}, second.data(t), "the handled batch is checkpointed and not delivered again")
}

// A batch the function keeps failing is retried until MaximumRetryAttempts is
// spent; then its description goes to the on-failure destination and the
// shard moves on (kinesis-on-failure-destination.md.gz).
func TestLambda_KinesisEventSourceMappingDiscardsAfterItsRetries(t *testing.T) {
	t.Parallel()
	const name = "esm-kinesis-retries"
	callback := newInvocationCallback(t)
	streamARN := createKinesisMappingFixture(t, name, callback)
	sqsC := sqsClient()
	queue, err := sqsC.CreateQueue(ctx, &sqs.CreateQueueInput{QueueName: aws.String(name + "-failures")})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = sqsC.DeleteQueue(ctx, &sqs.DeleteQueueInput{QueueUrl: queue.QueueUrl}) })
	attributes, err := sqsC.GetQueueAttributes(ctx, &sqs.GetQueueAttributesInput{
		QueueUrl: queue.QueueUrl, AttributeNames: []sqstypes.QueueAttributeName{sqstypes.QueueAttributeNameQueueArn},
	})
	require.NoError(t, err)
	putKinesisRecords(t, name, "poison")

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

	assert.Equal(t, []string{"poison"}, callback.next(t, http.StatusInternalServerError).data(t))
	assert.Equal(t, []string{"poison"}, callback.next(t, http.StatusInternalServerError).data(t), "one retry")

	body := aws.ToString(receiveSQSMessages(t, sqsC, queue.QueueUrl, 1, 2*time.Minute)[0].Body)
	var record struct {
		RequestContext   map[string]any `json:"requestContext"`
		KinesisBatchInfo map[string]any `json:"KinesisBatchInfo"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &record))
	assert.Equal(t, "RetryAttemptsExhausted", record.RequestContext["condition"])
	assert.Equal(t, streamARN, record.KinesisBatchInfo["streamArn"])
	assert.Equal(t, float64(1), record.KinesisBatchInfo["batchSize"])

	putKinesisRecords(t, name, "healthy")
	assert.Equal(t, []string{"healthy"}, callback.next(t, http.StatusOK).data(t), "the shard moves past the discarded batch")
}

// With a ParallelizationFactor of 2, "Lambda polls" two concurrent batches
// from one shard and "still ensures in-order processing at the partition-key
// level" (with-kinesis.md.gz): a second batch reaches the function while the
// first is still running, and no partition key is in both.
func TestLambda_KinesisEventSourceMappingParallelizesAShard(t *testing.T) {
	t.Parallel()
	const name = "esm-kinesis-parallel"
	callback := newInvocationCallback(t)
	streamARN := createKinesisMappingFixture(t, name, callback)
	kc := kinesisClient()
	for i := range 16 {
		_, err := kc.PutRecord(ctx, &kinesis.PutRecordInput{
			StreamName: aws.String(name), PartitionKey: aws.String(fmt.Sprintf("key-%02d", i)), Data: []byte(fmt.Sprintf("record-%02d", i)),
		})
		require.NoError(t, err)
	}

	lc := lambdaClient()
	mapping, err := lc.CreateEventSourceMapping(ctx, &lambda.CreateEventSourceMappingInput{
		FunctionName: aws.String(name), EventSourceArn: aws.String(streamARN),
		StartingPosition: lambdatypes.EventSourcePositionTrimHorizon, BatchSize: aws.Int32(100),
		ParallelizationFactor: aws.Int32(2),
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = lc.DeleteEventSourceMapping(ctx, &lambda.DeleteEventSourceMappingInput{UUID: mapping.UUID})
	})
	assert.Equal(t, int32(2), aws.ToInt32(mapping.ParallelizationFactor))

	first := callback.receive(t)
	second := callback.receive(t)
	callback.reply(http.StatusOK)
	callback.reply(http.StatusOK)
	keys := map[string]bool{}
	for _, record := range first.Records {
		keys[record.Kinesis.PartitionKey] = true
	}
	for _, record := range second.Records {
		assert.False(t, keys[record.Kinesis.PartitionKey], "partition key %s is in both concurrent batches", record.Kinesis.PartitionKey)
	}
	assert.Equal(t, 16, len(first.Records)+len(second.Records), "the two batches carry every record between them")
}

// A mapping with a tumbling window hands each invocation the state the
// function returned last in the window, counts an answer without state as a
// failure, and ends a window once a later record arrives with a final
// invocation that carries the window's state and no records
// (services-kinesis-windows.md.gz).
func TestLambda_KinesisEventSourceMappingAggregatesATumblingWindow(t *testing.T) {
	t.Parallel()
	const name = "esm-kinesis-window"
	callback := newInvocationCallback(t)
	streamARN := createKinesisMappingFixture(t, name, callback)
	putKinesisRecords(t, name, "first")

	lc := lambdaClient()
	mapping, err := lc.CreateEventSourceMapping(ctx, &lambda.CreateEventSourceMappingInput{
		FunctionName: aws.String(name), EventSourceArn: aws.String(streamARN),
		StartingPosition: lambdatypes.EventSourcePositionTrimHorizon, TumblingWindowInSeconds: aws.Int32(1),
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = lc.DeleteEventSourceMapping(ctx, &lambda.DeleteEventSourceMappingInput{UUID: mapping.UUID})
	})
	assert.Equal(t, int32(1), aws.ToInt32(mapping.TumblingWindowInSeconds))

	aggregate := callback.receive(t)
	callback.returns(`{}`)
	require.NotNil(t, aggregate.Window)
	assert.Equal(t, []string{"first"}, aggregate.data(t))
	assert.JSONEq(t, `{}`, string(aggregate.State), "a window opens with empty state")
	assert.False(t, aggregate.IsFinalInvokeForWindow)
	assert.Equal(t, aggregate.Records[0].EventID[:len(aggregate.ShardID)], aggregate.ShardID)

	retried := callback.receive(t)
	callback.returns(`{"state":{"count":1}}`)
	assert.Equal(t, []string{"first"}, retried.data(t), "an answer without state fails the invocation")

	end, err := time.Parse(time.RFC3339, aggregate.Window.End)
	require.NoError(t, err)
	// The window ends at its end time; a record put after it opens the next.
	<-time.After(time.Until(end))
	putKinesisRecords(t, name, "second")

	final := callback.receive(t)
	callback.reply(http.StatusOK)
	assert.True(t, final.IsFinalInvokeForWindow)
	assert.Empty(t, final.Records)
	assert.JSONEq(t, `{"count":1}`, string(final.State))
	assert.Equal(t, aggregate.Window.Start, final.Window.Start)

	next := callback.receive(t)
	callback.returns(`{"state":{"count":1}}`)
	assert.Equal(t, []string{"second"}, next.data(t))
	assert.JSONEq(t, `{}`, string(next.State), "the next window starts from fresh state")
	assert.False(t, next.IsFinalInvokeForWindow)
	assert.NotEqual(t, aggregate.Window.Start, next.Window.Start)
}

// kplAggregate builds a Kinesis Producer Library aggregated record as
// kpl-aggregation-format.md.gz lays it out: the magic number, an
// AggregatedRecord message whose user records share partitionKey, and the
// message's MD5.
func kplAggregate(partitionKey string, data ...string) []byte {
	field := func(number int, wireType byte, body []byte) []byte {
		out := binary.AppendUvarint(nil, uint64(number)<<3|uint64(wireType))
		if wireType == 2 {
			out = binary.AppendUvarint(out, uint64(len(body)))
		}
		return append(out, body...)
	}
	message := field(1, 2, []byte(partitionKey))
	for _, d := range data {
		inner := append(field(1, 0, []byte{0}), field(3, 2, []byte(d))...)
		message = append(message, field(3, 2, inner)...)
	}
	sum := md5.Sum(message)
	return append(append([]byte{0xF3, 0x89, 0x9A, 0xC2}, message...), sum[:]...)
}

// A mapping on an enhanced fan-out consumer reads the shard through
// SubscribeToShard as the function's execution role, and splits each Kinesis
// Producer Library aggregated record into its user records, which may carry a
// partition key other than the aggregate's (with-kinesis.md.gz,
// services-kinesis-create.md.gz).
func TestLambda_KinesisEventSourceMappingReadsAnEnhancedFanOutConsumer(t *testing.T) {
	t.Parallel()
	const name = "esm-kinesis-efo"
	callback := newInvocationCallback(t)
	streamARN := createKinesisMappingFixture(t, name, callback, "kinesis:SubscribeToShard")
	kc := kinesisClient()
	registered, err := kc.RegisterStreamConsumer(ctx, &kinesis.RegisterStreamConsumerInput{
		StreamARN: aws.String(streamARN), ConsumerName: aws.String(name),
	})
	require.NoError(t, err)
	consumerARN := aws.ToString(registered.Consumer.ConsumerARN)
	t.Cleanup(func() {
		_, _ = kc.DeregisterStreamConsumer(ctx, &kinesis.DeregisterStreamConsumerInput{ConsumerARN: aws.String(consumerARN)})
	})
	waitForKinesisConsumerActive(t, kc, consumerARN)

	putKinesisRecords(t, name, "one")
	_, err = kc.PutRecord(ctx, &kinesis.PutRecordInput{
		StreamName: aws.String(name), PartitionKey: aws.String("p"), Data: kplAggregate("user", "two", "three"),
	})
	require.NoError(t, err)

	lc := lambdaClient()
	mapping, err := lc.CreateEventSourceMapping(ctx, &lambda.CreateEventSourceMappingInput{
		FunctionName: aws.String(name), EventSourceArn: aws.String(consumerARN),
		StartingPosition: lambdatypes.EventSourcePositionTrimHorizon, BatchSize: aws.Int32(10),
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = lc.DeleteEventSourceMapping(ctx, &lambda.DeleteEventSourceMappingInput{UUID: mapping.UUID})
	})
	assert.Equal(t, consumerARN, aws.ToString(mapping.EventSourceArn))

	var got, keys []string
	for len(got) < 3 {
		event := callback.next(t, http.StatusOK)
		got = append(got, event.data(t)...)
		for _, record := range event.Records {
			keys = append(keys, record.Kinesis.PartitionKey)
		}
	}
	assert.Equal(t, []string{"one", "two", "three"}, got)
	assert.Equal(t, []string{"p", "user", "user"}, keys, "each user record carries its own partition key")

	putKinesisRecords(t, name, "four")
	assert.Equal(t, []string{"four"}, callback.next(t, http.StatusOK).data(t), "the subscription carries records put after it opened")
}
