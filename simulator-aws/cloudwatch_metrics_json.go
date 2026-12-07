package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
)

// The awsJson deserializer trusts the JSON number type, so a bare 42 reads
// back as an int; CloudWatch returns Double statistics as 42.0.
func cwJSONStat(f float64) json.Number {
	s := strconv.FormatFloat(f, 'f', -1, 64)
	if !strings.Contains(s, ".") {
		s += ".0"
	}
	return json.Number(s)
}

// Current botocore sends CloudWatch over awsJson1.0 with x-amzn-query-mode:
// true. All three protocols share the cwMetrics store and helpers.

func registerCloudWatchMetricsJSON(r *AWSRouter) {
	r.Register("GraniteServiceVersion20100801.PutMetricData", handleCWJSONPutMetricData)
	r.Register("GraniteServiceVersion20100801.GetMetricStatistics", handleCWJSONGetMetricStatistics)
	r.Register("GraniteServiceVersion20100801.ListMetrics", handleCWJSONListMetrics)
}

func cwStoreDatum(datum CWMetricDatum) {
	key := metricsKey(datum.Namespace, datum.MetricName, datum.Dimensions)
	cwMetrics.Append(key, datum)
	cwDeliverMetricDatum(datum)
}

func handleCWJSONPutMetricData(w http.ResponseWriter, r *http.Request) {
	type item struct {
		putMetricItem
		Timestamp float64 `json:"Timestamp"`
	}
	var req struct {
		Namespace        string `json:"Namespace"`
		MetricData       []item `json:"MetricData"`
		EntityMetricData []struct {
			MetricData []item `json:"MetricData"`
		} `json:"EntityMetricData"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidParameterValue", "invalid request body", http.StatusBadRequest)
		return
	}
	at := func(it item) time.Time {
		if it.Timestamp == 0 {
			return time.Time{}
		}
		return time.Unix(int64(it.Timestamp), 0).UTC()
	}
	var items []cwMetricInput
	for _, it := range req.MetricData {
		items = append(items, it.input(at(it)))
	}
	for _, e := range req.EntityMetricData {
		for _, it := range e.MetricData {
			items = append(items, it.input(at(it)))
		}
	}
	if perr := cwIngestMetricData(req.Namespace, items); perr != nil {
		AWSError(w, perr.Code, perr.Message, http.StatusBadRequest)
		return
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{})
}

func handleCWJSONGetMetricStatistics(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Namespace          string        `json:"Namespace"`
		MetricName         string        `json:"MetricName"`
		Dimensions         []CWDimension `json:"Dimensions"`
		StartTime          float64       `json:"StartTime"`
		EndTime            float64       `json:"EndTime"`
		Period             int64         `json:"Period"`
		Statistics         []string      `json:"Statistics"`
		ExtendedStatistics []string      `json:"ExtendedStatistics"`
		Unit               string        `json:"Unit"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidParameterValue", "invalid request body", http.StatusBadRequest)
		return
	}
	points, perr := cwMetricStatistics(cwStatsRequest{
		Namespace: req.Namespace, MetricName: req.MetricName, Dimensions: req.Dimensions,
		Start: req.StartTime, End: req.EndTime, Period: req.Period,
		Statistics: req.Statistics, Extended: req.ExtendedStatistics, Unit: req.Unit,
	})
	if perr != nil {
		AWSError(w, perr.Code, perr.Message, http.StatusBadRequest)
		return
	}
	datapoints := make([]map[string]any, 0, len(points))
	for _, p := range points {
		dp := map[string]any{"Timestamp": float64(p.Timestamp), "Unit": p.Unit}
		for _, v := range p.Basic {
			dp[v.Name] = cwJSONStat(v.Value)
		}
		if len(p.Extended) > 0 {
			ext := map[string]any{}
			for _, v := range p.Extended {
				ext[v.Name] = cwJSONStat(v.Value)
			}
			dp["ExtendedStatistics"] = ext
		}
		datapoints = append(datapoints, dp)
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"Label":      req.MetricName,
		"Datapoints": datapoints,
	})
}

func handleCWJSONListMetrics(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Namespace  string `json:"Namespace"`
		MetricName string `json:"MetricName"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidParameterValue", "invalid request body", http.StatusBadRequest)
		return
	}

	type metricKey struct{ namespace, name, dims string }
	seen := map[metricKey]CWMetricDatum{}
	for _, series := range cwMetrics.List() {
		for _, d := range series {
			if req.Namespace != "" && d.Namespace != req.Namespace {
				continue
			}
			if req.MetricName != "" && d.MetricName != req.MetricName {
				continue
			}
			seen[metricKey{d.Namespace, d.MetricName, fmt.Sprintf("%v", d.Dimensions)}] = d
		}
	}
	metrics := make([]CWMetricDatum, 0, len(seen))
	for _, d := range seen {
		metrics = append(metrics, d)
	}
	sort.Slice(metrics, func(i, j int) bool {
		if metrics[i].Namespace != metrics[j].Namespace {
			return metrics[i].Namespace < metrics[j].Namespace
		}
		return metrics[i].MetricName < metrics[j].MetricName
	})

	out := make([]map[string]any, 0, len(metrics))
	for _, d := range metrics {
		dims := make([]map[string]string, 0, len(d.Dimensions))
		for _, dim := range d.Dimensions {
			dims = append(dims, map[string]string{"Name": dim.Name, "Value": dim.Value})
		}
		out = append(out, map[string]any{
			"Namespace":  d.Namespace,
			"MetricName": d.MetricName,
			"Dimensions": dims,
		})
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{"Metrics": out})
}
