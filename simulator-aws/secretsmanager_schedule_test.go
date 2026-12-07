package main

import (
	"testing"
	"time"
)

func TestSMRotationWindows(t *testing.T) {
	at := func(day, hour int) time.Time { return time.Date(2026, 3, day, hour, 0, 0, 0, time.UTC) }
	from := time.Date(2026, 3, 2, 9, 30, 0, 0, time.UTC)
	for _, c := range []struct {
		rules      SMRotationRules
		start, end time.Time
	}{
		{SMRotationRules{ScheduleExpression: "rate(10 days)"}, at(12, 0), at(13, 0)},
		{SMRotationRules{ScheduleExpression: "rate(4 hours)"}, at(2, 12), at(2, 13)},
		{SMRotationRules{ScheduleExpression: "rate(4 hours)", Duration: "3h"}, at(2, 12), at(2, 15)},
		{SMRotationRules{ScheduleExpression: "cron(0 10 * * ? *)"}, at(2, 10), at(3, 0)},
		{SMRotationRules{ScheduleExpression: "cron(0 8/8 * * ? *)"}, at(2, 16), at(2, 17)},
		{SMRotationRules{ScheduleExpression: "cron(0 16 1,15 * ? *)", Duration: "2h"}, at(15, 16), at(15, 18)},
		{SMRotationRules{ScheduleExpression: "cron(0 18 ? * SAT *)"}, at(7, 18), at(8, 0)},
	} {
		schedule, refusal := smParseRotationRules(c.rules)
		if schedule == nil {
			t.Fatalf("%+v refused: %s", c.rules, refusal)
		}
		start, end, ok := schedule.next(from)
		if !ok || !start.Equal(c.start) || !end.Equal(c.end) {
			t.Errorf("%+v: window %v to %v, want %v to %v", c.rules, start, end, c.start, c.end)
		}
	}
}

func TestSMRotationRulesRefusals(t *testing.T) {
	for _, rules := range []SMRotationRules{
		{AutomaticallyAfterDays: 30, ScheduleExpression: "rate(10 days)"},
		{AutomaticallyAfterDays: 1001},
		{ScheduleExpression: "rate(3 hours)"},
		{ScheduleExpression: "rate(1000 days)"},
		{ScheduleExpression: "rate(1 week)"},
		{ScheduleExpression: "cron(30 10 * * ? *)"},
		{ScheduleExpression: "cron(0 10 * * ? 2027)"},
		{ScheduleExpression: "cron(0 */2 * * ? *)"},
		{ScheduleExpression: "cron(0 22 * * ? *)", Duration: "3h"},
		{ScheduleExpression: "rate(4 hours)", Duration: "5h"},
		{ScheduleExpression: "rate(1 day)", Duration: "0h"},
		{ScheduleExpression: "rate(1 day)", Duration: "2d"},
	} {
		if schedule, refusal := smParseRotationRules(rules); schedule != nil || refusal == "" {
			t.Errorf("%+v was admitted", rules)
		}
	}
	if schedule, refusal := smParseRotationRules(SMRotationRules{AutomaticallyAfterDays: 30}); schedule != nil || refusal != "" {
		t.Errorf("AutomaticallyAfterDays alone: %v, %q", schedule, refusal)
	}
}
