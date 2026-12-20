package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/e6qu/sockerless-cloud/sim/gateway"
)

// The integration stages of an HTTP API request: the Lambda proxy event in
// payload format 1.0 or 2.0, the HTTP proxy request, or the AWS service
// action of a first-class integration; the call; and the parameter mapping
// of the integration's answer into the response.

// apigwv2ParamKind is how a first-class integration passes a mapped
// parameter's string value to the service action.
type apigwv2ParamKind int

const (
	apigwv2String apigwv2ParamKind = iota
	apigwv2Integer
	apigwv2JSON   // a JSON object or array
	apigwv2List   // a JSON array, or a comma-separated list
	apigwv2Base64 // a blob, base64-encoded on the wire
)

type apigwv2Param struct {
	required bool
	kind     apigwv2ParamKind
	member   string // the action's input member, when it differs from the parameter
}

// apigwv2Subtype is one AWS service action a first-class integration calls.
type apigwv2Subtype struct {
	service, target, contentType string
	params                       map[string]apigwv2Param
	// entry names the list member the parameters form one element of.
	entry string
	// rest builds the request of a REST-protocol action from its parameters,
	// in place of a JSON target.
	rest func(input map[string]any) (method, path string)
}

var apigwv2Subtypes = map[string]apigwv2Subtype{
	"EventBridge-PutEvents": {service: "events", target: "AWSEvents.PutEvents", contentType: "application/x-amz-json-1.1", entry: "Entries", params: map[string]apigwv2Param{
		"Detail": {required: true}, "DetailType": {required: true}, "Source": {required: true},
		"Time": {}, "EventBusName": {}, "Resources": {kind: apigwv2List}, "Region": {}, "TraceHeader": {},
	}},
	"SQS-SendMessage": {service: "sqs", target: "AmazonSQS.SendMessage", contentType: "application/x-amz-json-1.0", params: map[string]apigwv2Param{
		"QueueUrl": {required: true}, "MessageBody": {required: true}, "DelaySeconds": {kind: apigwv2Integer},
		"MessageAttributes": {kind: apigwv2JSON}, "MessageDeduplicationId": {}, "MessageGroupId": {},
		"MessageSystemAttributes": {kind: apigwv2JSON}, "Region": {},
	}},
	"SQS-ReceiveMessage": {service: "sqs", target: "AmazonSQS.ReceiveMessage", contentType: "application/x-amz-json-1.0", params: map[string]apigwv2Param{
		"QueueUrl": {required: true}, "AttributeNames": {kind: apigwv2List}, "MaxNumberOfMessages": {kind: apigwv2Integer},
		"MessageAttributeNames": {kind: apigwv2List}, "ReceiveRequestAttemptId": {}, "VisibilityTimeout": {kind: apigwv2Integer},
		"WaitTimeSeconds": {kind: apigwv2Integer}, "Region": {},
	}},
	"SQS-DeleteMessage": {service: "sqs", target: "AmazonSQS.DeleteMessage", contentType: "application/x-amz-json-1.0", params: map[string]apigwv2Param{
		"ReceiptHandle": {required: true}, "QueueUrl": {required: true}, "Region": {},
	}},
	"SQS-PurgeQueue": {service: "sqs", target: "AmazonSQS.PurgeQueue", contentType: "application/x-amz-json-1.0", params: map[string]apigwv2Param{
		"QueueUrl": {required: true}, "Region": {},
	}},
	"AppConfig-GetConfiguration": {service: "appconfig", rest: apigwv2AppConfigGetConfiguration, params: map[string]apigwv2Param{
		"Application": {required: true}, "Environment": {required: true}, "Configuration": {required: true},
		"ClientId": {required: true}, "ClientConfigurationVersion": {}, "Region": {},
	}},
	"Kinesis-PutRecord": {service: "kinesis", target: "Kinesis_20131202.PutRecord", contentType: "application/x-amz-json-1.1", params: map[string]apigwv2Param{
		"StreamName": {required: true}, "Data": {required: true, kind: apigwv2Base64}, "PartitionKey": {required: true},
		"SequenceNumberForOrdering": {}, "ExplicitHashKey": {}, "Region": {},
	}},
	"StepFunctions-StartExecution": {service: "states", target: "AWSStepFunctions.StartExecution", contentType: "application/x-amz-json-1.0", params: map[string]apigwv2Param{
		"StateMachineArn": {required: true}, "Name": {}, "Input": {}, "Region": {},
	}},
	"StepFunctions-StartSyncExecution": {service: "states", target: "AWSStepFunctions.StartSyncExecution", contentType: "application/x-amz-json-1.0", params: map[string]apigwv2Param{
		"StateMachineArn": {required: true}, "Name": {}, "Input": {}, "Region": {}, "TraceHeader": {},
	}},
	"StepFunctions-StopExecution": {service: "states", target: "AWSStepFunctions.StopExecution", contentType: "application/x-amz-json-1.0", params: map[string]apigwv2Param{
		"ExecutionArn": {required: true}, "Cause": {}, "Error": {}, "Region": {},
	}},
}

