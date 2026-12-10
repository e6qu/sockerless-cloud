package aws_sdk_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func describeMetricAlarm(t *testing.T, client *cloudwatch.Client, name string) cwtypes.MetricAlarm {
	t.Helper()
	out, err := client.DescribeAlarms(ctx, &cloudwatch.DescribeAlarmsInput{AlarmNames: []string{name}})
	require.NoError(t, err)
	require.Len(t, out.MetricAlarms, 1)
	return out.MetricAlarms[0]
}

func putSettingsAlarm(t *testing.T, client *cloudwatch.Client, in *cloudwatch.PutMetricAlarmInput) {
	t.Helper()
	if in.ComparisonOperator == "" {
		in.ComparisonOperator = cwtypes.ComparisonOperatorGreaterThanThreshold
	}
	if in.EvaluationPeriods == nil {
		in.EvaluationPeriods = aws.Int32(1)
	}
	if in.Statistic == "" && in.ExtendedStatistic == nil {
		in.Statistic = cwtypes.StatisticMaximum
	}
	_, err := client.PutMetricAlarm(ctx, in)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = client.DeleteAlarms(ctx, &cloudwatch.DeleteAlarmsInput{AlarmNames: []string{*in.AlarmName}})
	})
}

// TestCloudWatch_AlarmEvaluationSettings round-trips EvaluateLowSampleCountPercentile,
// EvaluationWindow and WarmUpConfiguration, and refuses the values the
// evaluation window and warm-up pages rule out.
func TestCloudWatch_AlarmEvaluationSettings(t *testing.T) {
	t.Parallel()
	client := cloudwatchClient()
	putSettingsAlarm(t, client, &cloudwatch.PutMetricAlarmInput{
		AlarmName:                        aws.String("sdk-settings"),
		Namespace:                        aws.String("Custom/SettingsSDK"),
		MetricName:                       aws.String("Latency"),
		Period:                           aws.Int32(3600),
		ExtendedStatistic:                aws.String("p99"),
		Unit:                             cwtypes.StandardUnitMilliseconds,
		Threshold:                        aws.Float64(100),
		EvaluateLowSampleCountPercentile: aws.String("ignore"),
		EvaluationWindow:                 &cwtypes.EvaluationWindowMemberWallClockWindow{Value: cwtypes.WallClockWindow{Timezone: aws.String("Asia/Kolkata")}},
		WarmUpConfiguration: &cwtypes.WarmUpConfiguration{
			WarmUpPeriodDurationInMinutes:            aws.Int32(30),
			OnlyStartEvaluatingAfterWarmUpPeriodEnds: aws.Bool(true),
		},
	})
	a := describeMetricAlarm(t, client, "sdk-settings")
	assert.Equal(t, "ignore", aws.ToString(a.EvaluateLowSampleCountPercentile))
	assert.Equal(t, cwtypes.StandardUnitMilliseconds, a.Unit)
	window, ok := a.EvaluationWindow.(*cwtypes.EvaluationWindowMemberWallClockWindow)
	require.True(t, ok, "EvaluationWindow is %T", a.EvaluationWindow)
	assert.Equal(t, "Asia/Kolkata", aws.ToString(window.Value.Timezone))
	require.NotNil(t, a.WarmUpConfiguration)
	assert.EqualValues(t, 30, aws.ToInt32(a.WarmUpConfiguration.WarmUpPeriodDurationInMinutes))
	assert.True(t, aws.ToBool(a.WarmUpConfiguration.OnlyStartEvaluatingAfterWarmUpPeriodEnds))
	assert.Equal(t, cwtypes.StateValueInsufficientData, a.StateValue)
	assert.Equal(t, cwtypes.EvaluationState("IN_WARM_UP"), a.EvaluationState)
	require.NotNil(t, a.AlarmConfigurationUpdatedTimestamp)
	assert.WithinDuration(t, time.Now(), *a.AlarmConfigurationUpdatedTimestamp, time.Minute)

	refused := func(in *cloudwatch.PutMetricAlarmInput) string {
		in.AlarmName = aws.String("sdk-settings-refused")
		in.Namespace = aws.String("Custom/SettingsSDK")
		in.MetricName = aws.String("Latency")
		in.ComparisonOperator = cwtypes.ComparisonOperatorGreaterThanThreshold
		in.EvaluationPeriods = aws.Int32(1)
		in.Statistic = cwtypes.StatisticMaximum
		in.Threshold = aws.Float64(1)
		_, err := client.PutMetricAlarm(ctx, in)
		require.Error(t, err)
		return awsErrCode(err)
	}
	assert.Equal(t, "InvalidParameterValue", refused(&cloudwatch.PutMetricAlarmInput{
		Period:           aws.Int32(120),
		EvaluationWindow: &cwtypes.EvaluationWindowMemberWallClockWindow{},
	}), "a wall clock window takes 60, 300, 3600, 86400 or 604800 seconds")
	assert.Equal(t, "InvalidParameterValue", refused(&cloudwatch.PutMetricAlarmInput{
		Period:           aws.Int32(60),
		EvaluationWindow: &cwtypes.EvaluationWindowMemberWallClockWindow{Value: cwtypes.WallClockWindow{Timezone: aws.String("+01:03")}},
	}), "an offset off the five-minute grid")
	assert.Equal(t, "InvalidParameterValue", refused(&cloudwatch.PutMetricAlarmInput{
		Period:              aws.Int32(60),
		WarmUpConfiguration: &cwtypes.WarmUpConfiguration{WarmUpPeriodDurationInMinutes: aws.Int32(2881)},
	}), "a warm-up past two days")
	assert.Equal(t, "InvalidParameterValue", refused(&cloudwatch.PutMetricAlarmInput{
		Period:                           aws.Int32(60),
		EvaluateLowSampleCountPercentile: aws.String("skip"),
	}))
}

