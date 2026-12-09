package main

import (
	"testing"
	"time"
)

func TestCWWallClockLocation(t *testing.T) {
	at := time.Date(2026, 3, 9, 12, 0, 0, 0, time.UTC)
	for tz, want := range map[string]int{
		"":               0,
		"Asia/Kathmandu": 5*3600 + 45*60,
		"+05:30":         5*3600 + 30*60,
		"UTC-03:00":      -3 * 3600,
		"GMT+01:00":      3600,
	} {
		loc, ok := cwWallClockLocation(tz, at)
		if !ok {
			t.Fatalf("%q refused", tz)
		}
		if _, got := at.In(loc).Zone(); got != want {
			t.Fatalf("%q offset %d, want %d", tz, got, want)
		}
	}
	for _, tz := range []string{"+01:03", "Mars/Olympus", "+15:00", "01:00"} {
		if _, ok := cwWallClockLocation(tz, at); ok {
			t.Fatalf("%q accepted", tz)
		}
	}
}

func TestCWWallClockSlots(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	// Daylight saving time starts on 8 March 2026, so that local day is 23 hours long.
	at := time.Date(2026, 3, 9, 10, 0, 0, 0, ny)
	starts, ends := cwWallClockSlots(at, ny, 86400, 2)
	want := []time.Time{time.Date(2026, 3, 8, 0, 0, 0, 0, ny), time.Date(2026, 3, 7, 0, 0, 0, 0, ny)}
	for i, w := range want {
		if starts[i] != w.Unix() {
			t.Fatalf("day slot %d starts %v, want %v", i, time.Unix(starts[i], 0).In(ny), w)
		}
	}
	if ends[0]-starts[0] != 23*3600 {
		t.Fatalf("the day daylight saving time starts lasts %ds", ends[0]-starts[0])
	}

	starts, _ = cwWallClockSlots(at, ny, 604800, 1)
	if got := time.Unix(starts[0], 0).In(ny); got != time.Date(2026, 3, 2, 0, 0, 0, 0, ny) {
		t.Fatalf("week slot starts %v, want Monday 2 March", got)
	}

	ist := time.FixedZone("+05:30", 5*3600+30*60)
	starts, ends = cwWallClockSlots(time.Date(2026, 3, 9, 10, 47, 0, 0, ist), ist, 3600, 1)
	if got := time.Unix(starts[0], 0).In(ist); got.Hour() != 9 || got.Minute() != 0 || ends[0]-starts[0] != 3600 {
		t.Fatalf("hour slot starts %v", got)
	}
}

func TestCWLowSampleCount(t *testing.T) {
	alarm := func(stat string) CWAlarm {
		return CWAlarm{ExtendedStatistic: stat, EvaluateLowSampleCountPercentile: "ignore"}
	}
	for _, c := range []struct {
		stat    string
		samples float64
		low     bool
	}{
		{"p99", 999, true},
		{"p99", 1000, false},
		{"p90", 99, true},
		{"p90", 100, false},
		{"p10", 99, true},
		{"p10", 100, false},
		{"p50", 19, true},
		{"p50", 20, false},
	} {
		if got := cwLowSampleCount(alarm(c.stat), c.samples); got != c.low {
			t.Fatalf("%s over %v samples: low = %v", c.stat, c.samples, got)
		}
	}
	evaluate := alarm("p99")
	evaluate.EvaluateLowSampleCountPercentile = "evaluate"
	if cwLowSampleCount(evaluate, 1) {
		t.Fatal("evaluate never holds a percentile back")
	}
}
