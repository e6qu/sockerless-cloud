package main

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"time"

	"github.com/e6qu/sockerless-cloud/sim/metricstat"
)

// cwStatistic is one statistic the statistics-definitions page names: the
// five basic statistics, or an extended statistic over a period's raw values.
type cwStatistic struct {
	name string
	// kind is the basic statistic's name, or p, TM, WM, TC, TS or PR.
	kind string
	pct  float64
	rng  metricstat.Range
}

var (
	cwPercentileStat = regexp.MustCompile(`^p(\d{1,3}(?:\.\d{1,10})?)$`)
	cwShortTrimStat  = regexp.MustCompile(`^(tm|wm|tc|ts)(\d{1,3}(?:\.\d{1,10})?)$`)
	cwRangeStat      = regexp.MustCompile(`^(TM|WM|TC|TS|PR)\(([^:()]*):([^:()]*)\)$`)
	cwStatBound      = regexp.MustCompile(`^(-?\d+(?:\.\d{1,10})?)(%?)$`)
)

func cwIsBasicStatistic(name string) bool {
	switch name {
	case "SampleCount", "Sum", "Average", "Minimum", "Maximum":
		return true
	}
	return false
}

// cwParseStatistic reads a statistic as GetMetricData, PutMetricAlarm and
// GetMetricStatistics name it: one lowercase number abbreviates an upper
// percentile bound, and a range in parentheses takes uppercase letters.
func cwParseStatistic(name string) (cwStatistic, bool) {
	stat := cwStatistic{name: name, kind: name}
	switch {
	case cwIsBasicStatistic(name):
		return stat, true
	case name == "IQM":
		stat.kind = "TM"
		stat.rng = metricstat.Range{
			Lo: metricstat.Bound{Set: true, Percent: true, Value: 25},
			Hi: metricstat.Bound{Set: true, Percent: true, Value: 75},
		}
		return stat, true
	}
	if m := cwPercentileStat.FindStringSubmatch(name); m != nil {
		pct, _ := strconv.ParseFloat(m[1], 64)
		stat.kind, stat.pct = "p", pct
		return stat, pct <= 100
	}
	if m := cwShortTrimStat.FindStringSubmatch(name); m != nil {
		pct, _ := strconv.ParseFloat(m[2], 64)
		stat.kind = map[string]string{"tm": "TM", "wm": "WM", "tc": "TC", "ts": "TS"}[m[1]]
		stat.rng.Hi = metricstat.Bound{Set: true, Percent: true, Value: pct}
		return stat, pct <= 100
	}
	m := cwRangeStat.FindStringSubmatch(name)
	if m == nil {
		return cwStatistic{}, false
	}
	stat.kind = m[1]
	lo, okLo := cwParseStatBound(m[2])
	hi, okHi := cwParseStatBound(m[3])
	if !okLo || !okHi || (!lo.Set && !hi.Set) {
		return cwStatistic{}, false
	}
	if lo.Set && hi.Set && (lo.Percent != hi.Percent || lo.Value > hi.Value) {
		return cwStatistic{}, false
	}
	if stat.kind == "PR" && (lo.Percent || hi.Percent) {
		return cwStatistic{}, false
	}
	stat.rng = metricstat.Range{Lo: lo, Hi: hi}
	return stat, true
}

func cwParseStatBound(s string) (metricstat.Bound, bool) {
	if s == "" {
		return metricstat.Bound{}, true
	}
	m := cwStatBound.FindStringSubmatch(s)
	if m == nil {
		return metricstat.Bound{}, false
	}
	v, _ := strconv.ParseFloat(m[1], 64)
	percent := m[2] == "%"
	if percent && (v < 0 || v > 100) {
		return metricstat.Bound{}, false
	}
	return metricstat.Bound{Set: true, Percent: percent, Value: v}, true
}

// of computes the statistic over a period. An extended statistic needs the
// raw values, so it has no value when a statistic set hides them or a value
// is negative.
func (s cwStatistic) of(p *metricstat.Period) (float64, bool) {
	if p == nil || p.Empty() {
		return 0, false
	}
	switch s.kind {
	case "SampleCount":
		return p.Count(), true
	case "Sum":
		return p.Sum(), true
	case "Average":
		return p.Mean(), true
	case "Minimum":
		return p.Min(), true
	case "Maximum":
		return p.Max(), true
	}
	sorted, ok := p.Raw()
	if !ok || sorted[0].Value < 0 {
		return 0, false
	}
	switch s.kind {
	case "p":
		return metricstat.Percentile(sorted, s.pct), true
	case "WM":
		return metricstat.Winsorized(sorted, s.rng), true
	case "PR":
		return metricstat.PercentileRank(sorted, s.rng.Lo, s.rng.Hi), true
	}
	count, sum := metricstat.Trimmed(sorted, s.rng)
	switch s.kind {
	case "TC":
		return count, true
	case "TS":
		return sum, true
	case "TM":
		if count == 0 {
			return 0, false
		}
		return sum / count, true
	}
	return 0, false
}

