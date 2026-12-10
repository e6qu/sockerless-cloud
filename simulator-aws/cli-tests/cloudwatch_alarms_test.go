package aws_cli_test

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// TestCloudWatchCLI_MetricAlarms covers put-metric-alarm, describe-alarms with
// the metric-derived StateValue, and delete-alarms over the awsJson protocol
// the aws CLI uses.
func TestCloudWatchCLI_MetricAlarms(t *testing.T) {
	t.Parallel()
	ns := "Custom/AlarmsCLI"
	runCLI(t, awsCLI("cloudwatch", "put-metric-data", "--namespace", ns,
		"--metric-data", `[{"MetricName":"Latency","Value":5,"Unit":"Milliseconds","Timestamp":"`+time.Now().UTC().Add(-time.Minute).Format(time.RFC3339)+`"}]`))

	runCLI(t, awsCLI("cloudwatch", "put-metric-alarm",
		"--alarm-name", "cli-alarm", "--namespace", ns, "--metric-name", "Latency",
		"--comparison-operator", "GreaterThanThreshold", "--evaluation-periods", "1",
		"--period", "60", "--threshold", "0", "--statistic", "Sum",
		"--treat-missing-data", "notBreaching"))

	state := strings.TrimSpace(runCLI(t, awsCLI("cloudwatch", "describe-alarms",
		"--alarm-names", "cli-alarm",
		"--query", "MetricAlarms[0].StateValue", "--output", "text")))
	if state != "ALARM" {
		t.Fatalf("describe-alarms StateValue = %q, want ALARM (value 5 > threshold 0)", state)
	}

	runCLI(t, awsCLI("cloudwatch", "delete-alarms", "--alarm-names", "cli-alarm"))
	remaining := strings.TrimSpace(runCLI(t, awsCLI("cloudwatch", "describe-alarms",
		"--alarm-names", "cli-alarm",
		"--query", "length(MetricAlarms)", "--output", "text")))
	if remaining != "0" {
		t.Fatalf("alarm should be deleted; MetricAlarms length = %q", remaining)
	}
}

func TestCloudWatchCLI_AlarmActionConfiguration(t *testing.T) {
	t.Parallel()
	runCLI(t, awsCLI("cloudwatch", "put-metric-alarm",
		"--alarm-name", "cli-ac-metric", "--namespace", "Custom/ActionConfigurationCLI", "--metric-name", "Errors",
		"--comparison-operator", "GreaterThanThreshold", "--evaluation-periods", "1",
		"--period", "60", "--threshold", "1", "--statistic", "Sum",
		"--tags", "Key=team,Value=payments",
		"--action-configuration", `{"AlarmTagsPropagation":{"Enabled":true,"IncludedTagKeys":["team"]}}`))
	t.Cleanup(func() { runCLIIgnoreErr(awsCLI("cloudwatch", "delete-alarms", "--alarm-names", "cli-ac-metric")) })
	t.Cleanup(func() { runCLIIgnoreErr(awsCLI("cloudwatch", "delete-alarms", "--alarm-names", "cli-ac-composite")) })
	runCLI(t, awsCLI("cloudwatch", "put-composite-alarm",
		"--alarm-name", "cli-ac-composite", "--alarm-rule", `ALARM("cli-ac-metric")`,
		"--action-configuration", `{"AlarmTagsPropagation":{"Enabled":true,"ExcludedTagKeys":["internal"]}}`))

	included := strings.TrimSpace(runCLI(t, awsCLI("cloudwatch", "describe-alarms",
		"--alarm-names", "cli-ac-metric",
		"--query", "MetricAlarms[0].ActionConfiguration.AlarmTagsPropagation.[Enabled, IncludedTagKeys[0]]", "--output", "text")))
	if included != "True\tteam" {
		t.Fatalf("metric alarm ActionConfiguration = %q, want enabled with IncludedTagKeys [team]", included)
	}
	excluded := strings.TrimSpace(runCLI(t, awsCLI("cloudwatch", "describe-alarms",
		"--alarm-names", "cli-ac-composite", "--alarm-types", "CompositeAlarm",
		"--query", "CompositeAlarms[0].ActionConfiguration.AlarmTagsPropagation.ExcludedTagKeys[0]", "--output", "text")))
	if excluded != "internal" {
		t.Fatalf("composite alarm ExcludedTagKeys = %q, want internal", excluded)
	}

	out := runCLIExpectError(t, awsCLI("cloudwatch", "put-composite-alarm",
		"--alarm-name", "cli-ac-composite", "--alarm-rule", `ALARM("cli-ac-metric")`,
		"--action-configuration", `{"AlarmTagsPropagation":{"Enabled":true,"IncludedTagKeys":["team"],"ExcludedTagKeys":["internal"]}}`))
	if !strings.Contains(out, "InvalidParameterCombination") {
		t.Fatalf("both key lists: %s, want InvalidParameterCombination", out)
	}
}

// TestCloudWatchCLI_MOutOfNAlarm covers --datapoints-to-alarm: with datapoints
// 5, 0, 5 over three periods, an alarm that needs 2 of 3 breaching datapoints
// fires and one that needs all 3 stays OK.
func TestCloudWatchCLI_MOutOfNAlarm(t *testing.T) {
	t.Parallel()
	ns := "Custom/MOutOfNCLI"
	now := time.Now().UTC()
	var data []string
	for i, v := range []int{5, 0, 5} {
		data = append(data, fmt.Sprintf(`{"MetricName":"Errors","Value":%d,"Timestamp":%q}`,
			v, now.Add(time.Duration(i-3)*time.Minute).Format(time.RFC3339)))
	}
	runCLI(t, awsCLI("cloudwatch", "put-metric-data", "--namespace", ns,
		"--metric-data", "["+strings.Join(data, ",")+"]"))

	put := func(name string, m ...string) {
		args := append([]string{"cloudwatch", "put-metric-alarm",
			"--alarm-name", name, "--namespace", ns, "--metric-name", "Errors",
			"--comparison-operator", "GreaterThanThreshold", "--evaluation-periods", "3",
			"--period", "60", "--threshold", "1", "--statistic", "Maximum"}, m...)
		runCLI(t, awsCLI(args...))
		t.Cleanup(func() { runCLIIgnoreErr(awsCLI("cloudwatch", "delete-alarms", "--alarm-names", name)) })
	}
	put("cli-m-of-n-2", "--datapoints-to-alarm", "2")
	put("cli-m-of-n-3")

	runCLI(t, awsCLI("cloudwatch", "wait", "alarm-exists",
		"--alarm-names", "cli-m-of-n-2", "--state-value", "ALARM"))
	runCLI(t, awsCLI("cloudwatch", "wait", "alarm-exists",
		"--alarm-names", "cli-m-of-n-3", "--state-value", "OK"))

	m := strings.TrimSpace(runCLI(t, awsCLI("cloudwatch", "describe-alarms",
		"--alarm-names", "cli-m-of-n-2", "cli-m-of-n-3",
		"--query", "MetricAlarms[].[AlarmName,DatapointsToAlarm]", "--output", "text")))
	if m != "cli-m-of-n-2\t2\ncli-m-of-n-3\tNone" {
		t.Fatalf("describe-alarms DatapointsToAlarm = %q, want 2 for cli-m-of-n-2 and none for cli-m-of-n-3", m)
	}
}