// TestCloudWatch_WallClockWindow compares a sliding and a wall clock alarm on
// a breaching datapoint in the current local day: only the sliding window
// sees it, and the wall clock window reads the completed day before. The time
// zone puts local noon near now, so no local midnight falls inside the test.
func TestCloudWatch_WallClockWindow(t *testing.T) {
	t.Parallel()
	client := cloudwatchClient()
	ns := "Custom/WallClockSDK"
	now := time.Now().UTC()
	offset := 12 - now.Hour()
	tz := fmt.Sprintf("%+03d:00", offset)
	_, err := client.PutMetricData(ctx, &cloudwatch.PutMetricDataInput{Namespace: aws.String(ns), MetricData: []cwtypes.MetricDatum{
		{MetricName: aws.String("Today"), Value: aws.Float64(5), Timestamp: aws.Time(now.Add(-time.Minute))},
		{MetricName: aws.String("Yesterday"), Value: aws.Float64(5), Timestamp: aws.Time(now.Add(-24 * time.Hour))},
	}})
	require.NoError(t, err)
	daily := func(name, metric string, window cwtypes.EvaluationWindow) {
		putSettingsAlarm(t, client, &cloudwatch.PutMetricAlarmInput{
			AlarmName: aws.String(name), Namespace: aws.String(ns), MetricName: aws.String(metric),
			Period: aws.Int32(86400), Threshold: aws.Float64(1), EvaluationWindow: window,
			TreatMissingData: aws.String("notBreaching"),
		})
	}
	wall := &cwtypes.EvaluationWindowMemberWallClockWindow{Value: cwtypes.WallClockWindow{Timezone: aws.String(tz)}}
	daily("sdk-sliding-today", "Today", &cwtypes.EvaluationWindowMemberSlidingWindow{})
	daily("sdk-wall-today", "Today", wall)
	daily("sdk-wall-yesterday", "Yesterday", wall)

	awaitAlarmState(ctx, t, client, "sdk-sliding-today", cwtypes.StateValueAlarm, "a sliding window reads the day in progress")
	awaitAlarmState(ctx, t, client, "sdk-wall-today", cwtypes.StateValueOk, "a wall clock window waits for the day to end")
	awaitAlarmState(ctx, t, client, "sdk-wall-yesterday", cwtypes.StateValueAlarm, "a wall clock window reads the completed local day")
	_, ok := describeMetricAlarm(t, client, "sdk-sliding-today").EvaluationWindow.(*cwtypes.EvaluationWindowMemberSlidingWindow)
	assert.True(t, ok)
}

