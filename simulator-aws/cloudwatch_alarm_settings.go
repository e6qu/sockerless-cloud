package main

import (
	"fmt"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim/metricstat"
)

type cwEvaluationWindow struct {
	SlidingWindow   *struct{}          `json:"SlidingWindow,omitempty" cbor:"SlidingWindow,omitempty"`
	WallClockWindow *cwWallClockWindow `json:"WallClockWindow,omitempty" cbor:"WallClockWindow,omitempty"`
}

type cwWallClockWindow struct {
	Timezone string `json:"Timezone,omitempty" cbor:"Timezone,omitempty"`
}

type cwWarmUpConfiguration struct {
	WarmUpPeriodDurationInMinutes            *int32 `json:"WarmUpPeriodDurationInMinutes,omitempty" cbor:"WarmUpPeriodDurationInMinutes,omitempty"`
	OnlyStartEvaluatingAfterWarmUpPeriodEnds *bool  `json:"OnlyStartEvaluatingAfterWarmUpPeriodEnds,omitempty" cbor:"OnlyStartEvaluatingAfterWarmUpPeriodEnds,omitempty"`
}

// cwAlarmOutcome is one evaluation of a metric alarm: its state and reason,
// the evaluation state DescribeAlarms reports, and whether a warm-up the alarm
// was in has ended.
type cwAlarmOutcome struct {
	state, reason   string
	evaluationState string
	warmUpOver      bool
}

// The periods the vendored cloudwatch-alarm-evaluation-window page lists.
var cwWallClockPeriods = map[int32]bool{60: true, 300: true, 3600: true, 86400: true, 604800: true}

var cwFixedOffsetZone = regexp.MustCompile(`^(?:UTC|GMT)?([+-])(\d{2}):(\d{2})$`)

// cwWallClockLocation reads a WallClockWindow Timezone in the three forms the
// evaluation window page accepts: an IANA name, a fixed offset, or an offset
// behind UTC or GMT. The offset must be a multiple of five minutes.
func cwWallClockLocation(tz string, at time.Time) (*time.Location, bool) {
	switch tz {
	case "", "Z":
		return time.UTC, true
	}
	var loc *time.Location
	if m := cwFixedOffsetZone.FindStringSubmatch(tz); m != nil {
		h, _ := strconv.Atoi(m[2])
		mins, _ := strconv.Atoi(m[3])
		if h > 14 || mins > 59 {
			return nil, false
		}
		offset := h*3600 + mins*60
		if m[1] == "-" {
			offset = -offset
		}
		loc = time.FixedZone(tz, offset)
	} else {
		l, err := time.LoadLocation(tz)
		if err != nil {
			return nil, false
		}
		loc = l
	}
	if _, offset := at.In(loc).Zone(); offset%300 != 0 {
		return nil, false
	}
	return loc, true
}

// cwValidateEvaluationSettings checks the members the evaluation window and
// warm-up pages and the model bound. periods are the alarm's metric periods:
// its Period, or each MetricStat's in Metrics.
func cwValidateEvaluationSettings(lowSample string, window *cwEvaluationWindow, warmUp *cwWarmUpConfiguration, periods []int32) (code, msg string, ok bool) {
	switch lowSample {
	case "", "evaluate", "ignore":
	default:
		return "InvalidParameterValue", fmt.Sprintf("The parameter EvaluateLowSampleCountPercentile contains the value %s, which is neither evaluate nor ignore.", lowSample), false
	}
	if window != nil {
		if (window.SlidingWindow == nil) == (window.WallClockWindow == nil) {
			return "InvalidParameterValue", "The parameter EvaluationWindow must set exactly one of SlidingWindow and WallClockWindow.", false
		}
		if w := window.WallClockWindow; w != nil {
			for _, p := range periods {
				if !cwWallClockPeriods[p] {
					return "InvalidParameterValue", fmt.Sprintf("A wall clock evaluation window does not support a period of %d seconds; the supported periods are 60, 300, 3600, 86400 and 604800 seconds.", p), false
				}
			}
			if _, ok := cwWallClockLocation(w.Timezone, time.Now()); !ok {
				return "InvalidParameterValue", fmt.Sprintf("The time zone %s is neither an IANA time zone nor a UTC offset that is a multiple of 5 minutes.", w.Timezone), false
			}
		}
	}
	if warmUp != nil {
		d := warmUp.WarmUpPeriodDurationInMinutes
		if d == nil {
			return "MissingParameter", "The parameter WarmUpConfiguration.WarmUpPeriodDurationInMinutes is required.", false
		}
		if *d < 1 || *d > 2880 {
			return "InvalidParameterValue", fmt.Sprintf("The parameter WarmUpConfiguration.WarmUpPeriodDurationInMinutes must be between 1 and 2880, not %d.", *d), false
		}
	}
	return "", "", true
}