func apigwv2Timeout(in APIGWv2Integration) time.Duration {
	if in.TimeoutInMillis > 0 {
		return time.Duration(in.TimeoutInMillis) * time.Millisecond
	}
	return apigwv2HTTPDefaultTimeout * time.Millisecond
}

// apigwv2Actor is who an AWS_PROXY integration calls the service as: the
// role its credentials name, the caller itself for arn:aws:iam::*:user/*,
// or API Gateway's service principal acting for the route.
func apigwv2Actor(x *apigwv2Execution) awsActor {
	actor := awsActor{Service: "apigateway.amazonaws.com", Source: x.routeARN()}
	switch arn := x.integration.CredentialsArn; {
	case arn == "arn:aws:iam::*:user/*":
		actor.AccessKeyID = x.credential
	case arn != "":
		actor.Role = arn
		actor.Session = x.requestID
	}
	return actor
}

// apigwv2LambdaPath is the Invoke path of an integration URI that is a
// function ARN or an API Gateway Lambda invocation URI.
func apigwv2LambdaPath(uri string) (string, error) {
	if strings.HasPrefix(uri, "arn:aws:apigateway:") || strings.HasPrefix(uri, "arn:aws-") && strings.Contains(uri, ":apigateway:") {
		target, err := apigwParseServiceURI(uri)
		if err != nil || target.service != "lambda" || target.action != "" {
			return "", fmt.Errorf("%q is not a Lambda function invocation URI", uri)
		}
		return target.path, nil
	}
	if strings.HasPrefix(uri, "arn:") && strings.Contains(uri, ":lambda:") {
		return "/2015-03-31/functions/" + uri + "/invocations", nil
	}
	return "", fmt.Errorf("%q is not a Lambda function ARN", uri)
}

func apigwv2IntegrationRequest(ctx context.Context, x *apigwv2Execution) error {
	in := x.integration
	if in.ConnectionType == "VPC_LINK" {
		return apigwv2PrivateRequest(ctx, x)
	}
	switch {
	case in.IntegrationType == "HTTP_PROXY":
		return apigwv2HTTPRequest(x)
	case in.IntegrationSubtype != "":
		return nil
	}
	if _, err := apigwv2LambdaPath(in.IntegrationUri); err != nil {
		return apigwv2InternalError(err)
	}
	return nil
}

// apigwv2HTTPRequest builds the request an HTTP proxy integration sends:
// the integration URI with the route's path variables and stage variables
// filled, the request's own path appended for the $default route, the
// client's query string and headers, then the integration's request
// parameter mapping.
func apigwv2HTTPRequest(x *apigwv2Execution) error {
	in := x.integration
	uri := apigwExpandStageVariables(in.IntegrationUri, x.stage.StageVariables)
	params := map[string]string{}
	for name, value := range x.pathParams {
		params[name] = value
	}
	uri = gateway.Expand(uri, params)
	target, err := url.Parse(uri)
	if err != nil || target.Host == "" {
		return apigwv2InternalError(fmt.Errorf("integration URI %q is not a URL", in.IntegrationUri))
	}
	if x.route.RouteKey == "$default" {
		target.Path = strings.TrimSuffix(target.Path, "/") + x.path
		target.RawPath = ""
	}
	apigwv2MapHTTPRequest(x, target)
	return nil
}

