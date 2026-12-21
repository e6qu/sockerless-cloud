package main

import (
	"net/http"
	"strconv"
	"strings"
	"time"
)

// apigwWSObserve writes a WebSocket event's access log line and publishes
// its metrics. websocket-api-logging sends a stage's logging set-up to
// set-up-access-logging, which needs the account's CloudWatch Logs role.
func apigwWSObserve(e *apigwWSEvent) {
	c := e.conn
	if settings := c.stage.AccessLogSettings; settings != nil && settings.DestinationArn != "" && settings.Format != "" && apigwAccountMayLog() {
		line := apigwv2ContextToken.ReplaceAllStringFunc(settings.Format, func(token string) string {
			if v, ok := apigwWSContextValue(e, strings.TrimPrefix(token, "$context.")); ok && v != "" {
				return v
			}
			return "-"
		})
		apigwDeliverAccessLog(settings.DestinationArn, c.apiID()+"_"+c.stage.StageName, e.requestTime, line)
	}
	apigwWSPublishMetrics(e)
}

// apigwWSContextValue reads one of the $context variables
// websocket-api-logging lists.
func apigwWSContextValue(e *apigwWSEvent, name string) (string, bool) {
	c := e.conn
	if name == "authorizer.principalId" {
		return c.principalID, c.principalID != ""
	}
	if key, ok := strings.CutPrefix(name, "authorizer."); ok {
		v, ok := c.authorizer[key]
		if !ok {
			return "", false
		}
		return apigwv2ClaimString(v), true
	}
	if field, ok := strings.CutPrefix(name, "identity."); ok {
		switch field {
		case "sourceIp":
			return c.sourceIP, true
		case "userAgent":
			return c.userAgent, true
		case "apiKey":
			if c.apiKey == nil {
				return "", false
			}
			return c.apiKey.Value, true
		case "apiKeyId":
			if c.apiKey == nil {
				return "", false
			}
			return c.apiKey.Id, true
		}
		if c.iam == nil {
			return "", false
		}
		switch field {
		case "accountId":
			return c.iam.AccountID, true
		case "caller":
			return c.iam.CallerID, true
		case "user":
			return c.iam.UserID, true
		case "userArn":
			return c.iam.UserArn, true
		}
		return "", false
	}
	switch name {
	case "apiId":
		return c.apiID(), true
	case "connectedAt":
		return strconv.FormatInt(c.connectedAt.UnixMilli(), 10), true
	case "connectionId":
		return c.id, true
	case "domainName":
		return c.domainName, true
	case "eventType":
		return e.eventType, true
	case "extendedRequestId", "requestId":
		return e.requestID, true
	case "messageId":
		return e.messageID, e.messageID != ""
	case "requestTime":
		return e.requestTime.Format("02/Jan/2006:15:04:05 -0700"), true
	case "requestTimeEpoch":
		return strconv.FormatInt(e.requestTime.UnixMilli(), 10), true
	case "routeKey":
		return e.route.RouteKey, true
	case "stage":
		return c.stage.StageName, true
	case "status":
		return apigwv2StatusString(e.status)
	case "integration.error":
		if e.integrationErr == nil {
			return "", false
		}
		return e.integrationErr.Error(), true
	case "integration.status", "integration.integrationStatus":
		if !e.integrationCalled {
			return "", false
		}
		return apigwv2StatusString(e.integrationStatus)
	case "integrationLatency", "integration.latency":
		if !e.integrationCalled {
			return "", false
		}
		return strconv.FormatInt(e.integrationLatency, 10), true
	case "error.message":
		if e.refusal == nil {
			return "", false
		}
		return e.refusal.Message, true
	case "error.messageString":
		if e.refusal == nil {
			return "", false
		}
		return strconv.Quote(e.refusal.Message), true
	case "error.validationErrorString":
		return e.validationError, e.validationError != ""
	case "error.responseType":
		if e.refusal == nil {
			return "", false
		}
		return e.refusal.Kind, e.refusal.Kind != ""
	}
	return "", false
}

// apigwWSPublishMetrics publishes the apigateway-websocket-api-logging
// metrics of one event under ApiId and ApiId, Stage, and under ApiId,
// Method, Resource, Stage when the route's detailed metrics are on.
func apigwWSPublishMetrics(e *apigwWSEvent) {
	c := e.conn
	apiID, stage := c.apiID(), c.stage.StageName
	dimensions := [][]CWDimension{
		{{Name: "ApiId", Value: apiID}},
		{{Name: "ApiId", Value: apiID}, {Name: "Stage", Value: stage}},
	}
	if apigwv2DetailedMetrics(&apigwv2Execution{stage: c.stage, route: e.route}) {
		method, resource := apigwv2RouteMethodResource(e.route.RouteKey)
		dimensions = append(dimensions, []CWDimension{
			{Name: "ApiId", Value: apiID}, {Name: "Method", Value: method},
			{Name: "Resource", Value: resource}, {Name: "Stage", Value: stage},
		})
	}
	flag := func(b bool) float64 {
		if b {
			return 1
		}
		return 0
	}
	type metric struct {
		name, unit string
		value      float64
	}
	metrics := []metric{
		{"ClientError", "Count", flag(e.clientError)},
		{"ExecutionError", "Count", flag(e.integrationCalled && e.integrationErr != nil)},
		{"IntegrationError", "Count", flag(e.integrationCalled && e.integrationErr == nil && e.integrationStatus >= http.StatusBadRequest)},
	}
	if e.eventType == "CONNECT" && e.integrationCalled {
		metrics = append(metrics, metric{"ConnectCount", "Count", 1})
	}
	if messages := flag(e.reply != nil) + flag(e.eventType == "MESSAGE"); messages > 0 {
		metrics = append(metrics, metric{"MessageCount", "Count", messages})
	}
	if e.integrationCalled && e.integrationType != "MOCK" {
		metrics = append(metrics, metric{"IntegrationLatency", "Milliseconds", float64(e.integrationLatency)})
	}
	at := float64(e.requestTime.Unix())
	for _, dims := range dimensions {
		for _, m := range metrics {
			cwStoreDatum(CWMetricDatum{Namespace: "AWS/ApiGateway", MetricName: m.name, Dimensions: dims, Value: m.value, Timestamp: at, Unit: m.unit})
		}
	}
}

// apigwWSCountCallback publishes the MessageCount of a message a backend
// sends a client through @connections, which no route carries.
func apigwWSCountCallback(c *apigwWSConnection) {
	apiID, at := c.apiID(), float64(time.Now().Unix())
	for _, dims := range [][]CWDimension{
		{{Name: "ApiId", Value: apiID}},
		{{Name: "ApiId", Value: apiID}, {Name: "Stage", Value: c.stage.StageName}},
	} {
		cwStoreDatum(CWMetricDatum{Namespace: "AWS/ApiGateway", MetricName: "MessageCount", Dimensions: dims, Value: 1, Timestamp: at, Unit: "Count"})
	}
}
