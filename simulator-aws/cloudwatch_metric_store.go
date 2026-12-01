package main

import (
	"database/sql"
	"encoding/json"
	"log"
	"sort"

	"github.com/e6qu/sockerless-cloud/sim"
)

// Persist each sample in its own row so appending usage or NAT telemetry does
// not read and rewrite the entire series. Existing series remain readable in
// their original table without a potentially long migration at startup.
type cwMetricStore struct {
	db     *sql.DB
	legacy sim.Store[[]CWMetricDatum]
}

func newCWMetricStore(db *sql.DB) *cwMetricStore {
	store := &cwMetricStore{db: db, legacy: sim.MakeStore[[]CWMetricDatum](db, "cw_metrics")}
	if db == nil {
		return store
	}
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS cw_metric_datapoints (
		sequence INTEGER PRIMARY KEY,
		metric_key TEXT NOT NULL,
		value BLOB NOT NULL
	)`); err != nil {
		log.Fatalf("initialize CloudWatch metric datapoints: %v", err)
	}
	if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS cw_metric_datapoints_by_series
		ON cw_metric_datapoints (metric_key, sequence)`); err != nil {
		log.Fatalf("index CloudWatch metric datapoints: %v", err)
	}
	return store
}

func (s *cwMetricStore) Append(key string, datum CWMetricDatum) {
	if s.db == nil {
		s.legacy.Upsert(key, func(series *[]CWMetricDatum) { *series = append(*series, datum) })
		return
	}
	value, err := json.Marshal(datum)
	if err != nil {
		log.Fatalf("encode CloudWatch metric datapoint: %v", err)
	}
	if _, err := s.db.Exec(`INSERT INTO cw_metric_datapoints (metric_key, value) VALUES (?, ?)`, key, value); err != nil {
		log.Fatalf("persist CloudWatch metric datapoint: %v", err)
	}
}

func (s *cwMetricStore) Get(key string) ([]CWMetricDatum, bool) {
	series, exists := s.legacy.Get(key)
	if s.db == nil {
		return series, exists
	}
	s.read(`SELECT metric_key, value FROM cw_metric_datapoints WHERE metric_key = ? ORDER BY sequence`,
		func(_ string, datum CWMetricDatum) { series = append(series, datum) }, key)
	return series, exists || len(series) > 0
}

func (s *cwMetricStore) List() [][]CWMetricDatum {
	if s.db == nil {
		return s.legacy.List()
	}
	legacy := s.legacy.ListPrefix("")
	series := make(map[string][]CWMetricDatum, len(legacy))
	for _, row := range legacy {
		series[row.ID] = row.Item
	}
	s.read(`SELECT metric_key, value FROM cw_metric_datapoints ORDER BY metric_key, sequence`,
		func(key string, datum CWMetricDatum) { series[key] = append(series[key], datum) })
	keys := make([]string, 0, len(series))
	for key := range series {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	data := make([][]CWMetricDatum, 0, len(keys))
	for _, key := range keys {
		data = append(data, series[key])
	}
	return data
}

func (s *cwMetricStore) read(query string, accept func(string, CWMetricDatum), args ...any) {
	rows, err := s.db.Query(query, args...)
	if err != nil {
		log.Fatalf("query CloudWatch metric datapoints: %v", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var key string
		var value []byte
		if err := rows.Scan(&key, &value); err != nil {
			log.Fatalf("read CloudWatch metric datapoint: %v", err)
		}
		var datum CWMetricDatum
		if err := json.Unmarshal(value, &datum); err != nil {
			log.Fatalf("decode CloudWatch metric datapoint: %v", err)
		}
		accept(key, datum)
	}
	if err := rows.Err(); err != nil {
		log.Fatalf("iterate CloudWatch metric datapoints: %v", err)
	}
}
