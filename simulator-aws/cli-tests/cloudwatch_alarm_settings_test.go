package aws_cli_test

import (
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
