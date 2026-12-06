package aws_cli_test

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestLambda_KinesisEventSourceMapping_CLI maps a function to a Kinesis data
// stream, and the function receives the records in order
// (with-kinesis.md.gz).
func TestLambda_KinesisEventSourceMapping_CLI(t *testing.T) {
	t.Parallel()
	const name = "cli-esm-kinesis"

	events, streamARN := cliKinesisMappingFixture(t, name, "kinesis:GetShardIterator", "kinesis:GetRecords")
	cliPutKinesisRecords(t, name, "alpha", "beta")

	var mapping struct {
		UUID                 string `json:"UUID"`
		State                string `json:"State"`
		MaximumRetryAttempts int    `json:"MaximumRetryAttempts"`
		BatchSize            int    `json:"BatchSize"`
	}
	parseJSON(t, runCLI(t, awsCLI("lambda", "create-event-source-mapping",
		"--function-name", name, "--event-source-arn", streamARN, "--starting-position", "TRIM_HORIZON", "--output", "json")), &mapping)
	t.Cleanup(func() { runCLI(t, awsCLI("lambda", "delete-event-source-mapping", "--uuid", mapping.UUID)) })
	assert.Equal(t, -1, mapping.MaximumRetryAttempts)

	// The mapping carries tags of its own, addressed by its ARN.
	mappingARN := strings.TrimSpace(runCLI(t, awsCLI("lambda", "get-event-source-mapping", "--uuid", mapping.UUID,
		"--query", "EventSourceMappingArn", "--output", "text")))
	runCLI(t, awsCLI("lambda", "tag-resource", "--resource", mappingARN, "--tags", "team=blue"))
	assert.Equal(t, "blue", strings.TrimSpace(runCLI(t, awsCLI("lambda", "list-tags", "--resource", mappingARN,
		"--query", "Tags.team", "--output", "text"))))
	runCLI(t, awsCLI("lambda", "untag-resource", "--resource", mappingARN, "--tag-keys", "team"))
	assert.Equal(t, 100, mapping.BatchSize)

	assert.Equal(t, []string{"alpha", "beta"}, cliNextKinesisBatch(t, events))

	// The mapping takes two pollers per shard and a tumbling window.
	var updated struct {
		ParallelizationFactor   int `json:"ParallelizationFactor"`
		TumblingWindowInSeconds int `json:"TumblingWindowInSeconds"`
	}
	parseJSON(t, runCLI(t, awsCLI("lambda", "update-event-source-mapping", "--uuid", mapping.UUID,
		"--parallelization-factor", "2", "--tumbling-window-in-seconds", "60", "--output", "json")), &updated)
	assert.Equal(t, 2, updated.ParallelizationFactor)
	assert.Equal(t, 60, updated.TumblingWindowInSeconds)
}

// TestLambda_KinesisEventSourceMappingConsumer_CLI maps a function to an
// enhanced fan-out consumer the CLI registers; the mapping reads the shard
// through SubscribeToShard (services-kinesis-create.md.gz).
func TestLambda_KinesisEventSourceMappingConsumer_CLI(t *testing.T) {
	t.Parallel()
	const name = "cli-esm-kinesis-efo"
	events, streamARN := cliKinesisMappingFixture(t, name, "kinesis:SubscribeToShard")
	consumerARN := strings.TrimSpace(runCLI(t, awsCLI("kinesis", "register-stream-consumer",
		"--stream-arn", streamARN, "--consumer-name", name, "--query", "Consumer.ConsumerARN", "--output", "text")))
	t.Cleanup(func() { runCLI(t, awsCLI("kinesis", "deregister-stream-consumer", "--consumer-arn", consumerARN)) })
	waitForKinesisConsumerCLI(t, consumerARN, "ACTIVE")
	cliPutKinesisRecords(t, name, "gamma")

	uuid := strings.TrimSpace(runCLI(t, awsCLI("lambda", "create-event-source-mapping",
		"--function-name", name, "--event-source-arn", consumerARN, "--starting-position", "TRIM_HORIZON",
		"--query", "UUID", "--output", "text")))
	t.Cleanup(func() { runCLI(t, awsCLI("lambda", "delete-event-source-mapping", "--uuid", uuid)) })
	assert.Equal(t, consumerARN, strings.TrimSpace(runCLI(t, awsCLI("lambda", "get-event-source-mapping", "--uuid", uuid,
		"--query", "EventSourceArn", "--output", "text"))))
	assert.Equal(t, []string{"gamma"}, cliNextKinesisBatch(t, events))
}