// apigwv2PrivateRequest builds a private integration's request: "API Gateway
// includes the stage portion of the API endpoint in the request to your
// backend resources", over HTTP unless a tlsConfig names the server to verify.
// The integration URI is a load balancer listener's ARN or an AWS Cloud Map
// service's.
func apigwv2PrivateRequest(ctx context.Context, x *apigwv2Execution) error {
	in := x.integration
	fail := func(err error) error {
		x.logf("Execution failed: %v", err)
		return apigwv2InternalError(err)
	}
	link, err := apigwAvailableVpcLinkV2(apigwExpandStageVariables(in.ConnectionId, x.stage.StageVariables))
	if err != nil {
		return fail(err)
	}
	route := apigwPrivateRoute{}
	route.source, _ = apigwv2VpcLinkSource(link)
	target := &url.URL{Scheme: "http", Path: x.path}
	if x.stage.StageName != "$default" {
		target.Path = "/" + x.stage.StageName + x.path
	}
	serverName := ""
	if in.TlsConfig != nil && in.TlsConfig.ServerNameToVerify != "" {
		target.Scheme, serverName = "https", in.TlsConfig.ServerNameToVerify
	}
	uri := apigwExpandStageVariables(in.IntegrationUri, x.stage.StageVariables)
	if strings.HasPrefix(uri, "arn:aws:servicediscovery:") {
		address, err := apigwCloudMapInstance(ctx, x.routeARN(), uri)
		if err != nil {
			return fail(err)
		}
		route.address, target.Host = address, address
	} else {
		lb, listener, err := apigwListenerFor(uri, 0)
		if err != nil {
			return fail(err)
		}
		route.lb, route.listener = lb, listener
		target.Host = strings.TrimSuffix(lb.DNSName, ".")
		if listener.Port != apigwURIPort(target) {
			target.Host = net.JoinHostPort(target.Host, strconv.Itoa(listener.Port))
		}
	}
	if serverName != "" {
		target.Host = serverName
	}
	x.client = route.client(serverName, false)
	apigwv2MapHTTPRequest(x, target)
	return nil
}

// apigwv2MapHTTPRequest adds the client's query string and headers to an
// HTTP integration's request, then applies the integration's request
// parameter mapping.
func apigwv2MapHTTPRequest(x *apigwv2Execution, target *url.URL) {
	in := x.integration
	query := url.Values{}
	for k, v := range target.Query() {
		query[k] = v
	}
	for k, v := range x.query {
		query[k] = append(query[k], v...)
	}
	header := x.header.Clone()
	gateway.StripHopByHop(header)
	header.Del("Host")
	method := in.IntegrationMethod
	if method == "" || method == "ANY" {
		method = x.httpMethod
	}
	keys := make([]string, 0, len(in.RequestParameters))
	for key := range in.RequestParameters {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		action, location, _ := strings.Cut(key, ":")
		value := apigwv2MapValue(x, in.RequestParameters[key], nil)
		switch {
		case location == "path":
			target.Path, target.RawPath = value, ""
		case strings.HasPrefix(location, "header."):
			name := strings.TrimPrefix(location, "header.")
			switch action {
			case "append":
				header.Add(name, value)
			case "overwrite":
				header.Set(name, value)
			case "remove":
				header.Del(name)
			}
		case strings.HasPrefix(location, "querystring."):
			name := strings.TrimPrefix(location, "querystring.")
			switch action {
			case "append":
				query.Add(name, value)
			case "overwrite":
				query.Set(name, value)
			case "remove":
				query.Del(name)
			}
		}
	}
	target.RawQuery = query.Encode()
	x.endpoint = gateway.Request{Method: method, URL: target.String(), Header: header, Body: x.body}
}

var apigwv2HTTPClient = apigwIntegrationClient(false)

