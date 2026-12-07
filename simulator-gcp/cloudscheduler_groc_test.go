package main

import (
	"testing"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/cron"
)

// The examples of the vendored App Engine cron reference and Cloud Scheduler
// schedules page, each read from Wednesday 2026-01-07 08:00 UTC.
func TestGrocExamples(t *testing.T) {
	after := time.Date(2026, 1, 7, 8, 0, 0, 0, time.UTC)
	at := func(month time.Month, day, hour, minute int) []time.Time {
		return []time.Time{time.Date(2026, month, day, hour, minute, 0, 0, time.UTC)}
	}
	for spec, want := range map[string][]time.Time{
		"every 5 minutes":                                       at(1, 7, 8, 5),
		"every 30 mins":                                         at(1, 7, 8, 30),
		"every minute":                                          at(1, 7, 8, 1),
		"every 336 hours":                                       at(1, 21, 8, 0),
		"every 5 minutes from 10:00 to 14:00":                   append(at(1, 7, 10, 0), at(1, 7, 10, 5)...),
		"every 1 hours from 08:00 to 16:00":                     append(at(1, 7, 9, 0), at(1, 7, 10, 0)...),
		"every 2 hours synchronized":                            append(at(1, 7, 10, 0), at(1, 7, 12, 0)...),
		"every day 00:00":                                       append(at(1, 8, 0, 0), at(1, 9, 0, 0)...),
		"every monday 09:00":                                    append(at(1, 12, 9, 0), at(1, 19, 9, 0)...),
		"every sun,tue,thu 9:00":                                append(at(1, 8, 9, 0), at(1, 11, 9, 0)...),
		"every wed of december 00:00":                           at(12, 2, 0, 0),
		"2nd wednesday of march 17:00":                          append(at(3, 11, 17, 0), time.Date(2027, 3, 10, 17, 0, 0, 0, time.UTC)),
		"1st,second mon,wed,fri of may 10:00":                   append(at(5, 1, 10, 0), at(5, 4, 10, 0)...),
		"1,8,15,22 of month 09:00":                              append(at(1, 8, 9, 0), at(1, 15, 9, 0)...),
		"1st,third monday of month 04:00":                       append(at(1, 19, 4, 0), at(2, 2, 4, 0)...),
		"1st monday of sep,oct,nov 09:00":                       append(at(9, 7, 9, 0), at(10, 5, 9, 0)...),
		"1 of jan,april,july,oct 00:00":                         append(at(4, 1, 0, 0), at(7, 1, 0, 0)...),
		"03 of month 12:34":                                     append(at(2, 3, 12, 34), at(3, 3, 12, 34)...),
		"1,3,4,7,11,18,29 of jan,jul 12:34":                     append(at(1, 7, 12, 34), at(1, 11, 12, 34)...),
		"1st friday of quarter 9:00":                            append(at(4, 3, 9, 0), at(7, 3, 9, 0)...),
		"2nd,3rd tue,wed,thu of feb,aug 13:50":                  append(at(2, 10, 13, 50), at(2, 11, 13, 50)...),
		"first sunday of month 12:00":                           append(at(2, 1, 12, 0), at(3, 1, 12, 0)...),
		"second,4th tue,thursday of 3rd month of quarter 18:30": append(at(3, 10, 18, 30), at(3, 12, 18, 30)...),
		"1st,3rd tuesday":                                       append(at(1, 20, 0, 0), at(2, 3, 0, 0)...),
		"2nd monday,thu":                                        append(at(1, 8, 0, 0), at(1, 12, 0, 0)...),
	} {
		schedule, err := parseGroc(spec, time.UTC)
		if err != nil {
			t.Errorf("%q: %v", spec, err)
			continue
		}
		from := after
		for i, w := range want {
			got, ok := schedule.Next(from)
			if !ok || !got.Equal(w) {
				t.Errorf("%q: run %d = %v, %v; want %v", spec, i+1, got, ok, w)
				break
			}
			from = got
		}
	}
}