// cwAlarmMetricPeriods are the periods a wall clock window must support.
func cwAlarmMetricPeriods(period int32, metrics []CWMetricDataQuery) []int32 {
	if len(metrics) == 0 {
		return []int32{period}
	}
	var out []int32
	for _, q := range metrics {
		if q.MetricStat != nil {
			out = append(out, q.MetricStat.Period)
		}
	}
	return out
}

func (a CWAlarm) wallClock() (*time.Location, bool) {
	if a.EvaluationWindow == nil || a.EvaluationWindow.WallClockWindow == nil {
		return nil, false
	}
	return cwWallClockLocation(a.EvaluationWindow.WallClockWindow.Timezone, time.Now())
}

// cwWallClockBoundary is the start of the period of the given length that
// holds at in loc: the top of the minute, five minutes or hour, local
// midnight, or Monday at 00:00, the start of the ISO 8601 week.
func cwWallClockBoundary(at time.Time, loc *time.Location, period int64) time.Time {
	local := at.In(loc)
	switch period {
	case 86400:
		return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)
	case 604800:
		midnight := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)
		return midnight.AddDate(0, 0, -((int(midnight.Weekday()) + 6) % 7))
	}
	_, offset := local.Zone()
	shifted := at.Unix() + int64(offset)
	return time.Unix(shifted-((shifted%period)+period)%period-int64(offset), 0).In(loc)
}

// cwWallClockSlots are the starts and ends of the count most recently
// completed wall clock periods, newest first.
func cwWallClockSlots(at time.Time, loc *time.Location, period int64, count int) (starts, ends []int64) {
	end := cwWallClockBoundary(at, loc, period)
	for range count {
		var start time.Time
		switch period {
		case 86400:
			start = end.AddDate(0, 0, -1)
		case 604800:
			start = end.AddDate(0, 0, -7)
		default:
			start = end.Add(-time.Duration(period) * time.Second)
		}
		starts = append(starts, start.Unix())
		ends = append(ends, end.Unix())
		end = start
	}
	return starts, ends
}

// cwSlotPeriods gathers each datapoint into the slot whose [start, end) holds
// its timestamp; a slot without one stays nil.
func cwSlotPeriods(data []CWMetricDatum, starts, ends []int64, now time.Time) (periods []*metricstat.Period, earliest int64, any bool) {
	periods = make([]*metricstat.Period, len(starts))
	for _, d := range data {
		ts, ok := cwStoredStamp(int64(d.Timestamp), now)
		if !ok || ts > now.Unix() {
			continue
		}
		if !any || ts < earliest {
			earliest, any = ts, true
		}
		for i := range starts {
			if ts >= starts[i] && ts < ends[i] {
				if periods[i] == nil {
					periods[i] = &metricstat.Period{}
				}
				cwAddDatum(periods[i], d)
				break
			}
		}
	}
	return periods, earliest, any
}

// cwLowSampleCount reports whether a percentile alarm that ignores low sample
// counts holds too few samples to evaluate: fewer than 10/(1-p) for p from
// 0.5 up to 1, or 10/p below 0.5, as the vendored
// cloudwatch-percentiles-with-low-samples page sets.
func cwLowSampleCount(a CWAlarm, samples float64) bool {
	if a.EvaluateLowSampleCountPercentile != "ignore" {
		return false
	}
	stat := cwAlarmStatistic(a)
	if stat.kind != "p" {
		return false
	}
	p := stat.pct / 100
	var needed float64
	switch {
	case p >= 0.5 && p < 1:
		needed = 10 / (1 - p)
	case p > 0 && p < 0.5:
		needed = 10 / p
	default:
		return false
	}
	// Round off the binary error in 1-p: p90 needs 100 samples, not 100.00000000000001.
	return samples < math.Round(needed*1e6)/1e6
}

// cwWarmingUp reports whether an alarm is still in the warm-up the vendored
// cloudwatch-alarm-warm-up page describes: until the duration from creation
// passes or, unless the alarm waits the whole duration, until its evaluation
// window fills.
func cwWarmingUp(a CWAlarm, at time.Time, windowFull bool) bool {
	return cwInWarmUp(a.WarmUpConfiguration, a.WarmUpEnded, a.CreatedTimestamp, at, windowFull)
}

