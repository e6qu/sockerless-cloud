package main

import (
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// apigwv2Recorder notes the status and length of the reply a stage writes,
// which its access log and metrics report.
type apigwv2Recorder struct {
	http.ResponseWriter
	status int
	length int64
}

func (r *apigwv2Recorder) WriteHeader(status int) {
	if r.status == 0 {
		r.status = status
	}
	r.ResponseWriter.WriteHeader(status)
}

func (r *apigwv2Recorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	n, err := r.ResponseWriter.Write(b)
	r.length += int64(n)
	return n, err
}

// apigwv2Observe writes the stage's access log line and publishes its
// metrics once the reply is written. http-api-monitor says API Gateway may
// write neither for a 413, so the simulator writes neither.
func apigwv2Observe(x *apigwv2Execution, rec *apigwv2Recorder) {
	if x.stage.StageName == "" {
		return
	}
	x.status = rec.status
	x.responseLength = rec.length
	x.responseLatency = time.Since(x.began).Milliseconds()
	if x.status == http.StatusRequestEntityTooLarge {
		return
	}
	apigwv2WriteAccessLog(x)
	apigwv2PublishMetrics(x)
}

var apigwv2ContextToken = regexp.MustCompile(`\$context\.[A-Za-z0-9_]+(?:\.[A-Za-z0-9_]+)*`)

// apigwv2RenderAccessLog replaces each $context variable of the format with
// its value, and with "-" where the request gave it none.
func apigwv2RenderAccessLog(x *apigwv2Execution, format string) string {
	return apigwv2ContextToken.ReplaceAllStringFunc(format, func(token string) string {
		name := strings.TrimPrefix(token, "$context.")
		if v, ok := apigwv2ContextValue(x, name); ok && v != "" {
			return v
		}
		return "-"
	})
}

// apigwv2LogGroupName reads the log group of an access log destination
// ARN, arn:aws:logs:region:account-id:log-group:name, with or without the
// trailing :* the console adds; a group of another account or Region gets
// nothing.
func apigwv2LogGroupName(arn string) (string, bool) {
	parts := strings.SplitN(arn, ":", 7)
	if len(parts) < 7 || parts[2] != "logs" || parts[3] != awsRegion() || parts[4] != awsAccountID() || parts[5] != "log-group" {
		return "", false
	}
	return strings.TrimSuffix(parts[6], ":*"), true
}

var apigwv2AccessLogMu sync.Mutex

func apigwv2WriteAccessLog(x *apigwv2Execution) {
	settings := x.stage.AccessLogSettings
	if settings == nil || settings.DestinationArn == "" || settings.Format == "" {
		return
	}
	apigwDeliverAccessLog(settings.DestinationArn, x.apiID()+"_"+x.stage.StageName, x.requestTime, apigwv2RenderAccessLog(x, settings.Format))
}

// apigwDeliverAccessLog appends an access log line to the stage's stream
// of the log group a destination ARN names, when that group exists.
func apigwDeliverAccessLog(destinationArn, stream string, at time.Time, line string) {
	group, ok := apigwv2LogGroupName(destinationArn)
	if !ok {
		return
	}
	apigwv2AccessLogMu.Lock()
	defer apigwv2AccessLogMu.Unlock()
	if _, exists := cwLogGroups.Get(group); !exists {
		return
	}
	cwEnsureLogStream(group, stream)
	cwAppendLogEvents(cwEventsKey(group, stream), []CWLogEvent{{Timestamp: at.UnixMilli(), Message: line, IngestionTime: time.Now().UnixMilli()}}, nil)
}

// apigwv2PublishMetrics publishes the http-api-metrics metrics under the
// ApiId and ApiId, Stage dimensions, and under ApiId, Method, Resource,
// Stage when the route's detailed metrics are on.
func apigwv2PublishMetrics(x *apigwv2Execution) {
	apiID, stage := x.apiID(), x.stage.StageName
	dimensions := [][]CWDimension{
		{{Name: "ApiId", Value: apiID}},
		{{Name: "ApiId", Value: apiID}, {Name: "Stage", Value: stage}},
	}
	if apigwv2DetailedMetrics(x) {
		method, resource := apigwv2RouteMethodResource(x.route.RouteKey)
		dimensions = append(dimensions, []CWDimension{
			{Name: "ApiId", Value: apiID}, {Name: "Method", Value: method},
			{Name: "Resource", Value: resource}, {Name: "Stage", Value: stage},
		})
	}
	type metric struct {
		name, unit string
		value      float64
	}
	clientError, serverError := 0.0, 0.0
	switch {
	case x.status >= 500:
		serverError = 1
	case x.status >= 400:
		clientError = 1
	}
	metrics := []metric{
		{"Count", "Count", 1},
		{"4xx", "Count", clientError},
		{"5xx", "Count", serverError},
		{"Latency", "Milliseconds", float64(x.responseLatency)},
		{"DataProcessed", "Bytes", float64(x.dataProcessed())},
	}
	if x.integrationCalled {
		metrics = append(metrics, metric{"IntegrationLatency", "Milliseconds", float64(x.integrationLatency)})
	}
	at := float64(x.requestTime.Unix())
	for _, dims := range dimensions {
		for _, m := range metrics {
			cwStoreDatum(CWMetricDatum{Namespace: "AWS/ApiGateway", MetricName: m.name, Dimensions: dims, Value: m.value, Timestamp: at, Unit: m.unit})
		}
	}
}

func apigwv2DetailedMetrics(x *apigwv2Execution) bool {
	if settings, ok := x.stage.RouteSettings[x.route.RouteKey]; ok && settings.DetailedMetricsEnabled {
		return true
	}
	return x.stage.DefaultRouteSettings != nil && x.stage.DefaultRouteSettings.DetailedMetricsEnabled
}

// apigwv2RouteMethodResource splits a route key into the Method and
// Resource dimensions; the $default route is both.
func apigwv2RouteMethodResource(routeKey string) (string, string) {
	method, resource, ok := strings.Cut(routeKey, " ")
	if !ok {
		return routeKey, routeKey
	}
	return method, resource
}

func (x *apigwv2Execution) dataProcessed() int64 {
	return int64(len(x.body)) + x.responseLength
}

func apigwv2StatusString(status int) (string, bool) {
	if status == 0 {
		return "", false
	}
	return strconv.Itoa(status), true
}
