package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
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
	var req cwListMetricsFilter
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidParameterValue", "invalid request body", http.StatusBadRequest)
		return
	}
	metrics, next, refusal := cwListMetrics(req)
	if refusal != "" {
		AWSError(w, "InvalidParameterValue", refusal, http.StatusBadRequest)
		return
	}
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
	resp := map[string]any{"Metrics": out}
	if next != "" {
		resp["NextToken"] = next
	}
	sim.WriteJSON(w, http.StatusOK, resp)
}

type cwListMetricsFilter struct {
	Namespace  string `json:"Namespace"`
	MetricName string `json:"MetricName"`
	Dimensions []struct {
		Name  string `json:"Name"`
		Value string `json:"Value"`
	} `json:"Dimensions"`
	RecentlyActive string `json:"RecentlyActive"`
	NextToken      string `json:"NextToken"`
}

const cwListMetricsPage = 500

// cwListMetrics lists the metrics the filter matches, in key order, a page
// of 500 at a time: a dimension filter matches a metric that has the
// dimension, with its value when the filter gives one, whatever other
// dimensions it has, and PT3H keeps metrics with a datum in the last three
// hours. A refusal is the InvalidParameterValue message.
func cwListMetrics(f cwListMetricsFilter) (page []CWMetricDatum, next, refusal string) {
	if f.RecentlyActive != "" && f.RecentlyActive != "PT3H" {
		return nil, "", fmt.Sprintf("The value %s for parameter RecentlyActive is not valid.", f.RecentlyActive)
	}
	after := ""
	if f.NextToken != "" {
		decoded, err := base64.RawURLEncoding.DecodeString(f.NextToken)
		if err != nil {
			return nil, "", fmt.Sprintf("The value %s for parameter NextToken is not valid.", f.NextToken)
		}
		after = string(decoded)
	}
	activeSince := float64(time.Now().Add(-3 * time.Hour).Unix())
	last := ""
	for _, series := range cwMetrics.List() {
		if len(series) == 0 {
			continue
		}
		d := series[0]
		key := metricsKey(d.Namespace, d.MetricName, d.Dimensions)
		if key <= after || (f.Namespace != "" && d.Namespace != f.Namespace) || (f.MetricName != "" && d.MetricName != f.MetricName) {
			continue
		}
		if !cwDimensionsMatch(d.Dimensions, f) {
			continue
		}
		if f.RecentlyActive != "" && !slices.ContainsFunc(series, func(p CWMetricDatum) bool { return p.Timestamp >= activeSince }) {
			continue
		}
		if len(page) == cwListMetricsPage {
			return page, base64.RawURLEncoding.EncodeToString([]byte(last)), ""
		}
		page, last = append(page, d), key
	}
	return page, "", ""
}

func cwDimensionsMatch(dims []CWDimension, f cwListMetricsFilter) bool {
	for _, want := range f.Dimensions {
		if !slices.ContainsFunc(dims, func(d CWDimension) bool {
			return d.Name == want.Name && (want.Value == "" || d.Value == want.Value)
		}) {
			return false
		}
	}
	return true
}
