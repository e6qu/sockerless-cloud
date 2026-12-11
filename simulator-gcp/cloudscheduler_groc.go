package main

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Cloud Scheduler reads a schedule that is not unix-cron in the English-like
// format App Engine cron defined (specs/cloud-api/gcp/appengine-cronref.md.gz):
// an end-time interval ("every 5 minutes"), a start-time interval ("every 5
// minutes from 10:00 to 14:00", "every 2 hours synchronized") or a custom
// interval ("1st,third monday of month 04:00"), each read in the job's time
// zone.

// csSchedule is a job's parsed schedule: a cron.Schedule or one of the groc
// forms.
type csSchedule interface {
	Next(after time.Time) (time.Time, bool)
}

// grocEndInterval runs its interval after the job's previous scheduled
// execution ends, or after the job's schedule was set; Next takes that
// instant. "on" days hold the next run to those days.
type grocEndInterval struct {
	every time.Duration
	days  map[time.Weekday]bool
	loc   *time.Location
}

func (g grocEndInterval) Next(after time.Time) (time.Time, bool) {
	next := after.Add(g.every).In(g.loc)
	if len(g.days) == 0 {
		return next, true
	}
	for i := 0; i < 8; i++ {
		if g.days[next.Weekday()] {
			return next, true
		}
		next = time.Date(next.Year(), next.Month(), next.Day()+1, 0, 0, 0, 0, g.loc)
	}
	return time.Time{}, false
}

// grocStartInterval starts a run every interval from its range's start to its
// end, the end included, each day; a range whose end precedes its start runs
// past midnight.
type grocStartInterval struct {
	every, from, to int
	loc             *time.Location
}

func (g grocStartInterval) Next(after time.Time) (time.Time, bool) {
	local := after.In(g.loc)
	span := g.to - g.from
	if span < 0 {
		span += 24 * 60
	}
	for i := -1; i <= 1; i++ {
		for offset := 0; offset <= span; offset += g.every {
			t := time.Date(local.Year(), local.Month(), local.Day()+i, 0, g.from+offset, 0, 0, g.loc)
			if t.After(after) {
				return t, true
			}
		}
	}
	return time.Time{}, false
}

// grocCustom runs once at its time on each day it names: days of the month,
// or weekdays, optionally only their nth occurrences in the month, in the
// months it names.
type grocCustom struct {
	monthDays map[int]bool
	weekdays  map[time.Weekday]bool
	ordinals  map[int]bool
	months    map[time.Month]bool
	at        int
	loc       *time.Location
}

// grocSearchDays bounds the search for a custom interval's next day, as
// sim/cron bounds a cron expression's, so a date no calendar holds ("30 of
// feb") has no next run.
const grocSearchDays = 8 * 366

func (g grocCustom) Next(after time.Time) (time.Time, bool) {
	local := after.In(g.loc)
	for i := 0; i < grocSearchDays; i++ {
		day := time.Date(local.Year(), local.Month(), local.Day()+i, 0, 0, 0, 0, time.UTC)
		if !g.matches(day) {
			continue
		}
		if t := time.Date(day.Year(), day.Month(), day.Day(), 0, g.at, 0, 0, g.loc); t.After(after) {
			return t, true
		}
	}
	return time.Time{}, false
}

func (g grocCustom) matches(day time.Time) bool {
	if !g.months[day.Month()] {
		return false
	}
	if g.monthDays != nil {
		return g.monthDays[day.Day()]
	}
	if !g.weekdays[day.Weekday()] {
		return false
	}
	return g.ordinals == nil || g.ordinals[(day.Day()-1)/7+1]
}

var (
	grocWeekdays = map[string]time.Weekday{
		"monday": time.Monday, "mon": time.Monday, "tuesday": time.Tuesday, "tue": time.Tuesday,
		"wednesday": time.Wednesday, "wed": time.Wednesday, "thursday": time.Thursday, "thu": time.Thursday,
		"friday": time.Friday, "fri": time.Friday, "saturday": time.Saturday, "sat": time.Saturday,
		"sunday": time.Sunday, "sun": time.Sunday,
	}
	grocMonths = map[string]time.Month{
		"january": time.January, "jan": time.January, "february": time.February, "feb": time.February,
		"march": time.March, "mar": time.March, "april": time.April, "apr": time.April, "may": time.May,
		"june": time.June, "jun": time.June, "july": time.July, "jul": time.July, "august": time.August,
		"aug": time.August, "september": time.September, "sep": time.September, "october": time.October,
		"oct": time.October, "november": time.November, "nov": time.November, "december": time.December,
		"dec": time.December,
	}
	grocOrdinalWords = func() map[string]int {
		words := map[string]int{}
		for i, w := range strings.Fields("first second third fourth fifth sixth seventh eighth ninth tenth " +
			"eleventh twelfth thirteenth fourteenth fifteenth sixteenth seventeenth eighteenth nineteenth twentieth " +
			"twentyfirst twentysecond twentythird twentyfourth twentyfifth twentysixth twentyseventh twentyeighth " +
			"twentyninth thirtieth thirtyfirst") {
			words[w] = i + 1
		}
		return words
	}()
	grocTimeOfDay = regexp.MustCompile(`^(\d{1,2}):(\d{2})$`)
	grocNumbered  = regexp.MustCompile(`^(\d{1,2})(st|nd|rd|th)$`)
)

