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
	require.ErrorAs(t, put(cwtypes.MetricDatum{Value: aws.Float64(1), Timestamp: aws.Time(time.Now().Add(-15 * 24 * time.Hour))}), &invalid,
		"a time stamp over two weeks old")
	require.ErrorAs(t, put(cwtypes.MetricDatum{Value: aws.Float64(1), Timestamp: aws.Time(time.Now().Add(3 * time.Hour))}), &invalid,
		"a time stamp over two hours ahead")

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

// TestCloudWatch_StorageResolutionAndStartRounding publishes the same values
// at high and at regular resolution: CloudWatch keeps the seconds of the
// first and stores the second per minute, and rounds a query's start down.
func TestCloudWatch_StorageResolutionAndStartRounding(t *testing.T) {
	t.Parallel()
	client := cloudwatchClient()
	ns := uniquename.New("Custom/Resolution")
	start := time.Now().UTC().Truncate(time.Minute).Add(-5 * time.Minute)
	datum := func(name string, at time.Time, v float64, resolution *int32) cwtypes.MetricDatum {
		return cwtypes.MetricDatum{MetricName: aws.String(name), Timestamp: aws.Time(at), Value: aws.Float64(v), StorageResolution: resolution}
	}
	_, err := client.PutMetricData(ctx, &cloudwatch.PutMetricDataInput{
		Namespace: aws.String(ns),
		MetricData: []cwtypes.MetricDatum{
			datum("High", start.Add(12*time.Second), 1, aws.Int32(1)),
			datum("High", start.Add(25*time.Second), 2, aws.Int32(1)),
			datum("Regular", start.Add(12*time.Second), 1, nil),
			datum("Regular", start.Add(25*time.Second), 2, aws.Int32(60)),
		},
	})
	require.NoError(t, err)

	sums := func(metric string, from time.Time, period int32) map[time.Time]float64 {
		out, err := client.GetMetricStatistics(ctx, &cloudwatch.GetMetricStatisticsInput{
			Namespace: aws.String(ns), MetricName: aws.String(metric),
			StartTime: aws.Time(from), EndTime: aws.Time(start.Add(time.Minute)), Period: aws.Int32(period),
			Statistics: []cwtypes.Statistic{cwtypes.StatisticSum},
		})
		require.NoError(t, err)
		got := map[time.Time]float64{}
		for _, dp := range out.Datapoints {
			got[dp.Timestamp.UTC()] = aws.ToFloat64(dp.Sum)
		}
		return got
	}
	assert.Equal(t, map[time.Time]float64{start.Add(10 * time.Second): 1, start.Add(20 * time.Second): 2}, sums("High", start, 10))
	assert.Equal(t, map[time.Time]float64{start: 3}, sums("Regular", start, 10))
	assert.Equal(t, map[time.Time]float64{start: 3}, sums("High", start.Add(30*time.Second), 60), "a start rounds down to the minute")
	assert.Equal(t, map[time.Time]float64{start.Add(20 * time.Second): 2}, sums("High", start.Add(25*time.Second), 10), "a start rounds down to the period")

	data, err := client.GetMetricData(ctx, &cloudwatch.GetMetricDataInput{
		StartTime: aws.Time(start.Add(15 * time.Second)), EndTime: aws.Time(start.Add(time.Minute)),
		ScanBy: cwtypes.ScanByTimestampAscending,
		MetricDataQueries: []cwtypes.MetricDataQuery{{
			Id: aws.String("high"),
			MetricStat: &cwtypes.MetricStat{
				Metric: &cwtypes.Metric{Namespace: aws.String(ns), MetricName: aws.String("High")},
				Period: aws.Int32(10), Stat: aws.String("Sum"),
			},
		}},
	})
	require.NoError(t, err)
	require.Len(t, data.MetricDataResults, 1)
	var stamps []time.Time
	for _, ts := range data.MetricDataResults[0].Timestamps {
		stamps = append(stamps, ts.UTC())
	}
	assert.Equal(t, []time.Time{start.Add(10 * time.Second), start.Add(20 * time.Second)}, stamps)
	assert.Equal(t, []float64{1, 2}, data.MetricDataResults[0].Values)

	old := start.Add(-4 * time.Hour)
	_, err = client.PutMetricData(ctx, &cloudwatch.PutMetricDataInput{
		Namespace:  aws.String(ns),
		MetricData: []cwtypes.MetricDatum{datum("Old", old.Add(12*time.Second), 5, aws.Int32(1))},
	})
	require.NoError(t, err)
	oldSums := func(period int32) map[time.Time]float64 {
		out, err := client.GetMetricStatistics(ctx, &cloudwatch.GetMetricStatisticsInput{
			Namespace: aws.String(ns), MetricName: aws.String("Old"),
			StartTime: aws.Time(old), EndTime: aws.Time(old.Add(time.Minute)), Period: aws.Int32(period),
			Statistics: []cwtypes.Statistic{cwtypes.StatisticSum},
		})
		require.NoError(t, err)
		got := map[time.Time]float64{}
		for _, dp := range out.Datapoints {
			got[dp.Timestamp.UTC()] = aws.ToFloat64(dp.Sum)
		}
		return got
	}
	assert.Empty(t, oldSums(10), "a start over three hours old needs a period of whole minutes")
	assert.Equal(t, map[time.Time]float64{old: 5}, oldSums(60))

	var invalid *cwtypes.InvalidParameterValueException
	_, err = client.PutMetricData(ctx, &cloudwatch.PutMetricDataInput{
		Namespace:  aws.String(ns),
		MetricData: []cwtypes.MetricDatum{datum("Refused", start, 1, aws.Int32(30))},
	})
	require.ErrorAs(t, err, &invalid)
}