func apigwv2CallIntegration(ctx context.Context, x *apigwv2Execution) error {
	in := x.integration
	began := time.Now()
	x.integrationCalled = true
	defer func() {
		x.integrationLatency = time.Since(began).Milliseconds()
		x.logf("Integration latency: %d ms", x.integrationLatency)
	}()
	timeout := apigwv2Timeout(in)
	timedOut := apigwv2Refusal(http.StatusServiceUnavailable, "Service Unavailable")
	if in.IntegrationType == "HTTP_PROXY" {
		x.logf("Sending request to %s", x.endpoint.URL)
		client := apigwv2HTTPClient
		if x.client != nil {
			client = x.client
		}
		resp, err := gateway.CallHTTP(ctx, client, x.endpoint, timeout, apigwv2MaxPayload)
		if err != nil {
			var backendErr *gateway.BackendError
			if errors.As(err, &backendErr) && backendErr.Timeout {
				x.integrationError = "Integration timeout"
				return timedOut
			}
			return apigwv2InternalError(err)
		}
		x.integrationStatus, x.response = resp.Status, resp
		return nil
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if in.IntegrationSubtype != "" {
		return apigwv2CallService(callCtx, x, timedOut)
	}
	path, _ := apigwv2LambdaPath(in.IntegrationUri)
	var event map[string]any
	if in.PayloadFormatVersion == "2.0" {
		event = apigwv2EventV2(x)
	} else {
		event = apigwv2EventV1(x)
	}
	payload, err := json.Marshal(event)
	if err != nil {
		return apigwv2InternalError(err)
	}
	x.logf("Invoking Lambda function %s", in.IntegrationUri)
	status, header, body, err := awsCall(callCtx, apigwv2Actor(x), "lambda", http.MethodPost, path, http.Header{"Content-Type": {"application/json"}}, payload)
	if errors.Is(callCtx.Err(), context.DeadlineExceeded) {
		x.integrationError = "Integration timeout"
		return timedOut
	}
	x.integrationStatus = status
	x.awsRequestID = apigwv2AWSRequestID(header)
	if err != nil || status >= 400 {
		return apigwv2InternalError(fmt.Errorf("invoking the Lambda function failed: %s", apigwCallFailure(status, body, err)))
	}
	if header.Get("X-Amz-Function-Error") != "" {
		return apigwv2InternalError(fmt.Errorf("the Lambda function returned an error: %s", body))
	}
	var resp gateway.Response
	if in.PayloadFormatVersion == "2.0" {
		resp, err = apigwv2LambdaResponseV2(body)
	} else {
		resp, err = apigwProxyResponse(body)
	}
	if err != nil {
		return apigwv2InternalError(fmt.Errorf("the Lambda function returned an invalid response: %w", err))
	}
	x.response = resp
	return nil
}

// apigwv2CallService calls a first-class integration's AWS service action
// with its mapped parameters and answers with the service's response.
func apigwv2CallService(ctx context.Context, x *apigwv2Execution, timedOut error) error {
	in := x.integration
	spec := apigwv2Subtypes[in.IntegrationSubtype]
	input := map[string]any{}
	for name, value := range in.RequestParameters {
		param := spec.params[name]
		mapped := apigwv2MapValue(x, value, nil)
		if name == "Region" {
			if mapped != "" && mapped != awsRegion() {
				return apigwv2InternalError(fmt.Errorf("region %s is not served", mapped))
			}
			continue
		}
		if mapped == "" && !param.required {
			continue
		}
		member := name
		if param.member != "" {
			member = param.member
		}
		v, err := apigwv2ParamValue(param.kind, mapped)
		if err != nil {
			return apigwv2Refusal(http.StatusBadRequest, fmt.Sprintf("Invalid value for parameter %s: %v", name, err))
		}
		input[member] = v
	}
	if spec.entry != "" {
		input = map[string]any{spec.entry: []any{input}}
	}
	var status int
	var header http.Header
	var body []byte
	var err error
	if spec.rest != nil {
		method, path := spec.rest(input)
		x.logf("Calling %s", in.IntegrationSubtype)
		status, header, body, err = awsCall(ctx, apigwv2Actor(x), spec.service, method, path, nil, nil)
	} else {
		x.logf("Calling %s", spec.target)
		status, header, body, err = awsCallJSON(ctx, apigwv2Actor(x), spec.service, spec.target, spec.contentType, input)
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		x.integrationError = "Integration timeout"
		return timedOut
	}
	if err != nil && status == 0 {
		return apigwv2InternalError(err)
	}
	if header == nil {
		header = http.Header{}
	}
	if status == 0 {
		status = http.StatusInternalServerError
	}
	out := http.Header{}
	if ct := header.Get("Content-Type"); ct != "" {
		out.Set("Content-Type", ct)
	}
	x.integrationStatus = status
	x.awsRequestID = apigwv2AWSRequestID(header)
	x.response = gateway.Response{Status: status, Header: out, Body: body}
	return nil
}

func apigwv2AppConfigGetConfiguration(input map[string]any) (string, string) {
	str := func(name string) string { v, _ := input[name].(string); return v }
	query := url.Values{"client_id": {str("ClientId")}}
	if v := str("ClientConfigurationVersion"); v != "" {
		query.Set("client_configuration_version", v)
	}
	return http.MethodGet, "/applications/" + url.PathEscape(str("Application")) + "/environments/" + url.PathEscape(str("Environment")) +
		"/configurations/" + url.PathEscape(str("Configuration")) + "?" + query.Encode()
}

func apigwv2ParamValue(kind apigwv2ParamKind, value string) (any, error) {
	switch kind {
	case apigwv2Integer:
		return strconv.Atoi(strings.TrimSpace(value))
	case apigwv2JSON:
		var v any
		if err := json.Unmarshal([]byte(value), &v); err != nil {
			return nil, err
		}
		return v, nil
	case apigwv2List:
		var list []any
		if strings.HasPrefix(strings.TrimSpace(value), "[") {
			if err := json.Unmarshal([]byte(value), &list); err != nil {
				return nil, err
			}
			return list, nil
		}
		for _, item := range strings.Split(value, ",") {
			list = append(list, strings.TrimSpace(item))
		}
		return list, nil
	case apigwv2Base64:
		return base64.StdEncoding.EncodeToString([]byte(value)), nil
	}
	return value, nil
}

// apigwv2IntegrationResponse applies the integration's response parameters
// for the status code it answered with: header changes and a status code
// overwrite.
func apigwv2IntegrationResponse(_ context.Context, x *apigwv2Execution) error {
	if x.response.Header == nil {
		x.response.Header = http.Header{}
	}
	params := x.integration.ResponseParameters[strconv.Itoa(x.response.Status)]
	if len(params) == 0 {
		return nil
	}
	original := x.response
	original.Header = x.response.Header.Clone()
	keys := make([]string, 0, len(params))
	for key := range params {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		value := apigwv2MapValue(x, params[key], &original)
		if key == "overwrite:statuscode" {
			if code, err := strconv.Atoi(value); err == nil && code >= 100 && code <= 599 {
				x.response.Status = code
			}
			continue
		}
		action, location, _ := strings.Cut(key, ":")
		name := strings.TrimPrefix(location, "header.")
		switch action {
		case "append":
			x.response.Header.Add(name, value)
		case "overwrite":
			x.response.Header.Set(name, value)
		case "remove":
			x.response.Header.Del(name)
		}
	}
	return nil
}

// apigwv2LambdaResponseV2 reads a payload format 2.0 function's output. An
// output with a statusCode is the response; any other valid JSON is the
// body of a 200 application/json response, a JSON string as its text.
func apigwv2LambdaResponseV2(payload []byte) (gateway.Response, error) {
	var out map[string]json.RawMessage
	if err := json.Unmarshal(payload, &out); err != nil || out["statusCode"] == nil {
		var v any
		if err := json.Unmarshal(payload, &v); err != nil {
			return gateway.Response{}, err
		}
		body := payload
		if s, ok := v.(string); ok {
			body = []byte(s)
		}
		return gateway.Response{Status: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: body}, nil
	}
	var cookies []string
	if raw, ok := out["cookies"]; ok && string(raw) != "null" {
		if err := json.Unmarshal(raw, &cookies); err != nil {
			return gateway.Response{}, fmt.Errorf("cookies: %w", err)
		}
	}
	delete(out, "cookies")
	rest, err := json.Marshal(out)
	if err != nil {
		return gateway.Response{}, err
	}
	resp, err := apigwProxyResponse(rest)
	if err != nil {
		return gateway.Response{}, err
	}
	for _, c := range cookies {
		resp.Header.Add("Set-Cookie", c)
	}
	return resp, nil
}

// apigwv2Textual reports a content type whose body a Lambda event carries
// as text; any other body it carries base64-encoded.
func apigwv2Textual(contentType string, body []byte) bool {
	if contentType == "" {
		return utf8.Valid(body)
	}
	media, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return false
	}
	switch {
	case strings.HasPrefix(media, "text/"),
		strings.HasSuffix(media, "/json"), strings.HasSuffix(media, "+json"),
		strings.HasSuffix(media, "/xml"), strings.HasSuffix(media, "+xml"),
		media == "application/javascript", media == "application/x-www-form-urlencoded":
		return true
	}
	return false
}

