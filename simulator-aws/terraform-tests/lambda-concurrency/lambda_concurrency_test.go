package lambda_concurrency_test

import (
	"encoding/json"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/e6qu/sockerless-cloud/simulator-aws/terraform-tests/internal/tfsim"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestLambdaConcurrencyTerraform configures a function's reserved
// concurrency, an alias's provisioned concurrency and a Kinesis event source
// mapping with two pollers per shard and a tumbling window, and a second
// mapping on an enhanced fan-out consumer of the stream, and a third mapping
// on an Amazon DynamoDB table's stream, which also replicates to the Kinesis
// data stream. The provider waits for the
// provisioned concurrency configuration to read READY, after which the
// alias's first invocation runs on an environment it initialised.
func TestLambdaConcurrencyTerraform(t *testing.T) {
	handler, err := filepath.Abs("../../../testdata/lambda-runtime-handler")
	require.NoError(t, err)
	tfsim.BuildGoScratchImage(t, "sockerless-lambda-runtime-handler:aws-terraform", handler, "lambda-runtime-handler")
	architecture := "x86_64"
	if runtime.GOARCH == "arm64" {
		architecture = "arm64"
	}

	env := tfsim.Start(t, ".")
	env.Terraform(t, "init")
	env.Terraform(t, "apply", "-auto-approve", "-var", "lambda_architecture="+architecture)
	var outputs map[string]struct {
		Value string `json:"value"`
	}
	require.NoError(t, json.Unmarshal(env.Terraform(t, "output", "-json"), &outputs))
	assert.JSONEq(t, `{"invocations":1,"initializationType":"provisioned-concurrency"}`, outputs["warm_invocation"].Value,
		"the alias's first invocation runs on its provisioned environment")
	assert.Equal(t, "2", outputs["reserved_concurrent_executions"].Value)
	assert.Equal(t, "Enabled", outputs["mapping_state"].Value)
	assert.Equal(t, "-1", outputs["mapping_maximum_retry_attempts"].Value,
		"a Kinesis mapping retries without limit unless told otherwise")
	assert.Equal(t, "2", outputs["mapping_parallelization_factor"].Value)
	assert.Equal(t, "30", outputs["mapping_tumbling_window_in_seconds"].Value)
	assert.Contains(t, outputs["consumer_arn"].Value, "/consumer/tf-lambda-concurrency:")
	assert.Equal(t, outputs["consumer_arn"].Value, outputs["fan_out_mapping_source"].Value)
	assert.Equal(t, "Enabled", outputs["fan_out_mapping_state"].Value)
	assert.Contains(t, outputs["table_stream_arn"].Value, ":table/tf-lambda-concurrency/stream/"+outputs["table_stream_label"].Value)
	assert.Equal(t, outputs["table_stream_arn"].Value, outputs["changes_mapping_source"].Value)
	assert.Equal(t, "Enabled", outputs["changes_mapping_state"].Value)
	assert.Equal(t, "MICROSECOND", outputs["kinesis_destination_precision"].Value)

	env.Terraform(t, "destroy", "-auto-approve", "-var", "lambda_architecture="+architecture)
}