// TestCloudWatch_PercentileLowSampleCount watches p99 over one breaching
// datapoint: an alarm that evaluates low sample counts goes to ALARM, one that
// ignores them keeps its state until 1,000 samples arrive.
func TestCloudWatch_PercentileLowSampleCount(t *testing.T) {
	t.Parallel()
	client := cloudwatchClient()
	ns := "Custom/LowSampleSDK"
	_, err := client.PutMetricData(ctx, &cloudwatch.PutMetricDataInput{Namespace: aws.String(ns), MetricData: []cwtypes.MetricDatum{
		{MetricName: aws.String("Latency"), Value: aws.Float64(500), Timestamp: aws.Time(completedMinute())},
	}})
	require.NoError(t, err)
	p99 := func(name, lowSample string) {
		putSettingsAlarm(t, client, &cloudwatch.PutMetricAlarmInput{
			AlarmName: aws.String(name), Namespace: aws.String(ns), MetricName: aws.String("Latency"),
			Period: aws.Int32(60), ExtendedStatistic: aws.String("p99"), Threshold: aws.Float64(100),
			EvaluateLowSampleCountPercentile: aws.String(lowSample),
		})
	}
	p99("sdk-p99-evaluate", "evaluate")
	p99("sdk-p99-ignore", "ignore")
	awaitAlarmState(ctx, t, client, "sdk-p99-evaluate", cwtypes.StateValueAlarm, "evaluate decides on one sample")
	assert.Equal(t, cwtypes.StateValueInsufficientData, describeMetricAlarm(t, client, "sdk-p99-ignore").StateValue,
		"ignore keeps the state on fewer than 10/(1-0.99) samples")

	_, err = client.PutMetricData(ctx, &cloudwatch.PutMetricDataInput{Namespace: aws.String(ns), MetricData: []cwtypes.MetricDatum{
		{MetricName: aws.String("Latency"), Values: []float64{500}, Counts: []float64{1000}, Timestamp: aws.Time(completedMinute())},
	}})
	require.NoError(t, err)
	awaitAlarmState(ctx, t, client, "sdk-p99-ignore", cwtypes.StateValueAlarm, "1,000 samples are enough for p99")
}

// TestCloudWatch_AlarmWarmUp holds an alarm that waits out its warm-up in
// INSUFFICIENT_DATA while one that may end early evaluates as soon as its
// window fills, and an update never starts a warm-up.
func TestCloudWatch_AlarmWarmUp(t *testing.T) {
	t.Parallel()
	client := cloudwatchClient()
	ns := "Custom/WarmUpSDK"
	now := completedMinute()
	_, err := client.PutMetricData(ctx, &cloudwatch.PutMetricDataInput{Namespace: aws.String(ns), MetricData: []cwtypes.MetricDatum{
		{MetricName: aws.String("Errors"), Value: aws.Float64(5), Timestamp: aws.Time(now.Add(-2 * time.Minute))},
		{MetricName: aws.String("Errors"), Value: aws.Float64(5), Timestamp: aws.Time(now)},
	}})
	require.NoError(t, err)
	warm := func(name string, waitAll bool) {
		putSettingsAlarm(t, client, &cloudwatch.PutMetricAlarmInput{
			AlarmName: aws.String(name), Namespace: aws.String(ns), MetricName: aws.String("Errors"),
			Period: aws.Int32(60), Threshold: aws.Float64(1),
			WarmUpConfiguration: &cwtypes.WarmUpConfiguration{
				WarmUpPeriodDurationInMinutes:            aws.Int32(60),
				OnlyStartEvaluatingAfterWarmUpPeriodEnds: aws.Bool(waitAll),
			},
		})
	}
	warm("sdk-warm-early", false)
	warm("sdk-warm-full", true)
	awaitAlarmState(ctx, t, client, "sdk-warm-early", cwtypes.StateValueAlarm, "a full window ends the warm-up early")
	held := describeMetricAlarm(t, client, "sdk-warm-full")
	assert.Equal(t, cwtypes.StateValueInsufficientData, held.StateValue)
	assert.Equal(t, cwtypes.EvaluationState("IN_WARM_UP"), held.EvaluationState)
	assert.Empty(t, describeMetricAlarm(t, client, "sdk-warm-early").EvaluationState)

	putSettingsAlarm(t, client, &cloudwatch.PutMetricAlarmInput{
		AlarmName: aws.String("sdk-warm-later"), Namespace: aws.String(ns), MetricName: aws.String("Errors"),
		Period: aws.Int32(60), Threshold: aws.Float64(1),
	})
	warm("sdk-warm-later", true)
	later := describeMetricAlarm(t, client, "sdk-warm-later")
	assert.Empty(t, later.EvaluationState, "an update does not start a warm-up")
	assert.Equal(t, cwtypes.StateValueAlarm, later.StateValue)
}

