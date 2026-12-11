package cloudwatch_alarm_settings_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	"github.com/e6qu/sockerless-cloud/simulator-aws/terraform-tests/internal/tfsim"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCloudWatchAlarmSettingsTerraform applies an aws_cloudwatch_metric_alarm
// with evaluate_low_sample_count_percentiles, a wall clock evaluation_window
// and a warm_up_configuration, plans no drift, lengthens the warm-up in place,
// sees an alarm without an evaluation_window, which slides, sum datapoints one
// and four minutes before the current minute into one five-minute period, sees a metric math alarm read the
// completed hour of a time zone whose hours start off UTC's, and sees
// CloudWatch refuse a wall clock window over a 120-second period.
func TestCloudWatchAlarmSettingsTerraform(t *testing.T) {
	env := tfsim.Start(t, ".")
	start := time.Now().UTC()
	mm := 5
	for (start.Minute()+mm)%60 < 20 || (start.Minute()+mm)%60 > 40 {
		mm += 5
	}
	offset := time.Duration(5*60+mm) * time.Minute
	hour := start.Add(offset).Truncate(time.Hour).Add(-offset)
	t.Setenv("TF_VAR_math_timezone", fmt.Sprintf("+05:%02d", mm))
	env.Terraform(t, "init")

	for _, minutes := range []string{"30", "90"} {
		vars := []string{"-var", "warm_up_minutes=" + minutes}
		env.Terraform(t, append([]string{"apply", "-auto-approve"}, vars...)...)
		env.Terraform(t, append([]string{"apply", "-auto-approve", "-refresh-only"}, vars...)...)
		var raw map[string]struct {
			Value json.RawMessage `json:"value"`
		}
		require.NoError(t, json.Unmarshal(env.Terraform(t, "output", "-json"), &raw))
		assert.JSONEq(t, `"ignore"`, string(raw["low_sample"].Value))
		assert.JSONEq(t, `"America/New_York"`, string(raw["timezone"].Value))
		assert.JSONEq(t, minutes, string(raw["warm_up_minutes"].Value))
		env.Terraform(t, append([]string{"plan", "-detailed-exitcode"}, vars...)...)
	}

	ctx := context.Background()
	client := cloudwatch.New(cloudwatch.Options{Region: "us-east-1", BaseEndpoint: aws.String(env.Endpoint), HTTPClient: env.Client,
		Credentials: credentials.NewStaticCredentialsProvider("test", "test", "")})
	minute := time.Now().UTC().Truncate(time.Minute)
	_, err := client.PutMetricData(ctx, &cloudwatch.PutMetricDataInput{Namespace: aws.String("Custom/SlidingWindowTerraform"), MetricData: []cwtypes.MetricDatum{
		{MetricName: aws.String("Bursts"), Value: aws.Float64(10), Timestamp: aws.Time(minute.Add(-4 * time.Minute))},
		{MetricName: aws.String("Bursts"), Value: aws.Float64(10), Timestamp: aws.Time(minute.Add(-time.Minute))},
	}})
	require.NoError(t, err)
	_, err = cloudwatch.NewAlarmExistsWaiter(client).WaitForOutput(ctx, &cloudwatch.DescribeAlarmsInput{
		AlarmNames: []string{"tf-alarm-sliding-sum"}, StateValue: cwtypes.StateValueAlarm,
	}, time.Minute)
	require.NoError(t, err, "the last five completed minutes sum to 20")

	_, err = client.PutMetricData(ctx, &cloudwatch.PutMetricDataInput{Namespace: aws.String("Custom/MathWallClockTerraform"), MetricData: []cwtypes.MetricDatum{
		{MetricName: aws.String("Load"), Value: aws.Float64(5), Timestamp: aws.Time(hour.Add(-time.Minute))},
		{MetricName: aws.String("Load"), Value: aws.Float64(0), Timestamp: aws.Time(hour)},
	}})
	require.NoError(t, err)
	_, err = cloudwatch.NewAlarmExistsWaiter(client).WaitForOutput(ctx, &cloudwatch.DescribeAlarmsInput{
		AlarmNames: []string{"tf-alarm-math-wall-clock"}, StateValue: cwtypes.StateValueAlarm,
	}, time.Minute)
	require.NoError(t, err, "the completed local hour holds only the breach")

	out := env.TerraformFails(t, "apply", "-auto-approve", "-no-color", "-var", "warm_up_minutes=90", "-var", "with_refused=true")
	assert.Contains(t, strings.Join(strings.Fields(strings.ReplaceAll(string(out), "│", " ")), " "), "InvalidParameterValue")

	env.Terraform(t, "destroy", "-auto-approve", "-var", "warm_up_minutes=90")
}