func apigwv2EventBody(x *apigwv2Execution) (any, bool) {
	if len(x.body) == 0 {
		return nil, false
	}
	if apigwv2Textual(x.header.Get("Content-Type"), x.body) {
		return string(x.body), false
	}
	return base64.StdEncoding.EncodeToString(x.body), true
}

// apigwv2Cookies splits the request's Cookie headers into their cookies.
func apigwv2Cookies(h http.Header) []string {
	var out []string
	for _, line := range h.Values("Cookie") {
		for _, c := range strings.Split(line, ";") {
			if c = strings.TrimSpace(c); c != "" {
				out = append(out, c)
			}
		}
	}
	return out
}

func apigwv2LowerHeaders(h http.Header, skipCookies bool) (single map[string]string, multi map[string][]string) {
	single, multi = map[string]string{}, map[string][]string{}
	for name, values := range h {
		lower := strings.ToLower(name)
		if skipCookies && lower == "cookie" {
			continue
		}
		multi[lower] = append(multi[lower], values...)
	}
	for name, values := range multi {
		single[name] = strings.Join(values, ",")
	}
	return single, multi
}

func apigwv2Time(t time.Time) string { return t.Format("02/Jan/2006:15:04:05 -0700") }

func apigwv2HTTPContext(x *apigwv2Execution) map[string]any {
	return map[string]any{
		"method":    x.httpMethod,
		"path":      x.requestPath,
		"protocol":  "HTTP/1.1",
		"sourceIp":  x.sourceIP,
		"userAgent": x.header.Get("User-Agent"),
	}
}

