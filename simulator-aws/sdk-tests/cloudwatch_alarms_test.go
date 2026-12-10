package aws_sdk_test

import (
	"errors"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	smithy "github.com/aws/smithy-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCloudWatch_MetricAlarms covers PutMetricAlarm, DescribeAlarms and
// DeleteAlarms over rpc-v2-cbor: StateValue derives from the metric data (ALARM
// with a breaching datapoint, OK when missing data is not breaching), and tags
// round-trip.
func TestCloudWatch_MetricAlarms(t *testing.T) {
	t.Parallel()
	client := cloudwatchClient()
	ns := "Custom/AlarmsSDK"

	_, err := client.PutMetricData(ctx, &cloudwatch.PutMetricDataInput{
		Namespace: aws.String(ns),
		MetricData: []cwtypes.MetricDatum{
			{MetricName: aws.String("Errors"), Value: aws.Float64(5), Timestamp: aws.Time(completedMinute())},
		},
	})
	require.NoError(t, err)

	_, err = client.PutMetricAlarm(ctx, &cloudwatch.PutMetricAlarmInput{
		AlarmName:          aws.String("sdk-alarm"),
		AlarmDescription:   aws.String("errors breaching"),
		Namespace:          aws.String(ns),
		MetricName:         aws.String("Errors"),
		ComparisonOperator: cwtypes.ComparisonOperatorGreaterThanThreshold,
		EvaluationPeriods:  aws.Int32(1),
		Period:             aws.Int32(60),
		Threshold:          aws.Float64(0),
		Statistic:          cwtypes.StatisticSum,
		TreatMissingData:   aws.String("notBreaching"),
		Tags:               []cwtypes.Tag{{Key: aws.String("env"), Value: aws.String("test")}},
	})
	require.NoError(t, err)

	// A new alarm starts in INSUFFICIENT_DATA and reaches ALARM when CloudWatch
	// evaluates the breaching datapoint, so wait for the transition.
	a := awaitAlarmState(ctx, t, client, "sdk-alarm", cwtypes.StateValueAlarm, "value 5 > threshold 0 → ALARM")
	assert.Equal(t, "sdk-alarm", aws.ToString(a.AlarmName))
	assert.Contains(t, aws.ToString(a.AlarmArn), ":alarm:sdk-alarm")
	assert.Equal(t, "GreaterThanThreshold", string(a.ComparisonOperator))
	assert.InDelta(t, 0, aws.ToFloat64(a.Threshold), 0.001)

	tags, err := client.ListTagsForResource(ctx, &cloudwatch.ListTagsForResourceInput{ResourceARN: a.AlarmArn})
	require.NoError(t, err)
	require.Len(t, tags.Tags, 1)
	assert.Equal(t, "env", aws.ToString(tags.Tags[0].Key))
	assert.Equal(t, "test", aws.ToString(tags.Tags[0].Value))

	// With no data and notBreaching, the alarm evaluates to OK.
	_, err = client.PutMetricAlarm(ctx, &cloudwatch.PutMetricAlarmInput{
		AlarmName:          aws.String("sdk-alarm-ok"),
		Namespace:          aws.String(ns),
		MetricName:         aws.String("NoData"),
		ComparisonOperator: cwtypes.ComparisonOperatorGreaterThanThreshold,
		EvaluationPeriods:  aws.Int32(1),
		Period:             aws.Int32(60),
		Threshold:          aws.Float64(0),
		Statistic:          cwtypes.StatisticSum,
		TreatMissingData:   aws.String("notBreaching"),
	})
	require.NoError(t, err)
	awaitAlarmState(ctx, t, client, "sdk-alarm-ok", cwtypes.StateValueOk, "no data + notBreaching → OK")

	_, err = client.DeleteAlarms(ctx, &cloudwatch.DeleteAlarmsInput{AlarmNames: []string{"sdk-alarm", "sdk-alarm-ok"}})
	require.NoError(t, err)
	gone, err := client.DescribeAlarms(ctx, &cloudwatch.DescribeAlarmsInput{AlarmNames: []string{"sdk-alarm"}})
	require.NoError(t, err)
	assert.Empty(t, gone.MetricAlarms)
}

// TestCloudWatch_MetricAlarmValidation expects PutMetricAlarm to reject what
// CloudWatch validates rather than default to 0: EvaluationPeriods below 1, and
// a single-metric alarm without Period. The model does not require either, so
// the SDK sends a 0 through.
func TestCloudWatch_MetricAlarmValidation(t *testing.T) {
	t.Parallel()
	client := cloudwatchClient()
	ns := "Custom/AlarmValidation"

	apiCode := func(err error) string {
		var apiErr smithy.APIError
		if errors.As(err, &apiErr) {
			return apiErr.ErrorCode()
		}
		return ""
	}

	_, err := client.PutMetricAlarm(ctx, &cloudwatch.PutMetricAlarmInput{
		AlarmName:          aws.String("bad-eval"),
		Namespace:          aws.String(ns),
		MetricName:         aws.String("M"),
		ComparisonOperator: cwtypes.ComparisonOperatorGreaterThanThreshold,
		EvaluationPeriods:  aws.Int32(0),
		Period:             aws.Int32(60),
		Threshold:          aws.Float64(0),
		Statistic:          cwtypes.StatisticSum,
	})
	require.Error(t, err)
	assert.Equal(t, "MissingParameter", apiCode(err))
	assert.Contains(t, err.Error(), "EvaluationPeriods")

	_, err = client.PutMetricAlarm(ctx, &cloudwatch.PutMetricAlarmInput{
		AlarmName:          aws.String("bad-period"),
		Namespace:          aws.String(ns),
		MetricName:         aws.String("M"),
		ComparisonOperator: cwtypes.ComparisonOperatorGreaterThanThreshold,
		EvaluationPeriods:  aws.Int32(1),
		Period:             aws.Int32(0),
		Threshold:          aws.Float64(0),
		Statistic:          cwtypes.StatisticSum,
	})
	require.Error(t, err)
	assert.Equal(t, "MissingParameter", apiCode(err))
	assert.Contains(t, err.Error(), "Period")
}

// TestCloudWatch_MOutOfNAlarm covers DatapointsToAlarm: over the periods
// breaching, not breaching, breaching, a 2 out of 3 alarm goes to ALARM while a
// 3 out of 3 alarm on the same data stays OK, and DescribeAlarms returns M.
func TestCloudWatch_MOutOfNAlarm(t *testing.T) {
	t.Parallel()
	client := cloudwatchClient()
	ns := "Custom/MOutOfNSDK"
	now := time.Now().UTC()
	var data []cwtypes.MetricDatum
	for i, v := range []float64{5, 0, 5} {
		data = append(data, cwtypes.MetricDatum{
			MetricName: aws.String("Errors"), Value: aws.Float64(v),
			Timestamp: aws.Time(now.Add(time.Duration(i-3) * time.Minute)),
		})
	}
	_, err := client.PutMetricData(ctx, &cloudwatch.PutMetricDataInput{Namespace: aws.String(ns), MetricData: data})
	require.NoError(t, err)

	put := func(name string, m *int32) {
		_, err := client.PutMetricAlarm(ctx, &cloudwatch.PutMetricAlarmInput{
			AlarmName:          aws.String(name),
			Namespace:          aws.String(ns),
			MetricName:         aws.String("Errors"),
			ComparisonOperator: cwtypes.ComparisonOperatorGreaterThanThreshold,
			EvaluationPeriods:  aws.Int32(3),
			DatapointsToAlarm:  m,
			Period:             aws.Int32(60),
			Threshold:          aws.Float64(1),
			Statistic:          cwtypes.StatisticMaximum,
		})
		require.NoError(t, err)
		t.Cleanup(func() { _, _ = client.DeleteAlarms(ctx, &cloudwatch.DeleteAlarmsInput{AlarmNames: []string{name}}) })
	}
	put("sdk-m-of-n-2", aws.Int32(2))
	put("sdk-m-of-n-3", nil)

	a := awaitAlarmState(ctx, t, client, "sdk-m-of-n-2", cwtypes.StateValueAlarm, "2 of the 3 most recent datapoints breach")
	assert.EqualValues(t, 2, aws.ToInt32(a.DatapointsToAlarm))
	assert.EqualValues(t, 3, aws.ToInt32(a.EvaluationPeriods))
	b := awaitAlarmState(ctx, t, client, "sdk-m-of-n-3", cwtypes.StateValueOk, "only 2 of the 3 most recent datapoints breach")
	assert.Nil(t, b.DatapointsToAlarm, "an alarm made without DatapointsToAlarm returns none")
}
