package aws_cli_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// cliStreamTable creates a table keyed by pk with a stream of viewType and
// gives the stream's ARN.
func cliStreamTable(t *testing.T, name, viewType string) string {
	t.Helper()
	streamARN := strings.TrimSpace(runCLI(t, awsCLI("dynamodb", "create-table",
		"--table-name", name,
		"--attribute-definitions", "AttributeName=pk,AttributeType=S",
		"--key-schema", "AttributeName=pk,KeyType=HASH",
		"--billing-mode", "PAY_PER_REQUEST",
		"--stream-specification", "StreamEnabled=true,StreamViewType="+viewType,
		"--query", "TableDescription.LatestStreamArn", "--output", "text")))
	t.Cleanup(func() { runCLI(t, awsCLI("dynamodb", "delete-table", "--table-name", name)) })
	return streamARN
}

func cliPutStreamItem(t *testing.T, table, pk, value string) {
	t.Helper()
	runCLI(t, awsCLI("dynamodb", "put-item", "--table-name", table,
		"--item", `{"pk":{"S":"`+pk+`"},"v":{"S":"`+value+`"}}`))
}

// TestDynamoDBStreams_ReadsItemModifications_CLI reads a table's item
// modifications through `aws dynamodbstreams` (ddb-streams.md.gz).
func TestDynamoDBStreams_ReadsItemModifications_CLI(t *testing.T) {
	t.Parallel()
	const table = "cli-ddb-streams"
	streamARN := cliStreamTable(t, table, "NEW_AND_OLD_IMAGES")
	cliPutStreamItem(t, table, "a", "1")
	cliPutStreamItem(t, table, "a", "2")

	assert.Equal(t, streamARN, strings.TrimSpace(runCLI(t, awsCLI("dynamodbstreams", "list-streams",
		"--table-name", table, "--query", "Streams[0].StreamArn", "--output", "text"))))
	var described struct {
		StreamDescription struct {
			StreamStatus string `json:"StreamStatus"`
			Shards       []struct {
				ShardID string `json:"ShardId"`
			} `json:"Shards"`
		} `json:"StreamDescription"`
	}
	parseJSON(t, runCLI(t, awsCLI("dynamodbstreams", "describe-stream", "--stream-arn", streamARN, "--output", "json")), &described)
	assert.Equal(t, "ENABLED", described.StreamDescription.StreamStatus)
	require.Len(t, described.StreamDescription.Shards, 1)

	iterator := strings.TrimSpace(runCLI(t, awsCLI("dynamodbstreams", "get-shard-iterator",
		"--stream-arn", streamARN, "--shard-id", described.StreamDescription.Shards[0].ShardID,
		"--shard-iterator-type", "TRIM_HORIZON", "--query", "ShardIterator", "--output", "text")))
	var page struct {
		Records []struct {
			EventName string `json:"eventName"`
			DynamoDB  struct {
				NewImage map[string]map[string]string `json:"NewImage"`
				OldImage map[string]map[string]string `json:"OldImage"`
			} `json:"dynamodb"`
		} `json:"Records"`
	}
	parseJSON(t, runCLI(t, awsCLI("dynamodbstreams", "get-records", "--shard-iterator", iterator, "--output", "json")), &page)
	require.Len(t, page.Records, 2)
	assert.Equal(t, "INSERT", page.Records[0].EventName)
	assert.Equal(t, "MODIFY", page.Records[1].EventName)
	assert.Equal(t, "1", page.Records[1].DynamoDB.OldImage["v"]["S"])
	assert.Equal(t, "2", page.Records[1].DynamoDB.NewImage["v"]["S"])

	runCLI(t, awsCLI("dynamodb", "update-table", "--table-name", table, "--stream-specification", "StreamEnabled=false"))
	assert.Equal(t, "DISABLED", strings.TrimSpace(runCLI(t, awsCLI("dynamodbstreams", "describe-stream",
		"--stream-arn", streamARN, "--query", "StreamDescription.StreamStatus", "--output", "text"))))
}

// TestLambda_DynamoDBEventSourceMapping_CLI maps a function to a table's
// stream, and the function receives the item modifications (with-ddb.md.gz).
func TestLambda_DynamoDBEventSourceMapping_CLI(t *testing.T) {
	t.Parallel()
	const name = "cli-esm-ddb"
	streamARN := cliStreamTable(t, name, "NEW_IMAGE")
	events := cliForwardingFunction(t, name,
		"dynamodb:DescribeStream", "dynamodb:GetShardIterator", "dynamodb:GetRecords", "dynamodb:ListStreams")
	cliPutStreamItem(t, name, "a", "alpha")

	uuid := strings.TrimSpace(runCLI(t, awsCLI("lambda", "create-event-source-mapping",
		"--function-name", name, "--event-source-arn", streamARN, "--starting-position", "TRIM_HORIZON",
		"--query", "UUID", "--output", "text")))
	t.Cleanup(func() { runCLI(t, awsCLI("lambda", "delete-event-source-mapping", "--uuid", uuid)) })

	var event struct {
		Records []struct {
			EventName      string `json:"eventName"`
			EventSourceARN string `json:"eventSourceARN"`
			DynamoDB       struct {
				NewImage map[string]map[string]string `json:"NewImage"`
			} `json:"dynamodb"`
		} `json:"Records"`
	}
	select {
	case body := <-events:
		require.NoError(t, json.Unmarshal(body, &event))
	case <-time.After(2 * time.Minute):
		t.Fatal("the function never received the stream's records")
	}
	require.Len(t, event.Records, 1)
	assert.Equal(t, "INSERT", event.Records[0].EventName)
	assert.Equal(t, streamARN, event.Records[0].EventSourceARN)
	assert.Equal(t, "alpha", event.Records[0].DynamoDB.NewImage["v"]["S"])
}