// cwAddDatum adds a stored datapoint to the period it falls in.
func cwAddDatum(p *metricstat.Period, d CWMetricDatum) {
	if d.StatisticValues != nil {
		p.AddSet(*d.StatisticValues)
		return
	}
	p.Add(d.Value, d.weight())
}

// cwStoredStamp answers when CloudWatch holds a datapoint stamped ts at now,
// as cloudwatch-api-getmetricdata.md.gz describes its aggregation for
// long-term storage: at its second for three hours, its minute for 15 days,
// its five minutes for 63 days and its hour for 455 days, and then not at all.
func cwStoredStamp(ts int64, now time.Time) (int64, bool) {
	age := now.Unix() - ts
	switch {
	case age > 455*86400:
		return 0, false
	case age > 63*86400:
		return ts / 3600 * 3600, true
	case age > 15*86400:
		return ts / 300 * 300, true
	case age > 3*3600:
		return ts / 60 * 60, true
	}
	return ts, true
}

// cwPeriodOf answers the start of the period that holds ts: periods run from
// the query's start, as GetMetricData's examples return timestamps StartTime,
// StartTime+Period and onward.
func cwPeriodOf(ts, start, period int64) int64 {
	return start + (ts-start)/period*period
}

// cwPeriods groups a metric's datapoints in [start, end) into periods keyed by
// their start, in seconds since the epoch, as CloudWatch stores them at now.
func cwPeriods(data []CWMetricDatum, start, end, period int64, now time.Time) map[int64]*metricstat.Period {
	out := map[int64]*metricstat.Period{}
	for _, d := range data {
		ts, ok := cwStoredStamp(int64(d.Timestamp), now)
		if !ok || ts < start || ts >= end {
			continue
		}
		b := cwPeriodOf(ts, start, period)
		if out[b] == nil {
			out[b] = &metricstat.Period{}
		}
		cwAddDatum(out[b], d)
	}
	return out
}

// cwRoundQueryStart rounds a query's start down as CloudWatch does, by its
// age when the request arrives: to the minute under 15 days, to five minutes
// under 63 days and to the hour beyond; a period under a minute rounds to a
// multiple of the period instead.
func cwRoundQueryStart(start time.Time, period int64, now time.Time) time.Time {
	age := now.Sub(start)
	switch {
	case period > 0 && period < 60:
		return start.Truncate(time.Duration(period) * time.Second)
	case age < 15*24*time.Hour:
		return start.Truncate(time.Minute)
	case age < 63*24*time.Hour:
		return start.Truncate(5 * time.Minute)
	default:
		return start.Truncate(time.Hour)
	}
}

// cwRoundingPeriod answers the period a GetMetricData request's start rounds
// by: its shortest metric period, when that is under a minute.
func cwRoundingPeriod(queries []CWMetricDataQuery) int64 {
	period := int64(60)
	for _, q := range queries {
		if q.MetricStat != nil && q.MetricStat.Period > 0 && int64(q.MetricStat.Period) < period {
			period = int64(q.MetricStat.Period)
		}
	}
	return period
}

// cwPeriodReachesStart reports whether a period returns data from a start of
// that age: beyond three hours it must be a multiple of a minute, beyond 15
// days of five minutes, beyond 63 days of an hour.
func cwPeriodReachesStart(period int64, start, now time.Time) bool {
	age := now.Sub(start)
	switch {
	case age > 63*24*time.Hour:
		return period%3600 == 0
	case age > 15*24*time.Hour:
		return period%300 == 0
	case age > 3*time.Hour:
		return period%60 == 0
	}
	return true
}

// cwDatapointValueLimit is 2^360, the magnitude MetricDatum's documentation
// bounds a value by.
var cwDatapointValueLimit = math.Ldexp(1, 360)

func cwValidDatapointValue(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && math.Abs(v) <= cwDatapointValueLimit
}

// cwMetricInput is one MetricDatum as any protocol decodes it.
type cwMetricInput struct {
	MetricName      string
	Dimensions      []CWDimension
	Timestamp       time.Time
	Unit            string
	Value           *float64
	StatisticValues *cwStatisticSetInput
	Values          []float64
	Counts          []float64
	// StorageResolution is 1 for a high-resolution datum and 60, the default,
	// for one CloudWatch stores at one-minute resolution.
	StorageResolution *int64
}

