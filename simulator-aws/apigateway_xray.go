package main

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	sim "github.com/e6qu/sockerless-cloud/sim"
)

// apigwXRay is a REST API request's place in an X-Ray trace.
// xray-services-apigateway: the stage adds a tracing header to every request
// without one, samples by the account's rules when active tracing is on, and
// records a segment for a sampled request even with tracing off.
type apigwXRay struct {
	traceID string
	// upstream is the incoming header's Parent and its fields X-Ray does not
	// read, which pass through to the integration.
	upstreamParent string
	passThrough    []string
	decided        bool
	sampled        bool
	ruleName       string

	segmentID, subsegmentID string
	start                   time.Time
	integrationStart        time.Time
	integrationEnd          time.Time
}

func apigwNewTraceID(now time.Time) string {
	return fmt.Sprintf("1-%08x-%s", now.Unix(), sim.RandomHex(24))
}

func apigwStageARN(apiID, stage string) string {
	return awsARNOf("apigateway", awsRegion(), "", "/restapis/"+apiID+"/stages/"+stage)
}

// apigwStartTrace reads the incoming X-Amzn-Trace-Id, makes the stage's
// sampling decision, and sets the header the integration receives.
func apigwStartTrace(x *apigwExecution, tracingEnabled bool) {
	t := &apigwXRay{start: x.requestTime, segmentID: sim.RandomHex(16), subsegmentID: sim.RandomHex(16)}
	for _, field := range strings.Split(x.header.Get("X-Amzn-Trace-Id"), ";") {
		name, value, _ := strings.Cut(strings.TrimSpace(field), "=")
		switch name {
		case "":
		case "Root":
			if xrayTraceIDPattern.MatchString(value) {
				t.traceID = value
			}
		case "Parent":
			t.upstreamParent = value
		case "Sampled":
			switch value {
			case "1":
				t.decided, t.sampled = true, true
			case "0":
				t.decided = true
			}
		default:
			t.passThrough = append(t.passThrough, strings.TrimSpace(field))
		}
	}
	if t.traceID == "" {
		t.traceID = apigwNewTraceID(x.requestTime)
	}
	if !t.decided && tracingEnabled {
		attributes := map[string]string{}
		for k, v := range x.header {
			if len(v) > 0 {
				attributes[strings.ToLower(k)] = v[0]
			}
		}
		t.ruleName, t.sampled = xrayStageSampler.decide(xraySamplingRequest{
			serviceName: x.api.Name + "/" + x.stage, serviceType: "AWS::APIGateway::Stage",
			host: x.domainName, method: x.httpMethod, urlPath: x.requestPath,
			resourceARN: apigwStageARN(x.api.Id, x.stage), attributes: attributes,
		}, time.Now())
		t.decided = true
	}
	x.xray = t
	x.header.Set("X-Amzn-Trace-Id", t.downstreamHeader())
}

// downstreamHeader names the integration's subsegment as the parent of a
// sampled request and carries the sampling decision downstream.
func (t *apigwXRay) downstreamHeader() string {
	fields := []string{"Root=" + t.traceID}
	switch {
	case t.sampled:
		fields = append(fields, "Parent="+t.subsegmentID, "Sampled=1")
	case t.decided:
		if t.upstreamParent != "" {
			fields = append(fields, "Parent="+t.upstreamParent)
		}
		fields = append(fields, "Sampled=0")
	case t.upstreamParent != "":
		fields = append(fields, "Parent="+t.upstreamParent)
	}
	return strings.Join(append(fields, t.passThrough...), ";")
}

