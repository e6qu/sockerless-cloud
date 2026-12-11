package main

import (
	"testing"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/bg"
	"github.com/e6qu/sockerless-cloud/sim/logstore"
)

func useLogMemoryStores(t *testing.T) {
	t.Helper()
	bg.Await()
	events, metrics := cwLogEvents, cwMetrics
	cwLogEvents = cwNewLogEvents(nil)
	cwMetrics = newCWMetricStore(nil)
	t.Cleanup(func() { cwLogEvents, cwMetrics = events, metrics })
	useMemoryStore(t, &cwLogGroups, "cw_log_groups")
	useMemoryStore(t, &cwLogStreams, "cw_log_streams")
	useMemoryStore(t, &cwAccountPolicies, "cw_account_policies")
	useMemoryStore(t, &cwTransformers, "cw_transformers")
	useMemoryStore(t, &cwSubscriptionFilters, "cw_subscription_filters")
	useMemoryStore(t, &cwMetricFilters, "cw_metric_filters")
	useMemoryStore(t, &cwDataProtection, "cw_data_protection")
	useMemoryStore(t, &cwIndexPolicies, "cw_index_policies")
	useMemoryStore(t, &cwFieldIndexStates, "cw_field_index_states")
	useMemoryStore(t, &cwLogAnomalyDetectors, "cw_log_anomaly_detectors")
	useMemoryStore(t, &cwLogAnomalyModels, "cw_log_anomaly_models")
	useMemoryStore(t, &cwLogAnomalies, "cw_log_anomalies")
	useMemoryStore(t, &cwStorageTierPolicies, "cw_storage_tier_policies")
	useMemoryStore(t, &cwLogAlarms, "cw_log_alarms")
	useMemoryStore(t, &cwSequences, "cw_sequences")
	useMemoryStore(t, &cwDataSourceSchemas, "cw_data_source_schemas")
}

// useMemoryStore points store at an empty memory store for the test.
func useMemoryStore[T any](t *testing.T, store *sim.Store[T], name string) {
	saved := *store
	*store = sim.MakeStore[T](nil, name)
	t.Cleanup(func() { *store = saved })
}

func cwPutTestEvents(key string, events []CWLogEvent) {
	cwLogEvents.Open(key)
	items := make([]logstore.Item[CWLogEvent], 0, len(events))
	for _, e := range events {
		items = append(items, logstore.Item[CWLogEvent]{Time: e.Timestamp, Value: e})
	}
	cwLogEvents.Append(key, time.Now(), items...)
}

func TestLogRetentionDeletesExpiredEventsAndKeepsStreams(t *testing.T) {
	useLogMemoryStores(t)

	now := time.Now()
	old := now.Add(-20 * 24 * time.Hour).UnixMilli()
	recent := now.Add(-time.Hour).UnixMilli()
	put := func(group string, retention int, stream string, timestamps ...int64) string {
		cwLogGroups.Put(group, CWLogGroup{LogGroupName: group, RetentionInDays: retention})
		key := cwEventsKey(group, stream)
		cwLogStreams.Put(key, CWLogStream{LogStreamName: stream, LogGroupName: group,
			FirstEventTimestamp: timestamps[0], LastEventTimestamp: timestamps[len(timestamps)-1]})
		var list []CWLogEvent
		for _, ts := range timestamps {
			list = append(list, CWLogEvent{Timestamp: ts, Message: "m"})
		}
		cwPutTestEvents(key, list)
		return key
	}
	spanning := put("/kept-14-days", 14, "spanning", old, recent)
	expired := put("/kept-14-days", 14, "expired", old, old+1)
	forever := put("/kept-forever", 0, "old", old)

	if deleted := cwSweepExpiredLogEvents(now); deleted != 3 {
		t.Fatalf("sweep deleted %d events, want 3", deleted)
	}
	for key, want := range map[string]int{spanning: 1, expired: 0, forever: 1} {
		got, ok := cwStreamEvents(key)
		if !ok {
			t.Fatalf("stream %s lost its event row", key)
		}
		if len(got) != want {
			t.Errorf("stream %s holds %d events, want %d", key, len(got), want)
		}
		if _, ok := cwLogStreams.Get(key); !ok {
			t.Errorf("stream %s was deleted; retention removes events only", key)
		}
	}
	if deleted := cwSweepExpiredLogEvents(now); deleted != 0 {
		t.Errorf("a second sweep deleted %d events, want 0", deleted)
	}
}