type cwStatisticSetInput struct {
	SampleCount *float64 `json:"SampleCount" cbor:"SampleCount"`
	Sum         *float64 `json:"Sum" cbor:"Sum"`
	Minimum     *float64 `json:"Minimum" cbor:"Minimum"`
	Maximum     *float64 `json:"Maximum" cbor:"Maximum"`
}

const (
	cwMaxMetricsPerPut  = 1000
	cwMaxValuesPerDatum = 150
)

// cwPutError is a PutMetricData refusal in the protocol-neutral form each
// protocol writes its own way.
type cwPutError struct {
	Code, Message string
}

// cwIngestMetricData validates every datum before storing any, because a
// validation error in the metric data fails the whole request.
// PutMetricData takes "time stamps that are as much as two weeks before the
// current date, and as much as 2 hours after" (cloudwatch.smithy.json.gz).
const (
	cwPutMetricMaxAge  = 14 * 24 * time.Hour
	cwPutMetricMaxLead = 2 * time.Hour
)

func cwIngestMetricData(namespace string, items []cwMetricInput) *cwPutError {
	if namespace == "" {
		return &cwPutError{"MissingParameter", "The parameter Namespace is required."}
	}
	if len(items) > cwMaxMetricsPerPut {
		return &cwPutError{"InvalidParameterValue", fmt.Sprintf("The collection MetricData must not have a size greater than %d.", cwMaxMetricsPerPut)}
	}
	var data []CWMetricDatum
	now := time.Now().UTC()
	for i, it := range items {
		field := fmt.Sprintf("MetricData.member.%d", i+1)
		if it.MetricName == "" {
			return &cwPutError{"MissingParameter", fmt.Sprintf("The parameter %s.MetricName is required.", field)}
		}
		ts := it.Timestamp
		if ts.IsZero() {
			ts = now
		}
		switch {
		case ts.Before(now.Add(-cwPutMetricMaxAge)):
			return &cwPutError{"InvalidParameterValue", fmt.Sprintf("The parameter %s.Timestamp must specify a time no more than two weeks in the past.", field)}
		case ts.After(now.Add(cwPutMetricMaxLead)):
			return &cwPutError{"InvalidParameterValue", fmt.Sprintf("The parameter %s.Timestamp must specify a time no more than two hours in the future.", field)}
		}
		switch {
		case it.StorageResolution == nil || *it.StorageResolution == 60:
			ts = ts.Truncate(time.Minute)
		case *it.StorageResolution != 1:
			return &cwPutError{"InvalidParameterValue", fmt.Sprintf("The value %d for parameter %s.StorageResolution is not valid. Valid values are 1 and 60.", *it.StorageResolution, field)}
		}
		base := CWMetricDatum{Namespace: namespace, MetricName: it.MetricName, Dimensions: it.Dimensions,
			Timestamp: float64(ts.Unix()), Unit: it.Unit}
		given := 0
		for _, set := range []bool{it.Value != nil, it.StatisticValues != nil, len(it.Values) > 0} {
			if set {
				given++
			}
		}
		if given > 1 {
			return &cwPutError{"InvalidParameterCombination", fmt.Sprintf("The parameters %[1]s.Value, %[1]s.StatisticValues and %[1]s.Values are mutually exclusive and you have specified more than one.", field)}
		}
		switch {
		case it.StatisticValues != nil:
			s := it.StatisticValues
			for _, member := range []struct {
				name string
				v    *float64
			}{{"SampleCount", s.SampleCount}, {"Sum", s.Sum}, {"Minimum", s.Minimum}, {"Maximum", s.Maximum}} {
				name, v := member.name, member.v
				if v == nil {
					return &cwPutError{"MissingParameter", fmt.Sprintf("The parameter %s.StatisticValues.%s is required.", field, name)}
				}
				if !cwValidDatapointValue(*v) {
					return &cwPutError{"InvalidParameterValue", fmt.Sprintf("The value %v for parameter %s.StatisticValues.%s is not supported.", *v, field, name)}
				}
			}
			d := base
			d.StatisticValues = &metricstat.Set{Count: *s.SampleCount, Sum: *s.Sum, Min: *s.Minimum, Max: *s.Maximum}
			data = append(data, d)
		case len(it.Values) > 0:
			if len(it.Values) > cwMaxValuesPerDatum {
				return &cwPutError{"InvalidParameterValue", fmt.Sprintf("The collection %s.Values must not have a size greater than %d.", field, cwMaxValuesPerDatum)}
			}
			if len(it.Counts) > 0 && len(it.Counts) != len(it.Values) {
				return &cwPutError{"InvalidParameterValue", fmt.Sprintf("The parameters %[1]s.Values and %[1]s.Counts must be of the same size.", field)}
			}
			for j, v := range it.Values {
				if !cwValidDatapointValue(v) {
					return &cwPutError{"InvalidParameterValue", fmt.Sprintf("The value %v for parameter %s.Values.member.%d is not supported.", v, field, j+1)}
				}
				d := base
				d.Value, d.Weight = v, 1
				if len(it.Counts) > 0 {
					d.Weight = it.Counts[j]
				}
				if d.Weight <= 0 {
					continue
				}
				data = append(data, d)
			}
		default:
			d := base
			if it.Value != nil {
				if !cwValidDatapointValue(*it.Value) {
					return &cwPutError{"InvalidParameterValue", fmt.Sprintf("The value %v for parameter %s.Value is not supported.", *it.Value, field)}
				}
				d.Value = *it.Value
			}
			data = append(data, d)
		}
	}
	for _, d := range data {
		cwStoreDatum(d)
	}
	return nil
}