// apigwRecordSegment sends a sampled request's segment to X-Ray in the shape
// apigateway-understanding-xray-traces shows.
func apigwRecordSegment(x *apigwExecution) {
	t := x.xray
	if t == nil || !t.sampled {
		return
	}
	end := time.Now()
	requestURL := "https://" + x.domainName + x.requestPath
	if x.rawQuery != "" {
		requestURL += "?" + x.rawQuery
	}
	awsBlock := map[string]any{
		"api_gateway": map[string]any{
			"account_id": awsAccountID(), "rest_api_id": x.api.Id, "stage": x.stage, "request_id": x.requestID,
		},
	}
	if t.ruleName != "" {
		awsBlock["xray"] = map[string]any{"sampling_rule_name": t.ruleName}
	}
	segment := map[string]any{
		"id": t.segmentID, "name": x.api.Name + "/" + x.stage, "trace_id": t.traceID,
		"start_time": xrayEpoch(t.start), "end_time": xrayEpoch(end),
		"metadata": map[string]any{"default": map[string]any{"extended_request_id": x.extendedID, "request_id": x.requestID}},
		"http": map[string]any{
			"request":  map[string]any{"url": requestURL, "method": x.httpMethod, "client_ip": x.sourceIP, "x_forwarded_for": true},
			"response": map[string]any{"status": x.status, "content_length": x.responseLength},
		},
		"aws":          awsBlock,
		"annotations":  map[string]any{"aws:api_id": x.api.Id, "aws:api_stage": x.stage},
		"origin":       "AWS::ApiGateway::Stage",
		"resource_arn": apigwStageARN(x.api.Id, x.stage),
	}
	if t.upstreamParent != "" {
		segment["parent_id"] = t.upstreamParent
	}
	apigwStatusFlags(segment, x.status)
	if sub := apigwIntegrationSubsegment(x); sub != nil {
		segment["subsegments"] = []any{sub}
	}
	doc, _ := json.Marshal(segment)
	for _, refused := range xrayIngest([]string{string(doc)}, end) {
		x.logf("X-Ray refused the stage's segment: %s", refused.Message)
	}
}

// apigwStatusFlags sets the error, throttle and fault fields
// xray-api-segmentdocuments defines for 4xx, 429 and 5xx answers.
func apigwStatusFlags(doc map[string]any, status int) {
	switch {
	case status == 429:
		doc["error"], doc["throttle"] = true, true
	case status >= 500:
		doc["fault"] = true
	case status >= 400:
		doc["error"] = true
	}
}

// apigwIntegrationSubsegment records the integration call: an AWS Lambda
// invocation as the Lambda subsegment the API Gateway guide shows, an HTTP
// endpoint as a remote call, another AWS service as an AWS SDK call.
func apigwIntegrationSubsegment(x *apigwExecution) map[string]any {
	t := x.xray
	in := x.method.MethodIntegration
	if !x.integrationCalled || t.integrationStart.IsZero() || in.Type == "MOCK" {
		return nil
	}
	status := x.integration.Status
	if in.Type == "AWS" || in.Type == "AWS_PROXY" {
		status = x.integrationCallStatus
	}
	httpBlock := map[string]any{
		"request":  map[string]any{"url": x.endpoint.URL, "method": x.endpoint.Method},
		"response": map[string]any{"status": status, "content_length": len(x.integration.Body)},
	}
	sub := map[string]any{
		"id": t.subsegmentID, "start_time": xrayEpoch(t.integrationStart), "end_time": xrayEpoch(t.integrationEnd),
		"http": httpBlock,
	}
	apigwStatusFlags(sub, status)
	switch in.Type {
	case "HTTP", "HTTP_PROXY":
		name := x.endpoint.URL
		if u, err := url.Parse(x.endpoint.URL); err == nil {
			name = u.Host
		}
		sub["name"], sub["namespace"] = name, "remote"
		return sub
	}
	target, err := apigwParseServiceURI(apigwExpandStageVariables(in.Uri, x.stageVars))
	if err != nil {
		return nil
	}
	endpoint := "https://" + target.service + "." + awsRegion() + ".amazonaws.com" + x.endpoint.URL
	httpBlock["request"] = map[string]any{"url": endpoint, "method": x.httpMethod}
	sub["namespace"] = "aws"
	if target.service == "lambda" && strings.HasSuffix(target.path, "/invocations") {
		function := apigwLambdaFunctionName(target.path)
		sub["name"] = "Lambda"
		sub["aws"] = map[string]any{"function_name": function, "region": awsRegion(), "operation": "Invoke", "resource_names": []string{function}}
		return sub
	}
	sub["name"] = target.service
	sub["aws"] = map[string]any{"region": awsRegion(), "operation": target.action}
	return sub
}

// apigwLambdaFunctionName reads the function's name from an invocation path,
// /2015-03-31/functions/<arn or name>/invocations.
func apigwLambdaFunctionName(path string) string {
	ref := strings.TrimSuffix(strings.TrimPrefix(path, "/2015-03-31/functions/"), "/invocations")
	if unescaped, err := url.PathUnescape(ref); err == nil {
		ref = unescaped
	}
	if parsed, ok := parseAWSARN(ref); ok {
		parts := strings.Split(parsed.Resource, ":")
		if len(parts) >= 2 {
			return parts[1]
		}
	}
	return ref
}