// apigwv2RequestContextV2 is the requestContext of a payload format 2.0
// event.
func apigwv2RequestContextV2(x *apigwv2Execution) map[string]any {
	rc := map[string]any{
		"accountId":    awsAccountID(),
		"apiId":        x.apiID(),
		"domainName":   x.domainName,
		"domainPrefix": strings.SplitN(x.domainName, ".", 2)[0],
		"http":         apigwv2HTTPContext(x),
		"requestId":    x.requestID,
		"routeKey":     x.route.RouteKey,
		"stage":        x.stage.StageName,
		"time":         apigwv2Time(x.requestTime),
		"timeEpoch":    x.requestTime.UnixMilli(),
	}
	if authorizer := apigwv2AuthorizerContextV2(x); authorizer != nil {
		rc["authorizer"] = authorizer
	}
	return rc
}

func apigwv2AuthorizerContextV2(x *apigwv2Execution) map[string]any {
	switch {
	case x.jwtClaims != nil:
		claims := map[string]string{}
		for k, v := range x.jwtClaims {
			claims[k] = apigwv2ClaimString(v)
		}
		var scopes any
		if len(x.jwtScopes) > 0 {
			scopes = x.jwtScopes
		}
		return map[string]any{"jwt": map[string]any{"claims": claims, "scopes": scopes}}
	case x.lambdaContext != nil:
		return map[string]any{"lambda": x.lambdaContext}
	case x.iam != nil:
		return map[string]any{"iam": map[string]any{
			"accessKey":       x.iam.AccessKey,
			"accountId":       x.iam.AccountID,
			"callerId":        x.iam.CallerID,
			"cognitoIdentity": nil,
			"principalOrgId":  nil,
			"userArn":         x.iam.UserArn,
			"userId":          x.iam.UserID,
		}}
	}
	return nil
}

func apigwv2EventV2(x *apigwv2Execution) map[string]any {
	headers, _ := apigwv2LowerHeaders(x.header, true)
	event := map[string]any{
		"version":        "2.0",
		"routeKey":       x.route.RouteKey,
		"rawPath":        x.rawPath,
		"rawQueryString": x.rawQuery,
		"headers":        headers,
		"requestContext": apigwv2RequestContextV2(x),
	}
	if cookies := apigwv2Cookies(x.header); len(cookies) > 0 {
		event["cookies"] = cookies
	}
	if len(x.query) > 0 {
		qs := map[string]string{}
		for k, v := range x.query {
			qs[k] = strings.Join(v, ",")
		}
		event["queryStringParameters"] = qs
	}
	if len(x.pathParams) > 0 {
		event["pathParameters"] = x.pathParams
	}
	if len(x.stage.StageVariables) > 0 {
		event["stageVariables"] = x.stage.StageVariables
	}
	body, encoded := apigwv2EventBody(x)
	if body != nil {
		event["body"] = body
	}
	event["isBase64Encoded"] = encoded
	return event
}