// cliKinesisMappingFixture creates a one-shard stream and a function whose
// execution role allows actions; the function forwards each event it gets.
func cliKinesisMappingFixture(t *testing.T, name string, actions ...string) (events chan []byte, streamARN string) {
	t.Helper()
	return cliForwardingFunction(t, name, actions...), cliKinesisStream(t, name)
}

// cliKinesisStream creates a one-shard stream and gives its ARN.
func cliKinesisStream(t *testing.T, name string) string {
	t.Helper()
	runCLI(t, awsCLI("kinesis", "create-stream", "--stream-name", name, "--shard-count", "1"))
	t.Cleanup(func() { runCLI(t, awsCLI("kinesis", "delete-stream", "--stream-name", name)) })
	runCLI(t, awsCLI("kinesis", "wait", "stream-exists", "--stream-name", name))
	return strings.TrimSpace(runCLI(t, awsCLI("kinesis", "describe-stream-summary", "--stream-name", name,
		"--query", "StreamDescriptionSummary.StreamARN", "--output", "text")))
}

// cliForwardingFunction creates a function whose execution role allows
// actions and which forwards each event it gets to the returned channel.
func cliForwardingFunction(t *testing.T, name string, actions ...string) chan []byte {
	t.Helper()
	ln, err := net.Listen("tcp", "0.0.0.0:0")
	require.NoError(t, err)
	events := make(chan []byte, 4)
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		events <- body
		_, _ = w.Write([]byte(`{}`))
	})}
	go func() { _ = server.Serve(ln) }()
	t.Cleanup(func() { _ = server.Close() })
	callbackURL := fmt.Sprintf("http://host.docker.internal:%d/invoke", ln.Addr().(*net.TCPAddr).Port)

	runCLI(t, awsCLI("lambda", "create-function",
		"--function-name", name,
		"--package-type", "Image",
		"--role", cliRoleAllowing(t, "lambda.amazonaws.com", actions...),
		"--code", "ImageUri="+lambdaHandlerImageName,
		"--architectures", nativeLambdaArchitecture(),
		"--environment", "Variables={INVOCATION_CALLBACK_URL="+callbackURL+"}",
	))
	t.Cleanup(func() { runCLI(t, awsCLI("lambda", "delete-function", "--function-name", name)) })
	return events
}

func cliPutKinesisRecords(t *testing.T, stream string, records ...string) {
	t.Helper()
	for _, record := range records {
		runCLI(t, awsCLI("kinesis", "put-record", "--stream-name", stream, "--partition-key", "p",
			"--data", base64.StdEncoding.EncodeToString([]byte(record))))
	}
}

// cliNextKinesisBatch waits for the function's next event and decodes its
// records' data.
func cliNextKinesisBatch(t *testing.T, events chan []byte) []string {
	t.Helper()
	var event struct {
		Records []struct {
			Kinesis struct {
				Data string `json:"data"`
			} `json:"kinesis"`
		} `json:"Records"`
	}
	select {
	case body := <-events:
		require.NoError(t, json.Unmarshal(body, &event))
	case <-time.After(2 * time.Minute):
		t.Fatal("the function never received the stream's records")
	}
	var got []string
	for _, record := range event.Records {
		decoded, err := base64.StdEncoding.DecodeString(record.Kinesis.Data)
		require.NoError(t, err)
		got = append(got, string(decoded))
	}
	return got
}