// cwInWarmUp is cwWarmingUp for any alarm with a warm-up: metric and log
// alarms take one alike.
func cwInWarmUp(w *cwWarmUpConfiguration, ended bool, created int64, at time.Time, windowFull bool) bool {
	if w == nil || ended || w.WarmUpPeriodDurationInMinutes == nil {
		return false
	}
	ends := time.Unix(created, 0).Add(time.Duration(*w.WarmUpPeriodDurationInMinutes) * time.Minute)
	if !at.Before(ends) {
		return false
	}
	if w.OnlyStartEvaluatingAfterWarmUpPeriodEnds != nil && *w.OnlyStartEvaluatingAfterWarmUpPeriodEnds {
		return true
	}
	return !windowFull
}

// cwWarmUpOutcome holds an alarm in INSUFFICIENT_DATA while it warms up.
func cwWarmUpOutcome() cwAlarmOutcome {
	return cwAlarmOutcome{state: "INSUFFICIENT_DATA", reason: "Alarm is in its warm-up period", evaluationState: "IN_WARM_UP"}
}

// cwEvaluationSettingsXML renders a metric alarm's evaluation settings and
// evaluation state for the query protocol's DescribeAlarms.
func cwEvaluationSettingsXML(a CWAlarm, evaluationState string) string {
	var b strings.Builder
	if a.EvaluateLowSampleCountPercentile != "" {
		fmt.Fprintf(&b, "<EvaluateLowSampleCountPercentile>%s</EvaluateLowSampleCountPercentile>", xmlEscape(a.EvaluateLowSampleCountPercentile))
	}
	if w := a.EvaluationWindow; w != nil {
		b.WriteString("<EvaluationWindow>")
		if w.SlidingWindow != nil {
			b.WriteString("<SlidingWindow/>")
		}
		if c := w.WallClockWindow; c != nil {
			b.WriteString("<WallClockWindow>")
			if c.Timezone != "" {
				fmt.Fprintf(&b, "<Timezone>%s</Timezone>", xmlEscape(c.Timezone))
			}
			b.WriteString("</WallClockWindow>")
		}
		b.WriteString("</EvaluationWindow>")
	}
	b.WriteString(cwWarmUpXML(a.WarmUpConfiguration))
	if evaluationState != "" {
		fmt.Fprintf(&b, "<EvaluationState>%s</EvaluationState>", evaluationState)
	}
	return b.String()
}

func cwWarmUpXML(c *cwWarmUpConfiguration) string {
	if c == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString("<WarmUpConfiguration>")
	if c.WarmUpPeriodDurationInMinutes != nil {
		fmt.Fprintf(&b, "<WarmUpPeriodDurationInMinutes>%d</WarmUpPeriodDurationInMinutes>", *c.WarmUpPeriodDurationInMinutes)
	}
	if c.OnlyStartEvaluatingAfterWarmUpPeriodEnds != nil {
		fmt.Fprintf(&b, "<OnlyStartEvaluatingAfterWarmUpPeriodEnds>%t</OnlyStartEvaluatingAfterWarmUpPeriodEnds>", *c.OnlyStartEvaluatingAfterWarmUpPeriodEnds)
	}
	b.WriteString("</WarmUpConfiguration>")
	return b.String()
}

// cwQueryEvaluationSettings reads the evaluation settings of a query-protocol
// PutMetricAlarm.
func cwQueryEvaluationSettings(r *http.Request) (*cwEvaluationWindow, *cwWarmUpConfiguration, string) {
	var window *cwEvaluationWindow
	_, sliding := r.Form["EvaluationWindow.SlidingWindow"]
	tz, wallTZ := r.Form["EvaluationWindow.WallClockWindow.Timezone"]
	_, wall := r.Form["EvaluationWindow.WallClockWindow"]
	if sliding || wall || wallTZ {
		window = &cwEvaluationWindow{}
		if sliding {
			window.SlidingWindow = &struct{}{}
		}
		if wall || wallTZ {
			window.WallClockWindow = &cwWallClockWindow{}
			if wallTZ {
				window.WallClockWindow.Timezone = tz[0]
			}
		}
	}
	var warmUp *cwWarmUpConfiguration
	duration, hasDuration := r.Form["WarmUpConfiguration.WarmUpPeriodDurationInMinutes"]
	only, hasOnly := r.Form["WarmUpConfiguration.OnlyStartEvaluatingAfterWarmUpPeriodEnds"]
	if hasDuration || hasOnly {
		warmUp = &cwWarmUpConfiguration{}
		if hasDuration {
			n, err := strconv.ParseInt(duration[0], 10, 32)
			if err != nil {
				return nil, nil, "The parameter WarmUpConfiguration.WarmUpPeriodDurationInMinutes must be an integer."
			}
			d := int32(n)
			warmUp.WarmUpPeriodDurationInMinutes = &d
		}
		if hasOnly {
			v := only[0] == "true"
			warmUp.OnlyStartEvaluatingAfterWarmUpPeriodEnds = &v
		}
	}
	return window, warmUp, ""
}
