package main

import (
	"testing"
	"time"
)

func TestCWPeriodsHoldDataAtTheResolutionItsAgeKeeps(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		age  time.Duration
		want int64
	}{
		{age: 2 * time.Hour, want: 1},
		{age: 4 * time.Hour, want: 60},
		{age: 20 * 24 * time.Hour, want: 300},
		{age: 100 * 24 * time.Hour, want: 3600},
		{age: 456 * 24 * time.Hour},
	}
	for _, c := range cases {
		stamp := now.Add(-c.age).Truncate(time.Hour).Add(7*time.Minute + 25*time.Second).Unix()
		data := []CWMetricDatum{{Value: 3, Timestamp: float64(stamp)}}
		periods := cwPeriods(data, 0, now.Unix(), 1, now)
		if c.want == 0 {
			if len(periods) != 0 {
				t.Errorf("a datapoint %s old is still held: %v", c.age, periods)
			}
			continue
		}
		bucket := stamp / c.want * c.want
		if p, ok := periods[bucket]; !ok || len(periods) != 1 || p == nil {
			t.Errorf("a datapoint %s old: want it held at %d, got %v", c.age, bucket, periods)
		}
	}
}