// apigwv2RequestContextV1 is the requestContext of a payload format 1.0
// event, REST API compatible.
func apigwv2RequestContextV1(x *apigwv2Execution) map[string]any {
	identity := map[string]any{
		"accessKey": nil, "accountId": nil, "caller": nil,
		"cognitoAuthenticationProvider": nil, "cognitoAuthenticationType": nil,
		"cognitoIdentityId": nil, "cognitoIdentityPoolId": nil, "principalOrgId": nil,
		"sourceIp": x.sourceIP, "user": nil, "userAgent": x.header.Get("User-Agent"), "userArn": nil,
	}
	if x.iam != nil {
		identity["accessKey"], identity["accountId"], identity["caller"] = x.iam.AccessKey, x.iam.AccountID, x.iam.CallerID
		identity["user"], identity["userArn"] = x.iam.UserID, x.iam.UserArn
	}
	authorizer := map[string]any{"claims": nil, "scopes": nil}
	switch {
	case x.jwtClaims != nil:
		claims := map[string]string{}
		for k, v := range x.jwtClaims {
			claims[k] = apigwv2ClaimString(v)
		}
		var scopes any
		if len(x.jwtScopes) > 0 {
			scopes = x.jwtScopes
		}
		authorizer = map[string]any{"claims": claims, "scopes": scopes}
	case x.lambdaContext != nil:
		authorizer = map[string]any{}
		for k, v := range x.lambdaContext {
			authorizer[k] = v
		}
		if x.principalID != "" {
			authorizer["principalId"] = x.principalID
		}
	}
	_, resourcePath, _ := strings.Cut(x.route.RouteKey, " ")
	if x.route.RouteKey == "$default" {
		resourcePath = "$default"
	}
	return map[string]any{
		"accountId":         awsAccountID(),
		"apiId":             x.apiID(),
		"authorizer":        authorizer,
		"domainName":        x.domainName,
		"domainPrefix":      strings.SplitN(x.domainName, ".", 2)[0],
		"extendedRequestId": x.requestID,
		"httpMethod":        x.httpMethod,
		"identity":          identity,
		"path":              x.requestPath,
		"protocol":          "HTTP/1.1",
		"requestId":         x.requestID,
		"requestTime":       apigwv2Time(x.requestTime),
		"requestTimeEpoch":  x.requestTime.UnixMilli(),
		"resourceId":        nil,
		"resourcePath":      resourcePath,
		"stage":             x.stage.StageName,
	}
}

func apigwv2EventV1(x *apigwv2Execution) map[string]any {
	headers, multiHeaders := apigwv2LowerHeaders(x.header, false)
	event := map[string]any{
		"version":                         "1.0",
		"resource":                        x.requestContextResource(),
		"path":                            x.requestPath,
		"httpMethod":                      x.httpMethod,
		"headers":                         headers,
		"multiValueHeaders":               multiHeaders,
		"queryStringParameters":           nil,
		"multiValueQueryStringParameters": nil,
		"requestContext":                  apigwv2RequestContextV1(x),
		"pathParameters":                  nil,
		"stageVariables":                  nil,
	}
	if len(x.query) > 0 {
		single := map[string]string{}
		for k, v := range x.query {
			single[k] = v[len(v)-1]
		}
		event["queryStringParameters"], event["multiValueQueryStringParameters"] = single, map[string][]string(x.query)
	}
	if len(x.pathParams) > 0 {
		event["pathParameters"] = x.pathParams
	}
	if len(x.stage.StageVariables) > 0 {
		event["stageVariables"] = x.stage.StageVariables
	}
	body, encoded := apigwv2EventBody(x)
	event["body"] = body
	event["isBase64Encoded"] = encoded
	return event
}

// requestContextResource is the resource a 1.0 event names: the route's
// path, or $default.
func (x *apigwv2Execution) requestContextResource() string {
	if _, path, ok := strings.Cut(x.route.RouteKey, " "); ok {
		return path
	}
	return x.route.RouteKey
}

// apigwv2AWSRequestID reads the request ID an AWS service answered with,
// from its x-amzn-RequestId or x-amz-request-id header.
func apigwv2AWSRequestID(header http.Header) string {
	if id := header.Get("X-Amzn-Requestid"); id != "" {
		return id
	}
	return header.Get("X-Amz-Request-Id")
}