// TestCloudWatch_SlidingWindowEndsAtEvaluation sums a five-minute period over
// datapoints one and four minutes before the current minute: the sliding
// window ends at the alarm's latest evaluation, the end of the last completed
// minute, so one period holds both wherever the five-minute marks fall.
func TestCloudWatch_SlidingWindowEndsAtEvaluation(t *testing.T) {
	t.Parallel()
	client := cloudwatchClient()
	ns := "Custom/SlidingWindowSDK"
	minute := time.Now().UTC().Truncate(time.Minute)
	_, err := client.PutMetricData(ctx, &cloudwatch.PutMetricDataInput{Namespace: aws.String(ns), MetricData: []cwtypes.MetricDatum{
		{MetricName: aws.String("Bursts"), Value: aws.Float64(10), Timestamp: aws.Time(minute.Add(-4 * time.Minute))},
		{MetricName: aws.String("Bursts"), Value: aws.Float64(10), Timestamp: aws.Time(minute.Add(-time.Minute))},
	}})
	require.NoError(t, err)
	putSettingsAlarm(t, client, &cloudwatch.PutMetricAlarmInput{
		AlarmName: aws.String("sdk-sliding-sum"), Namespace: aws.String(ns), MetricName: aws.String("Bursts"),
		Period: aws.Int32(300), Statistic: cwtypes.StatisticSum, Threshold: aws.Float64(15),
		EvaluationWindow: &cwtypes.EvaluationWindowMemberSlidingWindow{},
	})
	awaitAlarmState(ctx, t, client, "sdk-sliding-sum", cwtypes.StateValueAlarm, "the last five completed minutes sum to 20")
}

// TestCloudWatch_GetMetricDataPeriodsRunFromStart asks for five-minute periods
// from a start two minutes past a five-minute boundary: the datapoints one and
// four minutes after the start share the period that starts at StartTime, as
// GetMetricData's examples return timestamps StartTime, StartTime+Period.
func TestCloudWatch_GetMetricDataPeriodsRunFromStart(t *testing.T) {
	t.Parallel()
	client := cloudwatchClient()
	ns := "Custom/PeriodStartSDK"
	start := time.Now().UTC().Truncate(5 * time.Minute).Add(-18 * time.Minute)
	_, err := client.PutMetricData(ctx, &cloudwatch.PutMetricDataInput{Namespace: aws.String(ns), MetricData: []cwtypes.MetricDatum{
		{MetricName: aws.String("Hits"), Value: aws.Float64(1), Timestamp: aws.Time(start.Add(time.Minute))},
		{MetricName: aws.String("Hits"), Value: aws.Float64(2), Timestamp: aws.Time(start.Add(4 * time.Minute))},
	}})
	require.NoError(t, err)
	out, err := client.GetMetricData(ctx, &cloudwatch.GetMetricDataInput{
		StartTime: aws.Time(start), EndTime: aws.Time(start.Add(10 * time.Minute)),
		MetricDataQueries: []cwtypes.MetricDataQuery{{Id: aws.String("m1"), MetricStat: &cwtypes.MetricStat{
			Metric: &cwtypes.Metric{Namespace: aws.String(ns), MetricName: aws.String("Hits")}, Period: aws.Int32(300), Stat: aws.String("Sum"),
		}}},
	})
	require.NoError(t, err)
	require.Len(t, out.MetricDataResults, 1)
	assert.Equal(t, []float64{3}, out.MetricDataResults[0].Values)
	require.Len(t, out.MetricDataResults[0].Timestamps, 1)
	assert.True(t, start.Equal(out.MetricDataResults[0].Timestamps[0]), "timestamp %v, want the start %v", out.MetricDataResults[0].Timestamps[0], start)

	stats, err := client.GetMetricStatistics(ctx, &cloudwatch.GetMetricStatisticsInput{
		Namespace: aws.String(ns), MetricName: aws.String("Hits"), Period: aws.Int32(300),
		StartTime: aws.Time(start), EndTime: aws.Time(start.Add(10 * time.Minute)), Statistics: []cwtypes.Statistic{cwtypes.StatisticSum},
	})
	require.NoError(t, err)
	require.Len(t, stats.Datapoints, 1)
	assert.Equal(t, 3.0, aws.ToFloat64(stats.Datapoints[0].Sum))
	assert.True(t, start.Equal(aws.ToTime(stats.Datapoints[0].Timestamp)))
}

