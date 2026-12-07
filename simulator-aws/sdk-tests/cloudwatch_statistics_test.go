package aws_sdk_test

import (
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// cwStatValues answers each statistic's value for the one period starting at
// start, or no value when the statistic has none there.
func cwStatValues(t *testing.T, client *cloudwatch.Client, ns, metric string, start time.Time, stats ...string) map[string][]float64 {
	t.Helper()
	var queries []cwtypes.MetricDataQuery
	ids := map[string]string{}
	for i, stat := range stats {
		id := "s" + string(rune('a'+i))
		ids[id] = stat
		queries = append(queries, cwtypes.MetricDataQuery{
			Id: aws.String(id),
			MetricStat: &cwtypes.MetricStat{
				Metric: &cwtypes.Metric{Namespace: aws.String(ns), MetricName: aws.String(metric)},
				Period: aws.Int32(60), Stat: aws.String(stat),
			},
		})
	}
	out, err := client.GetMetricData(ctx, &cloudwatch.GetMetricDataInput{
		StartTime: aws.Time(start), EndTime: aws.Time(start.Add(time.Minute)),
		MetricDataQueries: queries,
	})
	require.NoError(t, err)
	got := map[string][]float64{}
	for _, r := range out.MetricDataResults {
		if len(r.Values) == 0 {
			got[ids[aws.ToString(r.Id)]] = nil
			continue
		}
		got[ids[aws.ToString(r.Id)]] = r.Values
	}
	return got
}

// TestCloudWatch_ValuesAndCountsServeEveryStatistic publishes the values 1 to
// 100 through Values and Counts and reads each statistic the
// statistics-definitions page defines.
func TestCloudWatch_ValuesAndCountsServeEveryStatistic(t *testing.T) {
	t.Parallel()
	client := cloudwatchClient()
	ns := uniquename.New("Custom/Statistics")
	start := time.Now().UTC().Truncate(time.Minute).Add(-5 * time.Minute)

	values := make([]float64, 0, 100)
	for v := 1; v <= 100; v++ {
		values = append(values, float64(v))
	}
	counts := make([]float64, 100)
	for i := range counts {
		counts[i] = 1
	}
	_, err := client.PutMetricData(ctx, &cloudwatch.PutMetricDataInput{
		Namespace: aws.String(ns),
		MetricData: []cwtypes.MetricDatum{
			{MetricName: aws.String("Latency"), Timestamp: aws.Time(start), Values: values[:50], Counts: counts[:50]},
			{MetricName: aws.String("Latency"), Timestamp: aws.Time(start.Add(time.Second)), Values: values[50:]},
		},
	})
	require.NoError(t, err)

	got := cwStatValues(t, client, ns, "Latency", start,
		"SampleCount", "Sum", "Average", "p99", "p50", "tm90", "TM(2%:98%)", "IQM", "WM(10%:90%)",
		"PR(:30)", "PR(10:20)", "TC(:95%)", "ts90", "TC(80:500)", "TM(150:1000)")
	want := map[string][]float64{
		"SampleCount": {100}, "Sum": {5050}, "Average": {50.5},
		"p99": {99}, "p50": {50},
		"tm90": {45.5}, "TM(2%:98%)": {50.5}, "IQM": {50.5},
		"WM(10%:90%)": {(10*10 + 4040 + 10*90) / 100.0},
		"PR(:30)":     {30}, "PR(10:20)": {10},
		"TC(:95%)": {95}, "ts90": {4095}, "TC(80:500)": {20},
		"TM(150:1000)": nil,
	}
	for stat, w := range want {
		if w == nil {
			assert.Nil(t, got[stat], stat)
			continue
		}
		assert.InDeltaSlice(t, w, got[stat], 1e-9, stat)
	}

	stats, err := client.GetMetricStatistics(ctx, &cloudwatch.GetMetricStatisticsInput{
		Namespace: aws.String(ns), MetricName: aws.String("Latency"),
		StartTime: aws.Time(start), EndTime: aws.Time(start.Add(time.Minute)), Period: aws.Int32(60),
		ExtendedStatistics: []string{"p90", "p99.9"},
	})
	require.NoError(t, err)
	require.Len(t, stats.Datapoints, 1)
	assert.Equal(t, map[string]float64{"p90": 90, "p99.9": 100}, stats.Datapoints[0].ExtendedStatistics)
}

// TestCloudWatch_StatisticSetsHideTheRawValues publishes statistic sets: the
// basic statistics combine them, and the percentiles have a value only while
// every set stands for one repeated value.
func TestCloudWatch_StatisticSetsHideTheRawValues(t *testing.T) {
	t.Parallel()
	client := cloudwatchClient()
	ns := uniquename.New("Custom/StatisticSets")
	start := time.Now().UTC().Truncate(time.Minute).Add(-5 * time.Minute)
	set := func(count, sum, lo, hi float64) *cwtypes.StatisticSet {
		return &cwtypes.StatisticSet{SampleCount: aws.Float64(count), Sum: aws.Float64(sum), Minimum: aws.Float64(lo), Maximum: aws.Float64(hi)}
	}

	_, err := client.PutMetricData(ctx, &cloudwatch.PutMetricDataInput{
		Namespace: aws.String(ns),
		MetricData: []cwtypes.MetricDatum{
			{MetricName: aws.String("Equal"), Timestamp: aws.Time(start), StatisticValues: set(4, 20, 5, 5)},
			{MetricName: aws.String("Equal"), Timestamp: aws.Time(start), Value: aws.Float64(9)},
			{MetricName: aws.String("Mixed"), Timestamp: aws.Time(start), StatisticValues: set(3, 12, 1, 7)},
			{MetricName: aws.String("Mixed"), Timestamp: aws.Time(start), Value: aws.Float64(8)},
		},
	})
	require.NoError(t, err)

	equal := cwStatValues(t, client, ns, "Equal", start, "SampleCount", "Sum", "Maximum", "p50", "p90")
	assert.Equal(t, map[string][]float64{"SampleCount": {5}, "Sum": {29}, "Maximum": {9}, "p50": {5}, "p90": {9}}, equal)

	mixed := cwStatValues(t, client, ns, "Mixed", start, "SampleCount", "Sum", "Average", "Minimum", "Maximum", "p50")
	assert.Equal(t, map[string][]float64{"SampleCount": {4}, "Sum": {20}, "Average": {5}, "Minimum": {1}, "Maximum": {8}, "p50": nil}, mixed)
}

func TestCloudWatch_PercentilesSkipNegativeValues(t *testing.T) {
	t.Parallel()
	client := cloudwatchClient()
	ns := uniquename.New("Custom/Negative")
	start := time.Now().UTC().Truncate(time.Minute).Add(-5 * time.Minute)
	_, err := client.PutMetricData(ctx, &cloudwatch.PutMetricDataInput{
		Namespace:  aws.String(ns),
		MetricData: []cwtypes.MetricDatum{{MetricName: aws.String("Delta"), Timestamp: aws.Time(start), Values: []float64{-3, 4, 10}}},
	})
	require.NoError(t, err)
	got := cwStatValues(t, client, ns, "Delta", start, "Sum", "p50")
	assert.Equal(t, map[string][]float64{"Sum": {11}, "p50": nil}, got)
}

func TestCloudWatch_MetricDataAndStatisticRefusals(t *testing.T) {
	t.Parallel()
	client := cloudwatchClient()
	ns := uniquename.New("Custom/Refusals")
	put := func(d cwtypes.MetricDatum) error {
		d.MetricName = aws.String("Refused")
		_, err := client.PutMetricData(ctx, &cloudwatch.PutMetricDataInput{Namespace: aws.String(ns), MetricData: []cwtypes.MetricDatum{d}})
		return err
	}
	var combination *cwtypes.InvalidParameterCombinationException
	require.ErrorAs(t, put(cwtypes.MetricDatum{
		Value:           aws.Float64(1),
		StatisticValues: &cwtypes.StatisticSet{SampleCount: aws.Float64(1), Sum: aws.Float64(1), Minimum: aws.Float64(1), Maximum: aws.Float64(1)},
	}), &combination)

	var invalid *cwtypes.InvalidParameterValueException
	require.ErrorAs(t, put(cwtypes.MetricDatum{Values: []float64{1, 2}, Counts: []float64{1}}), &invalid)
	tooMany := make([]float64, 151)
	require.ErrorAs(t, put(cwtypes.MetricDatum{Values: tooMany}), &invalid)

	list, err := client.ListMetrics(ctx, &cloudwatch.ListMetricsInput{Namespace: aws.String(ns)})
	require.NoError(t, err)
	assert.Empty(t, list.Metrics, "a refused request stores nothing")

	now := time.Now().UTC()
	_, err = client.GetMetricStatistics(ctx, &cloudwatch.GetMetricStatisticsInput{
		Namespace: aws.String(ns), MetricName: aws.String("Refused"),
		StartTime: aws.Time(now.Add(-time.Hour)), EndTime: aws.Time(now), Period: aws.Int32(60),
		Statistics: []cwtypes.Statistic{cwtypes.StatisticSum}, ExtendedStatistics: []string{"p99"},
	})
	require.ErrorAs(t, err, &combination)
	_, err = client.GetMetricStatistics(ctx, &cloudwatch.GetMetricStatisticsInput{
		Namespace: aws.String(ns), MetricName: aws.String("Refused"),
		StartTime: aws.Time(now.Add(-time.Hour)), EndTime: aws.Time(now), Period: aws.Int32(60),
		ExtendedStatistics: []string{"tm90"},
	})
	require.ErrorAs(t, err, &invalid)

	_, err = client.GetMetricData(ctx, &cloudwatch.GetMetricDataInput{
		StartTime: aws.Time(now.Add(-time.Hour)), EndTime: aws.Time(now),
		MetricDataQueries: []cwtypes.MetricDataQuery{{
			Id: aws.String("bad"),
			MetricStat: &cwtypes.MetricStat{
				Metric: &cwtypes.Metric{Namespace: aws.String(ns), MetricName: aws.String("Refused")},
				Period: aws.Int32(60), Stat: aws.String("TM99"),
			},
		}},
	})
	require.ErrorAs(t, err, &invalid)

	_, err = client.PutMetricAlarm(ctx, &cloudwatch.PutMetricAlarmInput{
		AlarmName: aws.String(uniquename.New("both-statistics")), Namespace: aws.String(ns), MetricName: aws.String("Refused"),
		Statistic: cwtypes.StatisticAverage, ExtendedStatistic: aws.String("p99"),
		Period: aws.Int32(60), EvaluationPeriods: aws.Int32(1), Threshold: aws.Float64(1),
		ComparisonOperator: cwtypes.ComparisonOperatorGreaterThanThreshold,
	})
	require.ErrorAs(t, err, &combination)
}
