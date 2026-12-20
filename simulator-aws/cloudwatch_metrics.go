package main

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"net/http"
	"sort"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/metricstat"
	"github.com/fxamacker/cbor/v2"
	"github.com/rs/zerolog"
)

// rpc-v2-cbor timestamps are CBOR tag 1 (epoch); the SDK rejects a bare
// integer.
var cwEncMode, _ = cbor.EncOptions{Time: cbor.TimeUnixDynamic, TimeTag: cbor.EncTagRequired}.EncMode()

// The SDK gzip-compresses PutMetricData and may compress GetMetricData.
func cwReadBody(r *http.Request) ([]byte, error) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, err
	}
	return cwDecompress(body)
}

func cwDecompress(body []byte) ([]byte, error) {
	if len(body) >= 2 && body[0] == 0x1f && body[1] == 0x8b {
		gz, err := gzip.NewReader(bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		defer func() { _ = gz.Close() }()
		return io.ReadAll(gz)
	}
	return body, nil
}

type CWMetricDatum struct {
	Namespace  string        `json:"namespace" cbor:"Namespace"`
	MetricName string        `json:"metricName" cbor:"MetricName"`
	Dimensions []CWDimension `json:"dimensions,omitempty" cbor:"Dimensions,omitempty"`
	Value      float64       `json:"value" cbor:"Value"`
	Timestamp  float64       `json:"timestamp" cbor:"Timestamp"`
	Unit       string        `json:"unit,omitempty" cbor:"Unit,omitempty"`
	// Weight is how many times Value occurred; zero means once.
	Weight float64 `json:"weight,omitempty" cbor:"-"`
	// StatisticValues replaces Value for a datum published as a statistic set.
	StatisticValues *metricstat.Set `json:"statisticValues,omitempty" cbor:"-"`
}

func (d CWMetricDatum) weight() float64 {
	if d.Weight == 0 {
		return 1
	}
	return d.Weight
}

type CWDimension struct {
	Name  string `json:"Name" cbor:"Name"`
	Value string `json:"Value" cbor:"Value"`
}

var (
	cwMetrics    *cwMetricStore
	cwEvalLogger zerolog.Logger
)

func registerCloudWatchMetrics(srv *sim.Server, startBackgroundEvaluator bool) {
	cwEvalLogger = srv.Logger()
	cwMetrics = newCWMetricStore(srv.DB())
	cwAlarms = sim.MakeStore[CWAlarm](srv.DB(), "cw_alarms")
	cwCompositeAlarms = sim.MakeStore[CWCompositeAlarm](srv.DB(), "cw_composite_alarms")
	cwAlarmHistory = sim.MakeStore[[]CWAlarmHistoryItem](srv.DB(), "cw_alarm_history")
	cwMetricStreams = sim.MakeStore[CWMetricStream](srv.DB(), "cw_metric_streams")
	cwAnomalyDetectors = sim.MakeStore[CWAnomalyDetector](srv.DB(), "cw_anomaly_detectors")
	cwInsightRules = sim.MakeStore[CWInsightRule](srv.DB(), "cw_insight_rules")
	cwAlarmMuteRules = sim.MakeStore[CWAlarmMuteRule](srv.DB(), "cw_alarm_mute_rules")
	cwDashboards = sim.MakeStore[CWDashboard](srv.DB(), "cw_dashboards")
	cwLogAlarms = sim.MakeStore[CWLogAlarm](srv.DB(), "cw_log_alarms")
	cwMetricQueryDefinitions = sim.MakeStore[CWMetricQueryDefinition](srv.DB(), "cw_metric_query_definitions")

	// Smithy RPCv2 CBOR routes by URL path.
	cwCBOR(srv, "GetMetricData", handleCWGetMetricData)
	cwCBOR(srv, "PutMetricData", handleCWPutMetricData)
	registerCloudWatchAlarmsCBOR(srv)
	registerCloudWatchLogAlarmsCBOR(srv)
	registerCloudWatchAlarmOpsCBOR(srv)
	registerCloudWatchMetricStreamsCBOR(srv)
	registerCloudWatchAnomalyInsightCBOR(srv)
	registerCloudWatchMiscCBOR(srv)
	registerCloudWatchDashboardsCBOR(srv)

	if startBackgroundEvaluator {
		startCWAlarmEvaluator(srv)
		startCWAnomalyTrainer(srv)
	}
}

type getMetricDataRequest struct {
	StartTime         time.Time           `cbor:"StartTime"`
	EndTime           time.Time           `cbor:"EndTime"`
	ScanBy            string              `cbor:"ScanBy"`
	MetricDataQueries []CWMetricDataQuery `cbor:"MetricDataQueries"`
	MaxDatapoints     int                 `cbor:"MaxDatapoints"`
	NextToken         string              `cbor:"NextToken"`
	LabelOptions      struct {
		Timezone string `cbor:"Timezone"`
	} `cbor:"LabelOptions"`
}

type metricDataResult struct {
	Id         string              `cbor:"Id"`
	Label      string              `cbor:"Label,omitempty"`
	StatusCode string              `cbor:"StatusCode"`
	Messages   []cborMetricMessage `cbor:"Messages,omitempty"`
	Values     []float64           `cbor:"Values"`
	Timestamps []time.Time         `cbor:"Timestamps"`
}

type cborMetricMessage struct {
	Code  string `cbor:"Code"`
	Value string `cbor:"Value"`
}

func handleCWGetMetricData(w http.ResponseWriter, r *http.Request) {
	raw, err := cwReadBody(r)
	if err != nil {
		cwWriteCBORError(w, "InvalidParameterValue", "Invalid request body", http.StatusBadRequest)
		return
	}
	var req getMetricDataRequest
	if err := cbor.Unmarshal(raw, &req); err != nil {
		cwWriteCBORError(w, "InvalidParameterValue", "Invalid CBOR request", http.StatusBadRequest)
		return
	}
	page, failure := cwGetMetricData(sim.LifetimeContext(r.Context()), cwGetMetricDataInput{
		Queries: req.MetricDataQueries, Start: req.StartTime, End: req.EndTime, ScanBy: req.ScanBy,
		MaxDatapoints: req.MaxDatapoints, NextToken: req.NextToken, Timezone: req.LabelOptions.Timezone,
	})
	if failure != nil {
		cwWriteCBORError(w, failure.code, failure.message, http.StatusBadRequest)
		return
	}
	results := make([]metricDataResult, 0, len(page.Results))
	for _, o := range page.Results {
		res := metricDataResult{Id: o.Id, Label: o.Label, StatusCode: o.StatusCode, Values: o.Values, Timestamps: o.Timestamps}
		for _, m := range o.Messages {
			res.Messages = append(res.Messages, cborMetricMessage(m))
		}
		results = append(results, res)
	}
	answer := map[string]any{"MetricDataResults": results}
	if page.NextToken != "" {
		answer["NextToken"] = page.NextToken
	}
	data, err := cwEncMode.Marshal(answer)
	if err != nil {
		cwWriteCBORError(w, "InternalFailure", "Failed to encode response", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/cbor")
	w.Header().Set("Smithy-Protocol", "rpc-v2-cbor")
	w.WriteHeader(http.StatusOK)
	w.Write(data)
}

// cwApplyStat computes a basic statistic over plain values, each observed
// once.
func cwApplyStat(stat string, vals []float64) float64 {
	var p metricstat.Period
	for _, v := range vals {
		p.Add(v, 1)
	}
	v, _ := cwStatistic{name: stat, kind: stat}.of(&p)
	return v
}

type putMetricItem struct {
	MetricName        string               `cbor:"MetricName" json:"MetricName"`
	Dimensions        []CWDimension        `cbor:"Dimensions,omitempty" json:"Dimensions"`
	Value             *float64             `cbor:"Value" json:"Value"`
	StatisticValues   *cwStatisticSetInput `cbor:"StatisticValues" json:"StatisticValues"`
	Values            []float64            `cbor:"Values" json:"Values"`
	Counts            []float64            `cbor:"Counts" json:"Counts"`
	Unit              string               `cbor:"Unit,omitempty" json:"Unit"`
	StorageResolution *int64               `cbor:"StorageResolution" json:"StorageResolution"`
}

func (it putMetricItem) input(ts time.Time) cwMetricInput {
	return cwMetricInput{MetricName: it.MetricName, Dimensions: it.Dimensions, Timestamp: ts, Unit: it.Unit,
		Value: it.Value, StatisticValues: it.StatisticValues, Values: it.Values, Counts: it.Counts,
		StorageResolution: it.StorageResolution}
}

type putMetricItemCBOR struct {
	putMetricItem
	Timestamp time.Time `cbor:"Timestamp"`
}

func handleCWPutMetricData(w http.ResponseWriter, r *http.Request) {
	raw, err := cwReadBody(r)
	if err != nil {
		cwWriteCBORError(w, "InvalidParameterValue", "Invalid request body", http.StatusBadRequest)
		return
	}
	var req struct {
		Namespace        string              `cbor:"Namespace"`
		MetricData       []putMetricItemCBOR `cbor:"MetricData"`
		EntityMetricData []struct {
			MetricData []putMetricItemCBOR `cbor:"MetricData"`
		} `cbor:"EntityMetricData"`
	}
	if err := cbor.Unmarshal(raw, &req); err != nil {
		cwWriteCBORError(w, "InvalidParameterValue", "Invalid CBOR request", http.StatusBadRequest)
		return
	}
	var items []cwMetricInput
	for _, it := range req.MetricData {
		items = append(items, it.input(it.Timestamp))
	}
	for _, e := range req.EntityMetricData {
		for _, it := range e.MetricData {
			items = append(items, it.input(it.Timestamp))
		}
	}
	if perr := cwIngestMetricData(req.Namespace, items); perr != nil {
		cwWriteCBORError(w, perr.Code, perr.Message, http.StatusBadRequest)
		return
	}

	data, _ := cbor.Marshal(map[string]any{})
	w.Header().Set("Content-Type", "application/cbor")
	w.Header().Set("Smithy-Protocol", "rpc-v2-cbor")
	w.WriteHeader(http.StatusOK)
	w.Write(data)
}

// metricsKey identifies a metric by its namespace, name and dimension set; the
// set is unordered, as CloudWatch treats it.
func metricsKey(namespace, metricName string, dims []CWDimension) string {
	key := namespace + "/" + metricName
	sorted := append([]CWDimension(nil), dims...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Name < sorted[j].Name })
	for _, d := range sorted {
		key += fmt.Sprintf("/%s=%s", d.Name, d.Value)
	}
	return key
}