// parseGroc reads an English-like schedule in loc.
func parseGroc(spec string, loc *time.Location) (csSchedule, error) {
	words := strings.Fields(strings.ToLower(spec))
	for i := 0; i < len(words); i++ {
		for i+1 < len(words) && (strings.HasSuffix(words[i], ",") || strings.HasPrefix(words[i+1], ",")) {
			words[i] += words[i+1]
			words = append(words[:i+1], words[i+2:]...)
		}
	}
	if len(words) == 0 {
		return nil, errors.New("the schedule is empty")
	}
	every := words[0] == "every"
	if every {
		words = words[1:]
		if interval, ok, err := parseGrocInterval(words, loc); ok {
			return interval, err
		}
	}
	return parseGrocCustom(words, every, loc)
}

// parseGrocInterval reads "[N] minutes|mins|hours" and its scope; ok is
// false when the words name no interval.
func parseGrocInterval(words []string, loc *time.Location) (csSchedule, bool, error) {
	n, rest := 1, words
	if len(words) > 0 {
		if v, err := strconv.Atoi(words[0]); err == nil {
			n, rest = v, words[1:]
		}
	}
	if len(rest) == 0 {
		return nil, false, nil
	}
	var unit time.Duration
	unitWord := rest[0]
	switch unitWord {
	case "minutes", "mins", "minute", "min":
		unit = time.Minute
	case "hours", "hour":
		unit = time.Hour
	default:
		return nil, false, nil
	}
	if n < 1 {
		return nil, true, fmt.Errorf("the interval %d is not a positive number", n)
	}
	every, rest := time.Duration(n)*unit, rest[1:]
	minutes := int(every / time.Minute)
	switch {
	case len(rest) == 0:
		return grocEndInterval{every: every, loc: loc}, true, nil
	case len(rest) == 1 && rest[0] == "synchronized":
		if (24*60)%minutes != 0 {
			return nil, true, fmt.Errorf("a synchronized interval must divide the 24-hour day evenly, and %d %s does not", n, unitWord)
		}
		return grocStartInterval{every: minutes, from: 0, to: 24*60 - 1, loc: loc}, true, nil
	case len(rest) == 4 && rest[0] == "from" && rest[2] == "to":
		from, err := parseGrocTime(rest[1])
		if err != nil {
			return nil, true, err
		}
		to, err := parseGrocTime(rest[3])
		if err != nil {
			return nil, true, err
		}
		return grocStartInterval{every: minutes, from: from, to: to, loc: loc}, true, nil
	case len(rest) == 2 && rest[0] == "on":
		days, err := parseGrocWeekdays(rest[1])
		if err != nil {
			return nil, true, err
		}
		return grocEndInterval{every: every, days: days, loc: loc}, true, nil
	}
	return nil, true, fmt.Errorf("an interval takes a from HH:MM to HH:MM range, synchronized or nothing, not %q", strings.Join(rest, " "))
}

