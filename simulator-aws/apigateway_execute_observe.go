package main

import (
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// apigwStageMethodSetting is the stage method setting that governs the
// request's method: its own entry, else the stage's */* default.
func apigwStageMethodSetting(x *apigwExecution) (APIGWMethodSetting, bool) {
	own := strings.Trim(x.resourcePath, "/") + "/" + x.httpMethod
	for key, m := range x.settings {
		if apigwMethodSettingPath(key) == own {
			return m, true
		}
	}
	m, ok := x.settings["*/*"]
	return m, ok
}

// apigwObserve writes the stage's access and execution logs and publishes
// its metrics once the reply is written.
func apigwObserve(x *apigwExecution, rec *apigwv2Recorder) {
	x.status, x.responseLength = rec.status, rec.length
	x.responseLatency = time.Since(x.trace.Start()).Milliseconds()
	if apigwAccountMayLog() {
		apigwWriteAccessLog(x)
		apigwWriteExecutionLog(x)
	}
	apigwPublishMetrics(x)
}

// apigwAccountMayLog reports whether the account names the role that
// set-up-logging requires API Gateway to write CloudWatch Logs with.
func apigwAccountMayLog() bool {
	account, ok := apigwAccount.Get("account")
	if !ok || account.CloudwatchRoleArn == "" {
		return false
	}
	_, ok = iamRoleByArn(account.CloudwatchRoleArn)
	return ok
}

// apigwAccessLogValue is one access logging $context variable, from
// api-gateway-variables-for-access-logging.
func apigwAccessLogValue(x *apigwExecution, name string) (string, bool) {
	switch name {
	case "status":
		return apigwv2StatusString(x.status)
	case "responseLength":
		return strconv.FormatInt(x.responseLength, 10), true
	case "responseLatency":
		return strconv.FormatInt(x.responseLatency, 10), true
	case "integrationLatency", "integration.latency":
		if !x.integrationCalled {
			return "", false
		}
		return strconv.FormatInt(x.integrationLatency, 10), true
	case "integration.status":
		if !x.integrationCalled {
			return "", false
		}
		return apigwv2StatusString(x.integration.Status)
	case "integrationStatus", "integration.integrationStatus":
		if !x.integrationCalled || x.method.MethodIntegration.Type != "AWS_PROXY" {
			return "", false
		}
		return apigwv2StatusString(x.integrationCallStatus)
	case "error.message":
		if x.refusal == nil {
			return "", false
		}
		return x.refusal.Message, true
	case "error.messageString":
		if x.refusal == nil {
			return "", false
		}
		return apigwJSONString(x.refusal.Message), true
	case "error.responseType":
		if x.refusal == nil {
			return "", false
		}
		return x.refusal.Kind, true
	case "error.validationErrorString":
		return x.validationError, x.validationError != ""
	case "endpointType":
		if x.api.EndpointConfiguration == nil || len(x.api.EndpointConfiguration.Types) == 0 {
			return "", false
		}
		return x.api.EndpointConfiguration.Types[0], true
	}
	return apigwContextValue(x, name)
}

// apigwRenderAccessLog replaces each $context variable of the format with
// its value, and with "-" where the request gave it none.
func apigwRenderAccessLog(x *apigwExecution, format string) string {
	return apigwv2ContextToken.ReplaceAllStringFunc(format, func(token string) string {
		if v, ok := apigwAccessLogValue(x, strings.TrimPrefix(token, "$context.")); ok && v != "" {
			return v
		}
		return "-"
	})
}

// apigwWriteAccessLog writes the stage's access log line to its log group
// or Amazon Data Firehose stream.
func apigwWriteAccessLog(x *apigwExecution) {
	settings := x.stageAccessLog
	if settings == nil || settings.DestinationArn == "" || settings.Format == "" {
		return
	}
	line := apigwRenderAccessLog(x, settings.Format)
	if strings.HasPrefix(settings.DestinationArn, "arn:aws:firehose:") {
		_, _ = firehosePutServiceRecord(settings.DestinationArn, []byte(line+"\n"))
		return
	}
	group, ok := apigwv2LogGroupName(settings.DestinationArn)
	if !ok {
		return
	}
	apigwv2AccessLogMu.Lock()
	defer apigwv2AccessLogMu.Unlock()
	if _, exists := cwLogGroups.Get(group); !exists {
		return
	}
	stream := x.api.Id + "_" + x.stage
	cwEnsureLogStream(group, stream)
	cwAppendLogEvents(cwEventsKey(group, stream), []CWLogEvent{{Timestamp: x.requestTime.UnixMilli(), Message: line, IngestionTime: time.Now().UnixMilli()}}, nil)
}

// apigwExecutionLogMax is where rest-api-execution-logging truncates a
// standard execution log event.
const apigwExecutionLogMax = 1024

// apigwDataTraceLines are the execution log lines that carry request and
// response data, which only a method setting's dataTrace writes.
var apigwDataTraceLines = []string{
	"Method request headers:", "Method request body before transformations:",
	"Endpoint request headers:", "Endpoint request body after transformations:",
	"Endpoint response headers:", "Endpoint response body before transformations:",
	"Method response body after transformations:", "Method response headers:",
}

// apigwWriteExecutionLog writes the request's execution trace to the
// API-Gateway-Execution-Logs_{rest-api-id}/{stage_name} log group the
// method's loggingLevel turns on: every request at INFO, a request that
// failed at ERROR.
func apigwWriteExecutionLog(x *apigwExecution) {
	setting, ok := apigwStageMethodSetting(x)
	if !ok || (setting.LoggingLevel != "INFO" && setting.LoggingLevel != "ERROR") {
		return
	}
	if setting.LoggingLevel == "ERROR" && x.status < 400 {
		return
	}
	lines := []apigwLogLine{
		{x.trace.Start(), "Extended Request Id: " + x.extendedID},
		{x.trace.Start(), fmt.Sprintf("Verifying Usage Plan for request: %s. API Key: %s API Stage: %s/%s", x.requestID, apigwRedactedKey(x), x.api.Id, x.stage)},
		{x.trace.Start(), "Starting execution for request: " + x.requestID},
		{x.trace.Start(), fmt.Sprintf("HTTP Method: %s, Resource Path: %s", x.httpMethod, x.path)},
	}
	for _, e := range x.trace.Entries() {
		if !setting.DataTraceEnabled && apigwIsDataTraceLine(e.Message) {
			continue
		}
		lines = append(lines, apigwLogLine{e.At, e.Message})
	}
	if x.refusal == nil {
		lines = append(lines, apigwLogLine{time.Now(), "Successfully completed execution"})
	}
	lines = append(lines, apigwLogLine{time.Now(), fmt.Sprintf("Method completed with status: %d", x.status)})

	group := "API-Gateway-Execution-Logs_" + x.api.Id + "/" + x.stage
	sum := md5.Sum([]byte(x.api.Id + "/" + x.stage))
	stream := hex.EncodeToString(sum[:])
	events := make([]CWLogEvent, 0, len(lines))
	now := time.Now().UnixMilli()
	for _, l := range lines {
		message := "(" + x.requestID + ") " + l.message
		if len(message) > apigwExecutionLogMax {
			message = message[:apigwExecutionLogMax]
		}
		events = append(events, CWLogEvent{Timestamp: l.at.UnixMilli(), Message: message, IngestionTime: now})
	}
	apigwv2AccessLogMu.Lock()
	defer apigwv2AccessLogMu.Unlock()
	cwEnsureLogStream(group, stream)
	cwAppendLogEvents(cwEventsKey(group, stream), events, nil)
}

type apigwLogLine struct {
	at      time.Time
	message string
}

func apigwIsDataTraceLine(message string) bool {
	for _, prefix := range apigwDataTraceLines {
		if strings.HasPrefix(message, prefix) {
			return true
		}
	}
	return false
}

// apigwRedactedKey is the API key as execution logs show it, with all but
// its last four characters masked.
func apigwRedactedKey(x *apigwExecution) string {
	if x.apiKey == nil || len(x.apiKey.Value) < 4 {
		return ""
	}
	return strings.Repeat("*", len(x.apiKey.Value)-4) + x.apiKey.Value[len(x.apiKey.Value)-4:]
}

// apigwMetricAPIName is the ApiName dimension: the API's name without its
// non-ASCII characters, or its ID when none remain.
func apigwMetricAPIName(api APIGWRestApi) string {
	name := strings.Map(func(r rune) rune {
		if r > unicode.MaxASCII {
			return -1
		}
		return r
	}, api.Name)
	if name == "" {
		return api.Id
	}
	return name
}

// apigwPublishMetrics publishes the api-gateway-metrics-and-dimensions
// metrics under ApiName and ApiName, Stage, and under ApiName, Method,
// Resource, Stage when the method's detailed metrics are on.
func apigwPublishMetrics(x *apigwExecution) {
	name := apigwMetricAPIName(x.api)
	dimensions := [][]CWDimension{
		{{Name: "ApiName", Value: name}},
		{{Name: "ApiName", Value: name}, {Name: "Stage", Value: x.stage}},
	}
	if setting, ok := apigwStageMethodSetting(x); ok && setting.MetricsEnabled && x.resourcePath != "" {
		dimensions = append(dimensions, []CWDimension{
			{Name: "ApiName", Value: name}, {Name: "Method", Value: x.httpMethod},
			{Name: "Resource", Value: x.resourcePath}, {Name: "Stage", Value: x.stage},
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
		{"4XXError", "Count", clientError},
		{"5XXError", "Count", serverError},
		{"Latency", "Milliseconds", float64(x.responseLatency)},
	}
	if x.integrationCalled {
		metrics = append(metrics, metric{"IntegrationLatency", "Milliseconds", float64(x.integrationLatency)})
	}
	if x.cacheHit || x.cacheKey != "" {
		hit := 0.0
		if x.cacheHit {
			hit = 1
		}
		metrics = append(metrics, metric{"CacheHitCount", "Count", hit}, metric{"CacheMissCount", "Count", 1 - hit})
	}
	at := float64(x.requestTime.Unix())
	for _, dims := range dimensions {
		for _, m := range metrics {
			cwStoreDatum(CWMetricDatum{Namespace: "AWS/ApiGateway", MetricName: m.name, Dimensions: dims, Value: m.value, Timestamp: at, Unit: m.unit})
		}
	}
}