// localHourSplit picks a +05:MM time zone whose hours start MM minutes off
// UTC's and leave now 20 to 40 minutes into the local hour, and answers it
// with the start of that hour.
func localHourSplit(now time.Time) (tz string, hour time.Time) {
	mm := 5
	for (now.Minute()+mm)%60 < 20 || (now.Minute()+mm)%60 > 40 {
		mm += 5
	}
	offset := time.Duration(5*60+mm) * time.Minute
	return fmt.Sprintf("+05:%02d", mm), now.Add(offset).Truncate(time.Hour).Add(-offset)
}

// TestCloudWatch_MetricMathWallClockWindow watches the minimum of an hour in
// a time zone off UTC's hours: a breaching datapoint ends the completed local
// hour and a quiet one starts the hour in progress, so only a window aligned
// to the zone reads the breach alone.
func TestCloudWatch_MetricMathWallClockWindow(t *testing.T) {
	t.Parallel()
	client := cloudwatchClient()
	ns := "Custom/MathWallClockSDK"
	tz, hour := localHourSplit(time.Now().UTC())
	_, err := client.PutMetricData(ctx, &cloudwatch.PutMetricDataInput{Namespace: aws.String(ns), MetricData: []cwtypes.MetricDatum{
		{MetricName: aws.String("Load"), Value: aws.Float64(5), Timestamp: aws.Time(hour.Add(-time.Minute))},
		{MetricName: aws.String("Load"), Value: aws.Float64(0), Timestamp: aws.Time(hour)},
	}})
	require.NoError(t, err)
	_, err = client.PutMetricAlarm(ctx, &cloudwatch.PutMetricAlarmInput{
		AlarmName: aws.String("sdk-math-wall-clock"), ComparisonOperator: cwtypes.ComparisonOperatorGreaterThanThreshold,
		EvaluationPeriods: aws.Int32(1), Threshold: aws.Float64(1), TreatMissingData: aws.String("notBreaching"),
		EvaluationWindow: &cwtypes.EvaluationWindowMemberWallClockWindow{Value: cwtypes.WallClockWindow{Timezone: aws.String(tz)}},
		Metrics: []cwtypes.MetricDataQuery{
			{Id: aws.String("m1"), ReturnData: aws.Bool(false), MetricStat: &cwtypes.MetricStat{
				Metric: &cwtypes.Metric{Namespace: aws.String(ns), MetricName: aws.String("Load")}, Period: aws.Int32(3600), Stat: aws.String("Minimum"),
			}},
			{Id: aws.String("e1"), Expression: aws.String("m1 * 1"), ReturnData: aws.Bool(true)},
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = client.DeleteAlarms(ctx, &cloudwatch.DeleteAlarmsInput{AlarmNames: []string{"sdk-math-wall-clock"}})
	})
	awaitAlarmState(ctx, t, client, "sdk-math-wall-clock", cwtypes.StateValueAlarm, "the completed local hour holds only the breach")
}
