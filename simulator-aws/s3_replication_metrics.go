package main

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
)

// S3 Replication metrics: a rule with Metrics enabled publishes, in AWS/S3
// with the SourceBucket, DestinationBucket and RuleId dimensions,
// ReplicationLatency, BytesPendingReplication and OperationsPendingReplication
// (Max) whether or not replication occurs, and OperationsFailedReplication,
// one sample per operation that replicated or failed, whose Sum counts the
// failures, Average gives the failure rate and SampleCount the operations
// (s3-repl-metrics, s3-metrics-dimensions).

const s3ReplicationMetricInterval = time.Minute

type s3ReplicationMetricKey struct {
	source, destination, rule string
}

func (k s3ReplicationMetricKey) dimensions() []CWDimension {
	return []CWDimension{
		{Name: "SourceBucket", Value: k.source},
		{Name: "DestinationBucket", Value: k.destination},
		{Name: "RuleId", Value: k.rule},
	}
}

type s3ReplicationOperation struct {
	bytes int64
	since time.Time
}

// s3ReplicationBacklog is what one rule has pending replication: each
// operation's bytes and the moment the change it carries happened.
type s3ReplicationBacklog struct {
	pending map[uint64]s3ReplicationOperation
}

var s3ReplicationMetrics = struct {
	sync.Mutex
	backlog map[s3ReplicationMetricKey]*s3ReplicationBacklog
	next    uint64
}{backlog: map[s3ReplicationMetricKey]*s3ReplicationBacklog{}}

func (r s3ReplicationRule) metricsEnabled() bool { return r.Destination.Metrics.Status == "Enabled" }

func (r s3ReplicationRule) metricKey(source string) s3ReplicationMetricKey {
	return s3ReplicationMetricKey{source: source, destination: r.destinationBucket(), rule: r.ID}
}

// s3TrackReplication runs one replication operation along rule, which carries
// a change of bytes made at since, and publishes the rule's replication
// metrics around it when the rule enables them.
func s3TrackReplication(bucket string, rule s3ReplicationRule, bytes int64, since time.Time, replicate func() error) error {
	if !rule.metricsEnabled() {
		return replicate()
	}
	key := rule.metricKey(bucket)
	s3ReplicationMetrics.Lock()
	s3ReplicationMetrics.next++
	id := s3ReplicationMetrics.next
	backlog := s3ReplicationMetrics.backlog[key]
	if backlog == nil {
		backlog = &s3ReplicationBacklog{pending: map[uint64]s3ReplicationOperation{}}
		s3ReplicationMetrics.backlog[key] = backlog
	}
	backlog.pending[id] = s3ReplicationOperation{bytes: bytes, since: since}
	data := s3ReplicationBacklogData(key, backlog, time.Now(), 0)
	s3ReplicationMetrics.Unlock()
	s3StoreReplicationMetrics(data)

	err := replicate()

	now := time.Now()
	s3ReplicationMetrics.Lock()
	delete(backlog.pending, id)
	data = s3ReplicationBacklogData(key, backlog, now, now.Sub(since))
	s3ReplicationMetrics.Unlock()
	s3StoreReplicationMetrics(append(data, s3ReplicationOutcomeDatum(key, err, now)))
	return err
}

// s3CountReplicationOutcome publishes the OperationsFailedReplication sample
// of an operation S3 Batch Replication ran along rule, which counts towards
// that metric alone (s3-repl-metrics).
func s3CountReplicationOutcome(bucket string, rule s3ReplicationRule, err error) {
	if rule.metricsEnabled() {
		cwStoreDatum(s3ReplicationOutcomeDatum(rule.metricKey(bucket), err, time.Now()))
	}
}

func s3ReplicationOutcomeDatum(key s3ReplicationMetricKey, err error, now time.Time) CWMetricDatum {
	failed := 0.0
	var failure *s3ReplicationFailure
	if errors.As(err, &failure) {
		failed = 1
	}
	return CWMetricDatum{Namespace: "AWS/S3", MetricName: "OperationsFailedReplication",
		Dimensions: key.dimensions(), Value: failed, Timestamp: float64(now.Unix()), Unit: "Count"}
}

func s3StoreReplicationMetrics(data []CWMetricDatum) {
	for _, datum := range data {
		cwStoreDatum(datum)
	}
}

// s3ReplicationBacklogData are the rule's pending operations and bytes, and
// how far the destination is behind: the age of the oldest change still
// pending, or the time the operation that just finished took when that is
// longer. The caller holds s3ReplicationMetrics.
func s3ReplicationBacklogData(key s3ReplicationMetricKey, backlog *s3ReplicationBacklog, now time.Time, finished time.Duration) []CWMetricDatum {
	var bytes int64
	behind := finished
	for _, op := range backlog.pending {
		bytes += op.bytes
		behind = max(behind, now.Sub(op.since))
	}
	at := float64(now.Unix())
	dims := key.dimensions()
	return []CWMetricDatum{
		{Namespace: "AWS/S3", MetricName: "OperationsPendingReplication", Dimensions: dims,
			Value: float64(len(backlog.pending)), Timestamp: at, Unit: "Count"},
		{Namespace: "AWS/S3", MetricName: "BytesPendingReplication", Dimensions: dims,
			Value: float64(bytes), Timestamp: at, Unit: "Bytes"},
		{Namespace: "AWS/S3", MetricName: "ReplicationLatency", Dimensions: dims,
			Value: max(behind, 0).Seconds(), Timestamp: at, Unit: "Seconds"},
	}
}

func startS3ReplicationMetricsPublisher(srv *sim.Server) {
	srv.StartBackground("Amazon S3 Replication metrics publisher", func(ctx context.Context) {
		ticker := time.NewTicker(s3ReplicationMetricInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				s3PublishReplicationMetrics(now)
			}
		}
	})
}

// s3PublishReplicationMetrics publishes each metrics-enabled rule's backlog
// for a minute in which it may have replicated nothing.
func s3PublishReplicationMetrics(now time.Time) {
	for _, bucket := range s3Buckets_.List() {
		config, ok := s3ReplicationConfigOf(bucket.Name)
		if !ok {
			continue
		}
		for _, rule := range config.Rules {
			if !rule.enabled() || !rule.metricsEnabled() {
				continue
			}
			key := rule.metricKey(bucket.Name)
			s3ReplicationMetrics.Lock()
			backlog := s3ReplicationMetrics.backlog[key]
			if backlog == nil {
				backlog = &s3ReplicationBacklog{pending: map[uint64]s3ReplicationOperation{}}
			}
			data := s3ReplicationBacklogData(key, backlog, now, 0)
			s3ReplicationMetrics.Unlock()
			s3StoreReplicationMetrics(data)
		}
	}
}
