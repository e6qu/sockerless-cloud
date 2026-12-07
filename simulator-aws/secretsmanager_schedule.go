package main

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim/cron"
)

// Secrets Manager rotates a secret during a rotation window that a cron() or
// rate() expression opens, in UTC, and that Duration bounds
// (secretsmanager-rotation-schedule.md.gz). A window always starts on the
// hour; one in hours closes after an hour by default and one in days at the
// end of the UTC day; no window reaches into the next window or the next UTC
// day. The simulator rotates when the window opens, which is "any time during
// the window".

const (
	smMinRotationInterval = 4 * time.Hour
	smMaxRotationDays     = 999
)

var (
	smRateExpression = regexp.MustCompile(`^rate\((\d+) (hour|hours|day|days)\)$`)
	smCronExpression = regexp.MustCompile(`^cron\((.*)\)$`)
	smDurationValue  = regexp.MustCompile(`^([0-9]+)h$`)
)

// smRotationSchedule is a parsed ScheduleExpression and Duration.
type smRotationSchedule struct {
	// hours is a rate in hours; days a rate in days; cron a cron() schedule.
	hours, days int
	cron        *cron.Schedule
	// inHours marks a schedule whose windows repeat within a day.
	inHours bool
	// window is the Duration the rules set; zero takes the default.
	window time.Duration
}

// smParseRotationRules checks a RotationRules value and returns its schedule,
// or why Secrets Manager refuses it. A rule with AutomaticallyAfterDays alone
// has no schedule.
func smParseRotationRules(rules SMRotationRules) (*smRotationSchedule, string) {
	if rules.AutomaticallyAfterDays != 0 && rules.ScheduleExpression != "" {
		return nil, "You can set the rotation schedule with AutomaticallyAfterDays or ScheduleExpression, but not both."
	}
	if rules.AutomaticallyAfterDays < 0 || rules.AutomaticallyAfterDays > 1000 {
		return nil, "AutomaticallyAfterDays must be between 1 and 1000."
	}
	if rules.ScheduleExpression == "" {
		return nil, ""
	}
	sched := &smRotationSchedule{}
	expr := strings.TrimSpace(rules.ScheduleExpression)
	if m := smRateExpression.FindStringSubmatch(expr); m != nil {
		n, err := strconv.Atoi(m[1])
		if err != nil || n <= 0 {
			return nil, "A rate() expression needs a positive integer value."
		}
		if strings.HasPrefix(m[2], "hour") {
			if time.Duration(n)*time.Hour < smMinRotationInterval {
				return nil, "You can rotate a secret as often as every four hours."
			}
			if n > smMaxRotationDays*24 {
				return nil, "The maximum rotation period is 999 days."
			}
			sched.hours, sched.inHours = n, true
		} else {
			if n > smMaxRotationDays {
				return nil, "The maximum rotation period is 999 days."
			}
			sched.days = n
		}
	} else if m := smCronExpression.FindStringSubmatch(expr); m != nil {
		fields := strings.Fields(m[1])
		if len(fields) != 6 {
			return nil, "A cron() expression has six fields: minutes, hours, day-of-month, month, day-of-week and year."
		}
		if fields[0] != "0" {
			return nil, "A cron() expression for Secrets Manager must have 0 in the minutes field."
		}
		if fields[5] != "*" {
			return nil, "A cron() expression for Secrets Manager must have * in the year field."
		}
		parsed, err := cron.Parse(m[1], cron.AWS, time.UTC)
		if err != nil {
			return nil, fmt.Sprintf("The cron() expression is not valid: %v", err)
		}
		sched.cron = &parsed
		sched.inHours = strings.ContainsAny(fields[1], "/,-*")
		if gap := sched.shortestGap(); gap > 0 && gap < smMinRotationInterval {
			return nil, "You can rotate a secret as often as every four hours."
		}
	} else {
		return nil, "ScheduleExpression must be a cron() or rate() expression."
	}
	if rules.Duration != "" {
		m := smDurationValue.FindStringSubmatch(rules.Duration)
		if m == nil {
			return nil, "Duration must be a whole number of hours, such as 3h."
		}
		hours, err := strconv.Atoi(m[1])
		if err != nil || hours < 1 {
			return nil, "The rotation window must be at least one hour."
		}
		sched.window = time.Duration(hours) * time.Hour
	}
	if refusal := sched.checkWindows(); refusal != "" {
		return nil, refusal
	}
	return sched, ""
}

// shortestGap is the shortest time between two of a cron schedule's windows
// across a year of them.
func (s *smRotationSchedule) shortestGap() time.Duration {
	from := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
	prev, ok := s.cron.Next(from.Add(-time.Second))
	shortest := time.Duration(0)
	for until := from.AddDate(1, 0, 0); ok && prev.Before(until); {
		next, more := s.cron.Next(prev)
		if !more {
			break
		}
		if gap := next.Sub(prev); shortest == 0 || gap < shortest {
			shortest = gap
		}
		prev = next
	}
	return shortest
}

// start is the first window start after from.
func (s *smRotationSchedule) start(from time.Time) (time.Time, bool) {
	from = from.UTC()
	switch {
	case s.cron != nil:
		return s.cron.Next(from)
	case s.days > 0:
		day := time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, time.UTC)
		return day.AddDate(0, 0, s.days), true
	default:
		// Windows in hours start at midnight and reset each UTC day, as a
		// cron() increment of hours does.
		day := time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, time.UTC)
		for at := day; at.Day() == day.Day(); at = at.Add(time.Duration(s.hours) * time.Hour) {
			if at.After(from) {
				return at, true
			}
		}
		return day.AddDate(0, 0, 1), true
	}
}

// end is when the window that opens at start closes.
func (s *smRotationSchedule) end(start time.Time) time.Time {
	if s.window > 0 {
		return start.Add(s.window)
	}
	if s.inHours {
		return start.Add(time.Hour)
	}
	return time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, 1)
}

// checkWindows refuses a Duration that carries a window into the next window
// or the next UTC day, over a year of windows.
func (s *smRotationSchedule) checkWindows() string {
	from := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC).Add(-time.Second)
	start, ok := s.start(from)
	for until := from.AddDate(1, 0, 0); ok && start.Before(until); {
		end := s.end(start)
		midnight := time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, 1)
		if end.After(midnight) {
			return "The rotation window must not extend into the next UTC day."
		}
		next, more := s.start(start)
		if more && end.After(next) {
			return "The rotation window must not extend into the next rotation window."
		}
		start, ok = next, more
	}
	return ""
}

// next is the next rotation window after from.
func (s *smRotationSchedule) next(from time.Time) (start, end time.Time, ok bool) {
	start, ok = s.start(from)
	if !ok {
		return time.Time{}, time.Time{}, false
	}
	return start, s.end(start), true
}
