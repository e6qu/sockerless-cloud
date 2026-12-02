package main

import (
	"bytes"
	"sync"
	"testing"

	"github.com/e6qu/sockerless-cloud/sim"
)

func TestCloudWatchMetricAppendsPreserveLegacySeries(t *testing.T) {
	directory := t.TempDir()
	db, err := sim.OpenDB(directory)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := sim.CloseDB(db); err != nil {
			t.Error(err)
		}
	})
	legacy := sim.MakeStore[[]CWMetricDatum](db, "cw_metrics")
	key := metricsKey("AWS/NATGateway", "BytesInFromSource", nil)
	old := CWMetricDatum{Namespace: "AWS/NATGateway", MetricName: "BytesInFromSource", Value: 12, Timestamp: 1}
	legacy.Put(key, []CWMetricDatum{old})
	var before []byte
	if err := db.QueryRow(`SELECT value FROM cw_metrics WHERE key = ?`, key).Scan(&before); err != nil {
		t.Fatal(err)
	}

	store := newCWMetricStore(db)
	const workers, perWorker = 8, 8
	var pending sync.WaitGroup
	for worker := range workers {
		pending.Go(func() {
			for sample := range perWorker {
				newDatum := old
				newDatum.Timestamp = float64(2 + worker*perWorker + sample)
				store.Append(key, newDatum)
			}
		})
	}
	pending.Wait()
	newKey := metricsKey("AWS/Usage", "CallCount", nil)
	store.Append(newKey, CWMetricDatum{Namespace: "AWS/Usage", MetricName: "CallCount", Value: 1})

	if err := sim.CloseDB(db); err != nil {
		t.Fatal(err)
	}
	db, err = sim.OpenDB(directory)
	if err != nil {
		t.Fatal(err)
	}
	reopened := newCWMetricStore(db)
	series, exists := reopened.Get(key)
	if !exists || len(series) != workers*perWorker+1 || series[0].Timestamp != old.Timestamp {
		t.Fatalf("expected the original sample followed by %d appends, found %d samples", workers*perWorker, len(series))
	}
	timestamps := make(map[float64]bool, len(series))
	for _, datum := range series {
		timestamps[datum.Timestamp] = true
	}
	if len(timestamps) != len(series) {
		t.Fatal("concurrent appends returned duplicate timestamps")
	}
	if all := reopened.List(); len(all) != 2 || len(all[0])+len(all[1]) != len(series)+1 {
		t.Fatal("list did not combine the legacy and new samples across both series")
	}
	var after []byte
	if err := db.QueryRow(`SELECT value FROM cw_metrics WHERE key = ?`, key).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("appending metric datapoints rewrote the legacy series")
	}
}
