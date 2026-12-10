package main

import "fmt"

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

// cwAlarmSlots reads an alarm's evaluation range, newest period first: the
// period starting at aligned, then each earlier one. value answers a period's
// datapoint and whether it breaches, or ok false when the period has none.
func cwAlarmSlots(n int, aligned, period int64, value func(start int64) (breaches, ok bool)) []cwSlot {
	slots := make([]cwSlot, cwEvaluationRange(n))
	for i := range slots {
		breaches, ok := value(aligned - int64(i)*period)
		slots[i] = cwSlot{present: ok, breaches: breaches}
	}
	return slots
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