// parseGrocCustom reads "[ordinals] weekdays | days [of months] [HH:MM]";
// every leads a weekday list without ordinals.
func parseGrocCustom(words []string, every bool, loc *time.Location) (csSchedule, error) {
	g := grocCustom{loc: loc}
	if len(words) > 0 {
		if at, err := parseGrocTime(words[len(words)-1]); err == nil {
			g.at, words = at, words[:len(words)-1]
		}
	}
	if len(words) == 0 {
		return nil, errors.New("the schedule names no days")
	}
	switch {
	case every:
		days, err := parseGrocWeekdays(words[0])
		if err != nil {
			return nil, err
		}
		g.weekdays, words = days, words[1:]
	case len(words) > 1 && grocOrdinals(words[0]) != nil:
		days, err := parseGrocWeekdays(words[1])
		if err != nil {
			return nil, err
		}
		g.ordinals, g.weekdays, words = grocOrdinals(words[0]), days, words[2:]
	default:
		days, err := parseGrocMonthDays(words[0])
		if err != nil {
			return nil, err
		}
		g.monthDays, words = days, words[1:]
	}
	g.months = map[time.Month]bool{}
	for m := time.January; m <= time.December; m++ {
		g.months[m] = true
	}
	if len(words) == 0 {
		return g, nil
	}
	if words[0] != "of" || len(words) < 2 {
		return nil, fmt.Errorf("%q does not follow the days of a custom interval; write of MONTHS", strings.Join(words, " "))
	}
	months, err := parseGrocMonths(words[1:])
	if err != nil {
		return nil, err
	}
	g.months = months
	return g, nil
}

// parseGrocMonths reads the scope after "of": month, quarter, "Nth month of
// quarter" or a list of months.
func parseGrocMonths(words []string) (map[time.Month]bool, error) {
	months := map[time.Month]bool{}
	switch {
	case len(words) == 1 && words[0] == "month":
		for m := time.January; m <= time.December; m++ {
			months[m] = true
		}
	case len(words) == 1 && words[0] == "quarter":
		for m := time.January; m <= time.December; m += 3 {
			months[m] = true
		}
	case len(words) == 4 && words[1] == "month" && words[2] == "of" && words[3] == "quarter":
		ordinals := grocOrdinals(words[0])
		if ordinals == nil {
			return nil, fmt.Errorf("%q is not a list of ordinals", words[0])
		}
		for n := range ordinals {
			if n > 3 {
				return nil, fmt.Errorf("a quarter has three months, not %d", n)
			}
			for m := time.Month(n); m <= time.December; m += 3 {
				months[m] = true
			}
		}
	case len(words) == 1:
		for _, name := range strings.Split(words[0], ",") {
			m, ok := grocMonths[name]
			if !ok {
				return nil, fmt.Errorf("%q is not a month", name)
			}
			months[m] = true
		}
	default:
		return nil, fmt.Errorf("%q is not a list of months", strings.Join(words, " "))
	}
	return months, nil
}

func parseGrocWeekdays(list string) (map[time.Weekday]bool, error) {
	days := map[time.Weekday]bool{}
	for _, name := range strings.Split(list, ",") {
		if name == "day" {
			for d := time.Sunday; d <= time.Saturday; d++ {
				days[d] = true
			}
			continue
		}
		d, ok := grocWeekdays[name]
		if !ok {
			return nil, fmt.Errorf("%q is not a day of the week", name)
		}
		days[d] = true
	}
	return days, nil
}

func parseGrocMonthDays(list string) (map[int]bool, error) {
	days := map[int]bool{}
	for _, item := range strings.Split(list, ",") {
		n, err := strconv.Atoi(item)
		if err != nil || n < 1 || n > 31 {
			return nil, fmt.Errorf("%q is not a day of the month from 1 to 31", item)
		}
		days[n] = true
	}
	return days, nil
}

// grocOrdinals reads a list of ordinals ("1st,third"), nil when an item is
// not one.
func grocOrdinals(list string) map[int]bool {
	ordinals := map[int]bool{}
	for _, item := range strings.Split(list, ",") {
		n, ok := grocOrdinalWords[item]
		if m := grocNumbered.FindStringSubmatch(item); m != nil {
			v, _ := strconv.Atoi(m[1])
			n, ok = v, v >= 1 && v <= 31 && m[2] == grocOrdinalSuffix(v)
		}
		if !ok {
			return nil
		}
		ordinals[n] = true
	}
	return ordinals
}

func grocOrdinalSuffix(n int) string {
	if n%100 >= 11 && n%100 <= 13 {
		return "th"
	}
	switch n % 10 {
	case 1:
		return "st"
	case 2:
		return "nd"
	case 3:
		return "rd"
	}
	return "th"
}

// parseGrocTime reads HH:MM on the 24-hour clock as minutes past midnight.
func parseGrocTime(s string) (int, error) {
	m := grocTimeOfDay.FindStringSubmatch(s)
	if m == nil {
		return 0, fmt.Errorf("%q is not a time of day HH:MM", s)
	}
	h, _ := strconv.Atoi(m[1])
	mins, _ := strconv.Atoi(m[2])
	if h > 23 || mins > 59 {
		return 0, fmt.Errorf("%q is not a time of day on the 24-hour clock", s)
	}
	return h*60 + mins, nil
}
