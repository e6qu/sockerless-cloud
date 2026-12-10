package aws_cli_test

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// TestCloudWatchCLI_AlarmEvaluationSettings round-trips the low-sample-count,
// evaluation window and warm-up settings through put-metric-alarm, holds an
// alarm that waits out its warm-up in INSUFFICIENT_DATA, and refuses a wall
// clock window over a period the window does not take.
func TestCloudWatchCLI_AlarmEvaluationSettings(t *testing.T) {
	t.Parallel()
	ns := "Custom/SettingsCLI"
	runCLI(t, awsCLI("cloudwatch", "put-metric-data", "--namespace", ns,
		"--metric-data", `[{"MetricName":"Errors","Value":5,"Timestamp":"`+time.Now().UTC().Format(time.RFC3339)+`"}]`))

	put := func(name string, extra ...string) {
		args := append([]string{"cloudwatch", "put-metric-alarm",
			"--alarm-name", name, "--namespace", ns, "--metric-name", "Errors",
			"--comparison-operator", "GreaterThanThreshold", "--evaluation-periods", "1",
			"--period", "60", "--threshold", "1"}, extra...)
		runCLI(t, awsCLI(args...))
		t.Cleanup(func() { runCLIIgnoreErr(awsCLI("cloudwatch", "delete-alarms", "--alarm-names", name)) })
	}
	put("cli-settings-held", "--extended-statistic", "p99",
		"--evaluate-low-sample-count-percentile", "ignore",
		"--evaluation-window", `{"WallClockWindow":{"Timezone":"Europe/Berlin"}}`,
		"--warm-up-configuration", "WarmUpPeriodDurationInMinutes=30,OnlyStartEvaluatingAfterWarmUpPeriodEnds=true")

	got := strings.TrimSpace(runCLI(t, awsCLI("cloudwatch", "describe-alarms", "--alarm-names", "cli-settings-held",
		"--query", "MetricAlarms[0].[EvaluateLowSampleCountPercentile, EvaluationWindow.WallClockWindow.Timezone, WarmUpConfiguration.WarmUpPeriodDurationInMinutes, WarmUpConfiguration.OnlyStartEvaluatingAfterWarmUpPeriodEnds, StateValue, EvaluationState]",
		"--output", "text")))
	if got != "ignore\tEurope/Berlin\t30\tTrue\tINSUFFICIENT_DATA\tIN_WARM_UP" {
		t.Fatalf("describe-alarms settings = %q", got)
	}

	put("cli-settings-sliding", "--statistic", "Maximum", "--evaluation-window", `{"SlidingWindow":{}}`,
		"--treat-missing-data", "notBreaching")
	sliding := strings.TrimSpace(runCLI(t, awsCLI("cloudwatch", "describe-alarms", "--alarm-names", "cli-settings-sliding",
		"--query", "MetricAlarms[0].[length(keys(EvaluationWindow)), keys(EvaluationWindow)[0]]", "--output", "text")))
	if sliding != "1\tSlidingWindow" {
		t.Fatalf("sliding EvaluationWindow = %q, want the SlidingWindow member", sliding)
	}

	out := runCLIExpectError(t, awsCLI("cloudwatch", "put-metric-alarm",
		"--alarm-name", "cli-settings-refused", "--namespace", ns, "--metric-name", "Errors",
		"--comparison-operator", "GreaterThanThreshold", "--evaluation-periods", "1",
		"--period", "120", "--threshold", "1", "--statistic", "Maximum",
		"--evaluation-window", `{"WallClockWindow":{}}`))
	if !strings.Contains(out, "InvalidParameterValue") {
		t.Fatalf("wall clock window over 120 seconds: %s, want InvalidParameterValue", out)
	}
}

// TestCloudWatchCLI_SlidingWindowEndsAtEvaluation sums two datapoints 28
// seconds apart under a 60-second period into ALARM, and reads five-minute
// periods that start at get-metric-data's start time.
func TestCloudWatchCLI_SlidingWindowEndsAtEvaluation(t *testing.T) {
	t.Parallel()
	ns := "Custom/SlidingWindowCLI"
	now := time.Now().UTC()
	start := now.Truncate(5 * time.Minute).Add(-18 * time.Minute)
	datum := func(metric string, v int, at time.Time) string {
		return fmt.Sprintf(`{"MetricName":%q,"Value":%d,"Timestamp":%q}`, metric, v, at.Format(time.RFC3339))
	}
	runCLI(t, awsCLI("cloudwatch", "put-metric-data", "--namespace", ns, "--metric-data", "["+strings.Join([]string{
		datum("Bursts", 10, now.Add(-30*time.Second)), datum("Bursts", 10, now.Add(-2*time.Second)),
		datum("Hits", 1, start.Add(time.Minute)), datum("Hits", 2, start.Add(4*time.Minute)),
	}, ",")+"]"))

	runCLI(t, awsCLI("cloudwatch", "put-metric-alarm", "--alarm-name", "cli-sliding-sum", "--namespace", ns,
		"--metric-name", "Bursts", "--comparison-operator", "GreaterThanThreshold", "--evaluation-periods", "1",
		"--period", "60", "--threshold", "15", "--statistic", "Sum", "--evaluation-window", `{"SlidingWindow":{}}`))
	t.Cleanup(func() { runCLIIgnoreErr(awsCLI("cloudwatch", "delete-alarms", "--alarm-names", "cli-sliding-sum")) })
	runCLI(t, awsCLI("cloudwatch", "wait", "alarm-exists", "--alarm-names", "cli-sliding-sum", "--state-value", "ALARM"))

	got := strings.TrimSpace(runCLI(t, awsCLI("cloudwatch", "get-metric-data",
		"--start-time", start.Format(time.RFC3339), "--end-time", start.Add(10*time.Minute).Format(time.RFC3339),
		"--metric-data-queries", fmt.Sprintf(`[{"Id":"m1","MetricStat":{"Metric":{"Namespace":%q,"MetricName":"Hits"},"Period":300,"Stat":"Sum"}}]`, ns),
		"--query", "MetricDataResults[0].[Timestamps[0], Values[0], length(Values)]", "--output", "text")))
	fields := strings.Fields(got)
	if len(fields) != 3 || fields[1] != "3.0" || fields[2] != "1" {
		t.Fatalf("get-metric-data = %q, want one period summing to 3.0", got)
	}
	if ts, err := time.Parse(time.RFC3339, fields[0]); err != nil || !ts.Equal(start) {
		t.Fatalf("period timestamp %q, want the start time %s", fields[0], start.Format(time.RFC3339))
	}
}