type cwStatsRequest struct {
	Namespace, MetricName string
	Dimensions            []CWDimension
	// Start and End bound the datapoints in seconds; zero leaves an end open.
	Start, End float64
	Period     int64
	Statistics []string
	Extended   []string
	Unit       string
}

type cwNamedValue struct {
	Name  string
	Value float64
}

type cwStatsDatapoint struct {
	Timestamp int64
	Unit      string
	Basic     []cwNamedValue
	Extended  []cwNamedValue
}

// cwMetricStatistics answers GetMetricStatistics: the basic statistics a
// request names, or the percentiles its ExtendedStatistics names, per period.
func cwMetricStatistics(req cwStatsRequest) ([]cwStatsDatapoint, *cwPutError) {
	switch {
	case len(req.Statistics) > 0 && len(req.Extended) > 0:
		return nil, &cwPutError{"InvalidParameterCombination", "Statistics and ExtendedStatistics are mutually exclusive; specify one or the other."}
	case len(req.Statistics) == 0 && len(req.Extended) == 0:
		return nil, &cwPutError{"MissingParameter", "Either Statistics or ExtendedStatistics must be specified."}
	}
	var basic, extended []cwStatistic
	for _, name := range req.Statistics {
		if !cwIsBasicStatistic(name) {
			return nil, &cwPutError{"InvalidParameterValue", fmt.Sprintf("The parameter Statistics contains the value %s, which is not a statistic.", name)}
		}
		basic = append(basic, cwStatistic{name: name, kind: name})
	}
	for _, name := range req.Extended {
		stat, ok := cwParseStatistic(name)
		if !ok || stat.kind != "p" {
			return nil, &cwPutError{"InvalidParameterValue", fmt.Sprintf("The parameter ExtendedStatistics contains the value %s, which is not a percentile between p0.0 and p100.", name)}
		}
		extended = append(extended, stat)
	}
	period := req.Period
	if period <= 0 {
		period = 60
	}
	end := int64(math.MaxInt64)
	if req.End != 0 {
		end = int64(req.End)
	}
	now := time.Now()
	start := cwRoundQueryStart(time.Unix(int64(req.Start), 0), period, now)
	if !cwPeriodReachesStart(period, start, now) {
		return []cwStatsDatapoint{}, nil
	}
	data, _ := cwMetrics.Get(metricsKey(req.Namespace, req.MetricName, req.Dimensions))
	units := map[int64]string{}
	var kept []CWMetricDatum
	for _, d := range data {
		unit := d.Unit
		if unit == "" {
			unit = "None"
		}
		if req.Unit != "" && unit != req.Unit {
			continue
		}
		kept = append(kept, d)
		if ts, ok := cwStoredStamp(int64(d.Timestamp), now); ok {
			units[cwPeriodOf(ts, start.Unix(), period)] = unit
		}
	}
	periods := cwPeriods(kept, start.Unix(), end, period, now)
	keys := make([]int64, 0, len(periods))
	for k := range periods {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	out := make([]cwStatsDatapoint, 0, len(keys))
	for _, k := range keys {
		dp := cwStatsDatapoint{Timestamp: k, Unit: units[k]}
		for _, s := range basic {
			if v, ok := s.of(periods[k]); ok {
				dp.Basic = append(dp.Basic, cwNamedValue{s.name, v})
			}
		}
		for _, s := range extended {
			if v, ok := s.of(periods[k]); ok {
				dp.Extended = append(dp.Extended, cwNamedValue{s.name, v})
			}
		}
		if len(dp.Basic)+len(dp.Extended) > 0 {
			out = append(out, dp)
		}
	}
	return out, nil
}
