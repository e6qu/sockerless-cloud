package aws_cli_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestCloudWatchCLI_ValuesCountsAndExtendedStatistics publishes Values with
// Counts and a statistic set through put-metric-data and reads percentiles
// back through get-metric-statistics --extended-statistics.
func TestCloudWatchCLI_ValuesCountsAndExtendedStatistics(t *testing.T) {
	t.Parallel()
	const ns = "Custom/StatisticsCLI"
	start := time.Now().UTC().Truncate(time.Minute).Add(-5 * time.Minute)
	stamp := start.Format(time.RFC3339)

	runCLI(t, awsCLI("cloudwatch", "put-metric-data", "--namespace", ns,
		"--metric-data", `[{"MetricName":"Latency","Timestamp":"`+stamp+`","Values":[10,20,30,40],"Counts":[1,1,1,7]}]`))
	runCLI(t, awsCLI("cloudwatch", "put-metric-data", "--namespace", ns,
		"--metric-name", "Batch", "--timestamp", stamp,
		"--statistic-values", "SampleCount=3,Sum=12,Minimum=1,Maximum=7"))

	window := []string{"--start-time", stamp, "--end-time", start.Add(time.Minute).Format(time.RFC3339), "--period", "60"}
	var latency struct {
		Datapoints []struct {
			ExtendedStatistics map[string]float64
		}
	}
	out := runCLI(t, awsCLI(append([]string{"cloudwatch", "get-metric-statistics", "--namespace", ns,
		"--metric-name", "Latency", "--extended-statistics", "p50", "p10", "--output", "json"}, window...)...))
	require.NoError(t, json.Unmarshal([]byte(out), &latency), out)
	require.Len(t, latency.Datapoints, 1, out)
	require.Equal(t, map[string]float64{"p50": 40, "p10": 10}, latency.Datapoints[0].ExtendedStatistics)

	sum := runCLI(t, awsCLI(append([]string{"cloudwatch", "get-metric-statistics", "--namespace", ns,
		"--metric-name", "Batch", "--statistics", "Sum", "Minimum", "SampleCount",
		"--query", "Datapoints[0].[SampleCount,Sum,Minimum]", "--output", "text"}, window...)...))
	require.Equal(t, "3.0\t12.0\t1.0", strings.TrimSpace(sum))

	// A statistic set of unequal values hides the percentiles: no datapoint
	// carries a value.
	out = runCLI(t, awsCLI(append([]string{"cloudwatch", "get-metric-statistics", "--namespace", ns,
		"--metric-name", "Batch", "--extended-statistics", "p50",
		"--query", "length(Datapoints)", "--output", "text"}, window...)...))
	require.Equal(t, "0", strings.TrimSpace(out))

	out = runCLIExpectError(t, awsCLI("cloudwatch", "put-metric-data", "--namespace", ns,
		"--metric-data", `[{"MetricName":"Latency","Values":[1,2],"Counts":[1]}]`))
	require.Contains(t, out, "InvalidParameterValue")

	out = runCLIExpectError(t, awsCLI(append([]string{"cloudwatch", "get-metric-statistics", "--namespace", ns,
		"--metric-name", "Latency", "--statistics", "Sum", "--extended-statistics", "p50"}, window...)...))
	require.Contains(t, out, "InvalidParameterCombination")
}
