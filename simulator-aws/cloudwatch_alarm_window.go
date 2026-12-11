package main

import (
	"fmt"
	"time"
)

// cwSlot is one period of an alarm's evaluation range: missing, or a datapoint
// that breaches or does not.
type cwSlot struct {
	present  bool
	breaches bool
}

// cwEvaluationRange is how many periods an alarm reads: alarms-and-missing-data
// has CloudWatch retrieve more datapoints than Evaluation Periods, five for
// three, so a few missing ones can be made up from farther back.
func cwEvaluationRange(evaluationPeriods int) int {
	return evaluationPeriods + 2
}

// cwEvaluateSlots decides an alarm's state from its evaluation range, newest
// slot first, as alarms-and-missing-data describes: the N most recent real
// datapoints when there are N; otherwise every real datapoint plus as few
// filled-in ones as TreatMissingData needs. current is the alarm's state, which
// ignore keeps.
func cwEvaluateSlots(slots []cwSlot, n, m int, treat, current string) (state string, breaching int, decided bool) {
	var real []bool
	for _, s := range slots {
		if s.present {
			real = append(real, s.breaches)
		}
	}
	if len(real) >= n {
		for _, b := range real[:n] {
			if b {
				breaching++
			}
		}
		if breaching >= m {
			return "ALARM", breaching, true
		}
		return "OK", breaching, true
	}
	for _, b := range real {
		if b {
			breaching++
		}
	}
	fill := n - len(real)
	switch treat {
	case "breaching":
		if breaching+fill >= m {
			return "ALARM", breaching + fill, true
		}
		return "OK", breaching, true
	case "notBreaching":
		if breaching >= m {
			return "ALARM", breaching, true
		}
		return "OK", breaching, true
	}
	// missing (the default) and ignore.
	if len(real) == 0 {
		if treat == "ignore" {
			return current, 0, false
		}
		return "INSUFFICIENT_DATA", 0, true
	}
	if breaching >= m {
		return "ALARM", breaching, true
	}
	if cwPrematureAlarm(slots, n, m) {
		if treat == "ignore" {
			return current, breaching, false
		}
		return "ALARM", breaching, true
	}
	return "OK", breaching, true
}

// cwPrematureAlarm reports the case alarms-and-missing-data names: no real
// datapoint in the range is below the threshold, and among the N most recent
// periods the oldest breaching one is at least M periods old.
func cwPrematureAlarm(slots []cwSlot, n, m int) bool {
	for _, s := range slots {
		if s.present && !s.breaches {
			return false
		}
	}
	oldest := -1
	for i, s := range slots[:min(n, len(slots))] {
		if s.present {
			oldest = i
		}
	}
	return oldest >= 0 && oldest+1 >= m
}

// cwLatestEvaluation answers when an alarm of the given period last
// evaluated at or before at: cloudwatch-alarm-evaluation evaluates an alarm
// of a minute or longer at the end of every minute, on the data up to that
// minute's end, and one of 10, 20 or 30 seconds every 10 seconds.
func cwLatestEvaluation(at time.Time, period int64) int64 {
	cadence := int64(60)
	if period < 60 {
		cadence = 10
	}
	return at.Unix() / cadence * cadence
}

// cwAlarmSlots reads an alarm's evaluation range from the periods starting at
// starts, newest first. value answers a period's datapoint and whether it
// breaches, or ok false when the period has none.
func cwAlarmSlots(starts []int64, value func(start int64) (breaches, ok bool)) []cwSlot {
	slots := make([]cwSlot, len(starts))
	for i, start := range starts {
		breaches, ok := value(start)
		slots[i] = cwSlot{present: ok, breaches: breaches}
	}
	return slots
}

// cwAlarmWindow answers the starts and ends of an alarm's evaluation range,
// newest first: the completed periods aligned to its time zone under a wall
// clock window, otherwise periods that end at the alarm's latest evaluation.
func cwAlarmWindow(a CWAlarm, at time.Time, period int64, count int) (starts, ends []int64) {
	if loc, ok := a.wallClock(); ok {
		return cwWallClockSlots(at, loc, period, count)
	}
	end := cwLatestEvaluation(at, period)
	for i := range count {
		starts, ends = append(starts, end-int64(i+1)*period), append(ends, end-int64(i)*period)
	}
	return starts, ends
}

// cwAlarmDecision answers the state cwEvaluateSlots reaches, with CloudWatch's
// reason for it; what names the threshold the datapoints cross.
func cwAlarmDecision(a CWAlarm, slots []cwSlot, what string) (state, reason string) {
	n := int(max(a.EvaluationPeriods, 1))
	m := n
	if a.DatapointsToAlarm > 0 {
		m = int(a.DatapointsToAlarm)
	}
	current := a.StateValue
	if current == "" {
		current = "INSUFFICIENT_DATA"
	}
	state, breaching, decided := cwEvaluateSlots(slots, n, m, a.TreatMissingData, current)
	if !decided {
		return current, a.StateReason
	}
	present := 0
	for _, s := range slots {
		if s.present {
			present++
		}
	}
	switch {
	case state == "INSUFFICIENT_DATA":
		return state, "Insufficient Data: no datapoints were received"
	case present == 0 && state == "ALARM":
		return state, "Threshold crossed: missing data treated as breaching"
	case present == 0:
		return state, "Threshold not crossed: missing data treated as not breaching"
	case state == "ALARM":
		return state, fmt.Sprintf("Threshold Crossed: %d out of the last %d datapoints were %s %s", breaching, n, a.ComparisonOperator, what)
	}
	return state, fmt.Sprintf("Threshold not crossed: %d out of the last %d datapoints were %s %s", breaching, n, a.ComparisonOperator, what)
}