// A stream stored without a first event timestamp still has its expired
// events removed.
func TestLogRetentionReadsAStreamWithNoFirstTimestamp(t *testing.T) {
	useLogMemoryStores(t)
	now := time.Now()
	cwLogGroups.Put("/g", CWLogGroup{LogGroupName: "/g", RetentionInDays: 1})
	key := cwEventsKey("/g", "s")
	cwLogStreams.Put(key, CWLogStream{LogStreamName: "s", LogGroupName: "/g"})
	cwPutTestEvents(key, []CWLogEvent{{Timestamp: now.Add(-48 * time.Hour).UnixMilli(), Message: "old"}})
	if deleted := cwSweepExpiredLogEvents(now); deleted != 1 {
		t.Fatalf("sweep deleted %d events, want 1", deleted)
	}
}

func TestAppendedEventsKeepTheStreamRecordInStep(t *testing.T) {
	useLogMemoryStores(t)
	key := cwEventsKey("/g", "s")
	cwLogStreams.Put(key, CWLogStream{LogStreamName: "s", LogGroupName: "/g"})
	cwLogEvents.Open(key)
	cwAppendLogEvents(key, []CWLogEvent{{Timestamp: 200, IngestionTime: 300}, {Timestamp: 100, IngestionTime: 310}}, nil)
	cwAppendLogEvents(key, []CWLogEvent{{Timestamp: 150, IngestionTime: 305}}, nil)
	got, _ := cwLogStreams.Get(key)
	if got.FirstEventTimestamp != 100 || got.LastEventTimestamp != 200 || got.LastIngestionTime != 310 {
		t.Fatalf("stream record first=%d last=%d ingested=%d, want 100, 200, 310",
			got.FirstEventTimestamp, got.LastEventTimestamp, got.LastIngestionTime)
	}
}

// storedBytes is the compressed size of what a group holds, refreshed from the
// streams that changed.
func TestStoredBytesIsTheCompressedSizeOfTheGroupsEvents(t *testing.T) {
	useLogMemoryStores(t)
	cwLogGroups.Put("/g", CWLogGroup{LogGroupName: "/g"})
	cwLogGroups.Put("/empty", CWLogGroup{LogGroupName: "/empty"})
	key := cwEventsKey("/g", "s")
	cwLogStreams.Put(key, CWLogStream{LogStreamName: "s", LogGroupName: "/g"})
	cwLogEvents.Open(key)
	var batch []CWLogEvent
	raw := 0
	for i := 0; i < 500; i++ {
		msg := "GET /api/health 200 3ms request-id=abcdef"
		raw += len(msg)
		batch = append(batch, CWLogEvent{Timestamp: int64(i + 1), IngestionTime: 1000, Message: msg})
	}
	cwAppendLogEvents(key, batch, nil)

	cwRefreshStoredBytes()
	group, _ := cwLogGroups.Get("/g")
	if group.StoredBytes <= 0 || group.StoredBytes >= int64(raw) {
		t.Fatalf("storedBytes %d, want a compressed size below the %d bytes ingested", group.StoredBytes, raw)
	}
	if empty, _ := cwLogGroups.Get("/empty"); empty.StoredBytes != 0 {
		t.Errorf("a group with no events stores %d bytes", empty.StoredBytes)
	}
	stream, _ := cwLogStreams.Get(key)
	if stream.CompressedThrough != stream.LastIngestionTime {
		t.Errorf("stream measured through %d, last ingestion %d", stream.CompressedThrough, stream.LastIngestionTime)
	}

	before := group.StoredBytes
	cwAppendLogEvents(key, []CWLogEvent{{Timestamp: 999, IngestionTime: 2000, Message: "a different line entirely, 0123456789"}}, nil)
	cwRefreshStoredBytes()
	if after, _ := cwLogGroups.Get("/g"); after.StoredBytes <= before {
		t.Errorf("storedBytes %d did not grow past %d after new events", after.StoredBytes, before)
	}
}
