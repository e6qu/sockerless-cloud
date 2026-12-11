package main

import (
	"testing"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/cron"
)

// A job's first occurrence follows the instant its schedule was set, so the
// occurrence CreateJob reports fires even when the ticker first sees the job
// after it.
func TestCSScheduleStartsFromTheJobsUpdate(t *testing.T) {
	csJobs = sim.MakeStore[CSJob](nil, "cloudscheduler_jobs")
	csSchedules = sim.MakeStore[cron.Record](nil, "cloudscheduler_job_schedules")
	job := CSJob{Name: "projects/p/locations/l/jobs/j", Schedule: "* * * * *", TimeZone: "UTC", State: "ENABLED",
		UserUpdateTime: "2026-01-01T00:00:59.500Z"}
	csJobs.Put(job.Name, job)
	if got := csView(job).ScheduleTime; got != "2026-01-01T00:01:00Z" {
		t.Fatalf("scheduleTime before the first tick = %q, want the minute after the job was set", got)
	}

	entries := csScheduleEntries()
	var fired []time.Time
	entries[0].Fire = func(scheduled time.Time) { fired = append(fired, scheduled) }
	cron.NewTicker(csSchedules, func() []cron.Entry { return entries }).Tick(time.Date(2026, 1, 1, 0, 1, 0, 300e6, time.UTC))
	if want := time.Date(2026, 1, 1, 0, 1, 0, 0, time.UTC); len(fired) != 1 || !fired[0].Equal(want) {
		t.Fatalf("a first tick after the occurrence fired %v, want [%v]", fired, want)
	}
	if got := csView(job).ScheduleTime; got != "2026-01-01T00:02:00Z" {
		t.Fatalf("scheduleTime after the occurrence = %q, want the ticker's next occurrence", got)
	}
}