// A start-time range whose end precedes its start runs past midnight, and
// one that ends on an interval includes its end.
func TestGrocStartIntervalRanges(t *testing.T) {
	schedule, err := parseGroc("every 30 minutes from 23:00 to 00:30", time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	var runs []string
	from := time.Date(2026, 1, 7, 22, 0, 0, 0, time.UTC)
	for range 5 {
		from, _ = schedule.Next(from)
		runs = append(runs, from.Format("02 15:04"))
	}
	if want := []string{"07 23:00", "07 23:30", "08 00:00", "08 00:30", "08 23:00"}; !equalStrings(runs, want) {
		t.Fatalf("runs %v, want %v", runs, want)
	}
}

// A schedule reads its clock times in the job's time zone.
func TestGrocReadsTheTimeZone(t *testing.T) {
	sydney, err := time.LoadLocation("Australia/Sydney")
	if err != nil {
		t.Fatal(err)
	}
	schedule, err := parseGroc("every monday 09:00", sydney)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := schedule.Next(time.Date(2026, 1, 7, 8, 0, 0, 0, time.UTC))
	if want := time.Date(2026, 1, 12, 9, 0, 0, 0, sydney); !got.Equal(want) {
		t.Fatalf("next run %v, want %v", got, want)
	}
}

func TestGrocRefusals(t *testing.T) {
	for _, spec := range []string{
		"every 6 hours mon,wed,fri",
		"every 5 hours synchronized",
		"every 0 minutes",
		"every 5 minutes from 10:00 to 24:00",
		"every 5 minutes from 10:00",
		"every fortnight 09:00",
		"1st,3rd tuesday of smarch 09:00",
		"32 of month 09:00",
		"21th monday of month 09:00",
		"4th month of quarter 09:00",
		"1st monday of 4th month of quarter 09:00",
		"every monday 25:00",
		"every monday 09:00 sharp",
	} {
		if _, err := parseGroc(spec, time.UTC); err == nil {
			t.Errorf("%q was accepted", spec)
		}
	}
}

// A date no calendar holds has no next run, as a cron expression's has none.
func TestGrocDateNoCalendarHolds(t *testing.T) {
	schedule, err := parseGroc("30 of feb 09:00", time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := schedule.Next(time.Date(2026, 1, 7, 8, 0, 0, 0, time.UTC)); ok {
		t.Fatalf("next run %v", got)
	}
}

// An end-time interval counts from the end of the job's last scheduled
// execution: the ticker fires it once, and the execution's end starts the
// count to the next run.
func TestCSEndTimeIntervalCountsFromTheExecutionsEnd(t *testing.T) {
	csJobs = sim.MakeStore[CSJob](nil, "cloudscheduler_jobs")
	csSchedules = sim.MakeStore[cron.Record](nil, "cloudscheduler_job_schedules")
	job := CSJob{Name: "projects/p/locations/l/jobs/j", Schedule: "every 5 minutes", State: "ENABLED",
		UserUpdateTime: "2026-01-07T08:00:00Z"}
	csJobs.Put(job.Name, job)
	if got := csView(job).ScheduleTime; got != "2026-01-07T08:05:00Z" {
		t.Fatalf("scheduleTime = %q, want one interval after the job was set", got)
	}

	var fired []time.Time
	tick := func(now time.Time) {
		entries := csScheduleEntries()
		entries[0].Fire = func(scheduled time.Time) { fired = append(fired, scheduled) }
		cron.NewTicker(csSchedules, func() []cron.Entry { return entries }).Tick(now)
	}
	tick(time.Date(2026, 1, 7, 8, 5, 0, 0, time.UTC))
	tick(time.Date(2026, 1, 7, 8, 11, 0, 0, time.UTC))
	if len(fired) != 1 {
		t.Fatalf("fired %v before the execution ended, want the one run", fired)
	}

	end := time.Date(2026, 1, 7, 8, 12, 30, 0, time.UTC)
	csJobs.Update(job.Name, func(j *CSJob) { j.IntervalEnd = end })
	job, _ = csJobs.Get(job.Name)
	if got := csView(job).ScheduleTime; got != "2026-01-07T08:17:30Z" {
		t.Fatalf("scheduleTime after the execution = %q, want one interval after it ended", got)
	}
	tick(time.Date(2026, 1, 7, 8, 17, 31, 0, time.UTC))
	if want := end.Add(5 * time.Minute); len(fired) != 2 || !fired[1].Equal(want) {
		t.Fatalf("fired %v, want a second run at %v", fired, want)
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
