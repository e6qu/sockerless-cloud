package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/e6qu/sockerless-cloud/sim/gateway"
)

// The integration stages of an execute-api request: the integration request
// built from the method request through parameter mappings and a mapping
// template, the call to the MOCK, HTTP, HTTP_PROXY, AWS or AWS_PROXY
// integration, and the integration response selected by its pattern and
// mapped into the method response.

func apigwConfigurationError(x *apigwExecution, format string, args ...any) error {
	x.logf("Execution failed due to configuration error: "+format, args...)
	return &gateway.Refusal{Kind: "API_CONFIGURATION_ERROR", Status: http.StatusInternalServerError, Message: "Internal server error"}
}

// apigwStageVariablePattern is ${stageVariables.<name>} in an integration
// URI.
var apigwStageVariablePattern = regexp.MustCompile(`\$\{stageVariables\.([A-Za-z0-9_.:/?#&=,-]+)\}`)

func apigwExpandStageVariables(s string, vars map[string]string) string {
	return apigwStageVariablePattern.ReplaceAllStringFunc(s, func(m string) string {
		return vars[apigwStageVariablePattern.FindStringSubmatch(m)[1]]
	})
}

// apigwMediaType is a Content-Type without its parameters, lowercased;
// API Gateway takes a request without one as application/json.
func apigwMediaType(contentType string) string {
	if contentType == "" {
		return "application/json"
	}
	media, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return strings.ToLower(strings.TrimSpace(strings.SplitN(contentType, ";", 2)[0]))
	}
	return media
}

// apigwMappingValue reads a parameter mapping's source: a quoted static
// value, a method request parameter or body, a stage variable or a context
// variable.
func apigwMappingValue(x *apigwExecution, source string) (string, bool) {
	return apigwGatewayResponseValue(x, source)
}

func apigwIntegrationRequest(_ context.Context, x *apigwExecution) error {
	in := x.method.MethodIntegration
	if in == nil {
		return apigwConfigurationError(x, "No integration defined for method")
	}
	x.logf("Method request path: %s", apigwLogMap(x.pathParams))
	x.logf("Method request query string: %s", apigwLogValues(x.query))
	x.logf("Method request headers: %s", apigwLogValues(url.Values(x.header)))
	x.logf("Method request body before transformations: %s", x.body)

	pathParams := map[string]string{}
	header := http.Header{}
	query := url.Values{}
	for _, target := range apigwSortedKeys(in.RequestParameters) {
		value, ok := apigwMappingValue(x, in.RequestParameters[target])
		if !ok {
			continue
		}
		rest, _ := strings.CutPrefix(target, "integration.request.")
		location, name, _ := strings.Cut(rest, ".")
		switch location {
		case "path":
			pathParams[name] = value
		case "querystring":
			query.Set(name, value)
		case "multivaluequerystring":
			query[name] = strings.Split(value, ",")
		case "header":
			header.Set(name, value)
		case "multivalueheader":
			header[http.CanonicalHeaderKey(name)] = strings.Split(value, ",")
		}
	}
	uri := apigwExpandStageVariables(in.Uri, x.stageVars)

	switch in.Type {
	case "AWS_PROXY":
		target, err := apigwParseServiceURI(uri)
		if err != nil || target.service != "lambda" || !strings.HasSuffix(target.path, "/invocations") {
			return apigwConfigurationError(x, "Invalid Lambda function URI %s", uri)
		}
		event, _ := json.Marshal(apigwProxyEvent(x))
		x.endpoint = gateway.Request{Method: http.MethodPost, URL: target.path, Header: http.Header{"Content-Type": {"application/json"}}, Body: event}
		x.logf("Endpoint request URI: %s", uri)
		x.logf("Endpoint request body after transformations: %s", event)
		return nil
	case "HTTP_PROXY":
		forward := x.header.Clone()
		forward.Del("Host")
		for k, v := range header {
			forward[k] = v
		}
		target, err := url.Parse(gateway.Expand(uri, pathParams))
		if err != nil {
			return apigwConfigurationError(x, "Invalid endpoint address %s", uri)
		}
		q := url.Values{}
		for k, v := range x.query {
			q[k] = v
		}
		for k, v := range query {
			q[k] = v
		}
		target.RawQuery = q.Encode()
		method := in.IntegrationHttpMethod
		if method == "" || method == gateway.AnyMethod {
			method = x.httpMethod
		}
		x.endpoint = gateway.Request{Method: method, URL: target.String(), Header: forward, Body: x.body}
		x.logf("Endpoint request URI: %s", target)
		x.logf("Endpoint request headers: %s", apigwLogValues(url.Values(forward)))
		x.logf("Endpoint request body after transformations: %s", x.body)
		return nil
	}

	body, contentType, overrides, err := apigwRequestBody(x, in)
	if err != nil {
		return err
	}
	for k, v := range overrides.header {
		header.Set(k, v)
	}
	for k, v := range overrides.query {
		query.Set(k, v)
	}
	for k, v := range overrides.path {
		pathParams[k] = v
	}
	if contentType != "" {
		header.Set("Content-Type", contentType)
	}
	switch in.Type {
	case "MOCK":
		x.endpoint = gateway.Request{Header: header, Body: body}
	case "HTTP":
		target, err := url.Parse(gateway.Expand(uri, pathParams))
		if err != nil || target.Scheme == "" {
			return apigwConfigurationError(x, "Invalid endpoint address %s", uri)
		}
		q := target.Query()
		for k, v := range query {
			q[k] = v
		}
		target.RawQuery = q.Encode()
		header.Set("User-Agent", "AmazonAPIGateway_"+x.api.Id)
		header.Set("X-Amzn-Apigateway-Api-Id", x.api.Id)
		x.endpoint = gateway.Request{Method: in.IntegrationHttpMethod, URL: target.String(), Header: header, Body: body}
	case "AWS":
		target, err := apigwParseServiceURI(uri)
		if err != nil {
			return apigwConfigurationError(x, "%v", err)
		}
		path := target.path
		if target.action != "" {
			params := url.Values{"Action": {target.action}}
			for k, v := range target.params {
				params[k] = v
			}
			for k, v := range query {
				params[k] = v
			}
			path = "/?" + params.Encode()
		} else if len(query) > 0 {
			path += "?" + query.Encode()
		}
		x.endpoint = gateway.Request{Method: in.IntegrationHttpMethod, URL: path, Header: header, Body: body}
	default:
		return apigwConfigurationError(x, "Unsupported integration type %s", in.Type)
	}
	x.logf("Endpoint request URI: %s", uri)
	x.logf("Endpoint request headers: %s", apigwLogValues(url.Values(header)))
	x.logf("Endpoint request body after transformations: %s", body)
	return nil
}

// apigwRequestBody maps the method request body through the template for its
// content type, or passes it through as the integration's passthrough
// behavior allows.
func apigwRequestBody(x *apigwExecution, in *APIGWIntegration) ([]byte, string, apigwRequestOverrides, error) {
	contentType := apigwMediaType(x.header.Get("Content-Type"))
	payload, binary, err := apigwConvertPayload(x, x.body, apigwIsBinary(x.api, contentType), in.ContentHandling)
	if err != nil {
		return nil, "", apigwRequestOverrides{}, err
	}
	if tmpl, ok := apigwPickTemplate(in.RequestTemplates, contentType); ok && !binary {
		out, overrides, err := apigwRenderRequestTemplate(x, tmpl, payload)
		if err != nil {
			return nil, "", overrides, apigwConfigurationError(x, "Unable to transform request: %v", err)
		}
		return []byte(out), contentType, overrides, nil
	}
	passthrough := in.PassthroughBehavior
	if passthrough == "" {
		passthrough = "WHEN_NO_MATCH"
	}
	if passthrough == "NEVER" || (passthrough == "WHEN_NO_TEMPLATES" && len(in.RequestTemplates) > 0) {
		return nil, "", apigwRequestOverrides{}, &gateway.Refusal{Kind: "UNSUPPORTED_MEDIA_TYPE", Status: http.StatusUnsupportedMediaType, Message: "Unsupported Media Type"}
	}
	return payload, x.header.Get("Content-Type"), apigwRequestOverrides{}, nil
}

// apigwConvertPayload converts a payload as the tables of
// api-gateway-payload-encodings-workflow order: CONVERT_TO_BINARY
// base64-decodes a text payload, CONVERT_TO_TEXT base64-encodes a binary
// one, and a payload already in the target form passes unchanged. binary
// reports a payload that is binary afterwards, which no mapping template
// reads.
func apigwConvertPayload(x *apigwExecution, payload []byte, isBinary bool, target string) (out []byte, binary bool, err error) {
	switch {
	case target == "CONVERT_TO_BINARY" && !isBinary:
		decoded, err := base64.StdEncoding.DecodeString(string(payload))
		if err != nil {
			return nil, false, apigwConfigurationError(x, "Unable to base64 decode the body: %v", err)
		}
		return decoded, true, nil
	case target == "CONVERT_TO_TEXT" && isBinary:
		return []byte(base64.StdEncoding.EncodeToString(payload)), false, nil
	}
	return payload, isBinary, nil
}

// apigwResponseTarget is the form an integration response converts the
// payload to: its contentHandling, else binary when the first media type
// the request accepts is one of the API's binary media types.
func apigwResponseTarget(x *apigwExecution, contentHandling string) string {
	if contentHandling != "" {
		return contentHandling
	}
	accept, _, _ := strings.Cut(x.header.Get("Accept"), ",")
	if apigwIsBinary(x.api, accept) {
		return "CONVERT_TO_BINARY"
	}
	return "CONVERT_TO_TEXT"
}

// apigwClients holds the HTTP integration clients, one per verification mode,
// built once the simulator's ACM certificate authority exists.
var apigwClients struct {
	sync.Mutex
	roots      *x509.CertPool
	byInsecure map[bool]*http.Client
}

// apigwTrustedRoots is the pool API Gateway verifies an HTTPS backend's
// certificate against: apigateway-supported-certificate-authorities lists the
// public authorities, the Amazon ones that sign ACM certificates among them,
// for which the simulator's ACM certificate authority stands.
func apigwTrustedRoots() (*x509.CertPool, error) {
	apigwClients.Lock()
	defer apigwClients.Unlock()
	return apigwTrustedRootsLocked()
}

func apigwTrustedRootsLocked() (*x509.CertPool, error) {
	if apigwClients.roots != nil {
		return apigwClients.roots, nil
	}
	pool, err := x509.SystemCertPool()
	if err != nil {
		return nil, err
	}
	ca, err := acmManagedCertificateAuthority()
	if err != nil {
		return nil, err
	}
	cert, err := x509.ParseCertificate(ca.CertificateDER)
	if err != nil {
		return nil, err
	}
	pool.AddCert(cert)
	apigwClients.roots = pool
	return pool, nil
}

// apigwIntegrationClient sends HTTP integration requests. API Gateway passes
// a redirect on to the caller instead of following it.
func apigwIntegrationClient(insecure bool) (*http.Client, error) {
	apigwClients.Lock()
	defer apigwClients.Unlock()
	if client, ok := apigwClients.byInsecure[insecure]; ok {
		return client, nil
	}
	roots, err := apigwTrustedRootsLocked()
	if err != nil {
		return nil, err
	}
	client := &http.Client{
		Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			ForceAttemptHTTP2:     true,
			MaxIdleConns:          100,
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   10 * time.Second,
			ExpectContinueTimeout: time.Second,
			TLSClientConfig:       &tls.Config{RootCAs: roots, InsecureSkipVerify: insecure}, //nolint:gosec // the integration's tlsConfig asks for it
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	if apigwClients.byInsecure == nil {
		apigwClients.byInsecure = map[bool]*http.Client{}
	}
	apigwClients.byInsecure[insecure] = client
	return client, nil
}

func apigwIntegrationTimeout(in *APIGWIntegration) time.Duration {
	if in.TimeoutInMillis > 0 {
		return time.Duration(in.TimeoutInMillis) * time.Millisecond
	}
	return apigwDefaultIntegrationTimeout
}

// apigwCallerCredentials is the credentials ARN that passes the caller's own
// identity through to the integration.
const apigwCallerCredentials = "arn:aws:iam::*:user/*"

// apigwCredentialsActor is who an integration calls a service as: the role
// its credentials ARN names, the caller itself for apigwCallerCredentials,
// or API Gateway's service principal acting for source.
func apigwCredentialsActor(credentialsARN, source, session string, caller apigwCaller) (awsActor, error) {
	actor := awsActor{Service: "apigateway.amazonaws.com", Source: source}
	switch {
	case credentialsARN == apigwCallerCredentials:
		if !caller.verified {
			return awsActor{}, errors.New("the integration passes the caller's credentials through, and IAM authorization verified no caller")
		}
		actor.AccessKeyID, actor.SessionToken = caller.accessKeyID, caller.sessionToken
	case credentialsARN != "":
		actor.Role, actor.Session = credentialsARN, session
	}
	return actor, nil
}

// apigwCaller is the access key, and the session token of a temporary one,
// that a request presents; verified marks a signature IAM authorization
// checked.
type apigwCaller struct {
	accessKeyID, sessionToken string
	verified                  bool
}

func apigwCallerOf(r *http.Request) apigwCaller {
	if len(r.Header.Values("Authorization")) == 0 && !r.URL.Query().Has("X-Amz-Signature") {
		return apigwCaller{}
	}
	token := r.Header.Get("X-Amz-Security-Token")
	if token == "" {
		token = r.URL.Query().Get("X-Amz-Security-Token")
	}
	return apigwCaller{accessKeyID: iamAccessKeyIDFromRequest(r), sessionToken: token}
}

func apigwCallIntegration(ctx context.Context, x *apigwExecution) error {
	in := x.method.MethodIntegration
	timeout := apigwIntegrationTimeout(in)
	began := time.Now()
	x.integrationCalled = true
	if x.xray != nil {
		x.xray.integrationStart = began
		if in.Type != "MOCK" {
			if x.endpoint.Header == nil {
				x.endpoint.Header = http.Header{}
			}
			x.endpoint.Header.Set("X-Amzn-Trace-Id", x.xray.downstreamHeader())
		}
	}
	defer func() {
		if x.xray != nil {
			x.xray.integrationEnd = time.Now()
		}
		x.integrationLatency = time.Since(began).Milliseconds()
		x.logf("Integration latency: %d ms", x.integrationLatency)
	}()
	timedOut := &gateway.Refusal{Kind: "INTEGRATION_TIMEOUT", Status: http.StatusGatewayTimeout, Message: "Endpoint request timed out"}
	switch in.Type {
	case "MOCK":
		status := http.StatusOK
		var mock struct {
			StatusCode any `json:"statusCode"`
		}
		if json.Unmarshal(x.endpoint.Body, &mock) == nil && mock.StatusCode != nil {
			if code, err := strconv.Atoi(fmt.Sprint(mock.StatusCode)); err == nil {
				status = code
			}
		}
		x.integration = gateway.Response{Status: status, Header: http.Header{}}
		x.logf("Received response. Status: %d", status)
		return nil
	case "HTTP", "HTTP_PROXY":
		x.logf("Sending request to %s", x.endpoint.URL)
		insecure := in.TlsConfig != nil && in.TlsConfig.InsecureSkipVerification
		client, err := apigwIntegrationClient(insecure)
		if err != nil {
			return err
		}
		if in.ConnectionType == "VPC_LINK" {
			private, err := apigwPrivateClient(x.endpoint.URL, in.ConnectionId, in.IntegrationTarget, x.stageVars, insecure)
			if err != nil {
				return apigwConfigurationError(x, "%v", err)
			}
			client = private
		}
		resp, err := gateway.CallHTTP(ctx, client, x.endpoint, timeout, apigwMaxPayload)
		if err != nil {
			var backendErr *gateway.BackendError
			if errors.As(err, &backendErr) && backendErr.Timeout {
				x.logf("Execution failed due to a timeout error")
				return timedOut
			}
			x.logf("Execution failed due to configuration error: %v", err)
			return &gateway.Refusal{Kind: "INTEGRATION_FAILURE", Status: http.StatusGatewayTimeout, Message: "Internal server error", Err: err}
		}
		x.integration = resp
		x.logf("Received response. Status: %d", resp.Status)
		x.logf("Endpoint response headers: %s", apigwLogValues(url.Values(resp.Header)))
		x.logf("Endpoint response body before transformations: %s", resp.Body)
		if in.Type == "HTTP_PROXY" {
			x.response = resp
		}
		return nil
	}
	target, err := apigwParseServiceURI(apigwExpandStageVariables(in.Uri, x.stageVars))
	if err != nil {
		return apigwConfigurationError(x, "%v", err)
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	x.logf("Sending request to %s", in.Uri)
	actor, err := apigwCredentialsActor(in.Credentials, x.methodARN(), x.requestID, x.caller)
	if err != nil {
		return apigwConfigurationError(x, "%v", err)
	}
	status, header, body, err := awsCall(callCtx, actor, target.service, x.endpoint.Method, x.endpoint.URL, x.endpoint.Header, x.endpoint.Body)
	x.integrationCallStatus = status
	if errors.Is(callCtx.Err(), context.DeadlineExceeded) {
		x.logf("Execution failed due to a timeout error")
		return timedOut
	}
	if err != nil && status == 0 {
		return apigwConfigurationError(x, "%v", err)
	}
	if header == nil {
		header = http.Header{}
	}
	x.logf("Received response. Status: %d", status)
	x.logf("Endpoint response headers: %s", apigwLogValues(url.Values(header)))
	x.logf("Endpoint response body before transformations: %s", body)
	isLambda := target.service == "lambda" && strings.HasSuffix(target.path, "/invocations")
	if in.Type == "AWS_PROXY" {
		if status >= 400 {
			return apigwConfigurationError(x, "Lambda invocation failed with status: %d: %s", status, body)
		}
		if header.Get("X-Amz-Function-Error") != "" {
			x.logf("Lambda execution failed with status 200 due to customer function error: %s", body)
			return &gateway.Refusal{Kind: "DEFAULT_5XX", Status: http.StatusBadGateway, Message: "Internal server error"}
		}
		resp, err := apigwProxyResponse(body)
		if err != nil {
			x.logf("Execution failed due to configuration error: Malformed Lambda proxy response")
			return &gateway.Refusal{Kind: "DEFAULT_5XX", Status: http.StatusBadGateway, Message: "Internal server error", Err: err}
		}
		x.integration, x.response = resp, resp
		return nil
	}
	if isLambda && status < 400 {
		if header.Get("X-Amz-Function-Error") != "" {
			var fnErr struct {
				ErrorMessage string `json:"errorMessage"`
			}
			if json.Unmarshal(body, &fnErr) == nil {
				x.functionError = fnErr.ErrorMessage
			}
		}
		status = http.StatusOK
	}
	x.integration = gateway.Response{Status: status, Header: header, Body: body}
	return nil
}

// apigwProxyEvent is the event a Lambda proxy integration receives, and a
// REQUEST authorizer the same fields of.
func apigwProxyEvent(x *apigwExecution) map[string]any {
	single := func(values map[string][]string) any {
		if len(values) == 0 {
			return nil
		}
		out := map[string]string{}
		for k, v := range values {
			if len(v) > 0 {
				out[k] = v[len(v)-1]
			}
		}
		return out
	}
	multi := func(values map[string][]string) any {
		if len(values) == 0 {
			return nil
		}
		return values
	}
	headers := map[string][]string{}
	for k, v := range x.header {
		if x.lowerHeaders {
			k = strings.ToLower(k)
		}
		headers[k] = v
	}
	path := x.path
	if x.customDomain {
		path = x.requestPath
	}
	var pathParams, stageVars any
	if len(x.pathParams) > 0 {
		pathParams = x.pathParams
	}
	if len(x.stageVars) > 0 {
		stageVars = x.stageVars
	}
	requestContext := apigwContext(x)
	if len(x.authorizer) == 0 {
		requestContext["authorizer"] = map[string]any{"claims": nil, "scopes": nil}
	}
	var body any
	base64Encoded := apigwIsBinary(x.api, x.header.Get("Content-Type"))
	switch {
	case len(x.body) == 0:
	case base64Encoded:
		body = base64.StdEncoding.EncodeToString(x.body)
	default:
		body = string(x.body)
	}
	return map[string]any{
		"resource":                        x.resourcePath,
		"path":                            path,
		"httpMethod":                      x.httpMethod,
		"headers":                         single(headers),
		"multiValueHeaders":               multi(headers),
		"queryStringParameters":           single(x.query),
		"multiValueQueryStringParameters": multi(x.query),
		"pathParameters":                  pathParams,
		"stageVariables":                  stageVars,
		"requestContext":                  requestContext,
		"body":                            body,
		"isBase64Encoded":                 base64Encoded,
	}
}

// apigwIsBinary reports whether a content type is one of the API's binary
// media types.
func apigwIsBinary(api APIGWRestApi, contentType string) bool {
	media := apigwMediaType(contentType)
	for _, t := range api.BinaryMediaTypes {
		t = strings.ReplaceAll(t, "~1", "/")
		if t == "*/*" || t == media {
			return true
		}
		if prefix, ok := strings.CutSuffix(t, "/*"); ok && strings.HasPrefix(media, prefix+"/") {
			return true
		}
	}
	return false
}

// apigwProxyResponse reads a Lambda proxy integration's output; any other
// shape is the function's error, which API Gateway answers with 502.
func apigwProxyResponse(payload []byte) (gateway.Response, error) {
	var out map[string]json.RawMessage
	if err := json.Unmarshal(payload, &out); err != nil {
		return gateway.Response{}, err
	}
	for k := range out {
		switch k {
		case "statusCode", "headers", "multiValueHeaders", "body", "isBase64Encoded", "cookies":
		default:
			return gateway.Response{}, fmt.Errorf("unexpected member %q", k)
		}
	}
	status := http.StatusOK
	if raw, ok := out["statusCode"]; ok {
		var code any
		_ = json.Unmarshal(raw, &code)
		n, err := strconv.Atoi(strings.TrimSuffix(fmt.Sprint(code), ".0"))
		if err != nil || n < 100 || n > 599 {
			return gateway.Response{}, fmt.Errorf("statusCode %s is not an HTTP status", raw)
		}
		status = n
	}
	header := http.Header{}
	if raw, ok := out["headers"]; ok && string(raw) != "null" {
		var headers map[string]any
		if err := json.Unmarshal(raw, &headers); err != nil {
			return gateway.Response{}, fmt.Errorf("headers: %w", err)
		}
		for k, v := range headers {
			header.Set(k, fmt.Sprint(v))
		}
	}
	if raw, ok := out["multiValueHeaders"]; ok && string(raw) != "null" {
		var headers map[string][]any
		if err := json.Unmarshal(raw, &headers); err != nil {
			return gateway.Response{}, fmt.Errorf("multiValueHeaders: %w", err)
		}
		for k, values := range headers {
			header.Del(k)
			for _, v := range values {
				header.Add(k, fmt.Sprint(v))
			}
		}
	}
	var body []byte
	if raw, ok := out["body"]; ok && string(raw) != "null" {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return gateway.Response{}, fmt.Errorf("body is not a string")
		}
		body = []byte(s)
		var encoded bool
		if raw, ok := out["isBase64Encoded"]; ok {
			_ = json.Unmarshal(raw, &encoded)
		}
		if encoded {
			decoded, err := base64.StdEncoding.DecodeString(s)
			if err != nil {
				return gateway.Response{}, fmt.Errorf("body is not base64: %w", err)
			}
			body = decoded
		}
	}
	return gateway.Response{Status: status, Header: header, Body: body}, nil
}

// apigwIntegrationResponse selects the integration response for the
// integration's answer and maps it into the method response. A proxy
// integration's answer is the method response already.
func apigwIntegrationResponse(_ context.Context, x *apigwExecution) error {
	in := x.method.MethodIntegration
	if in.Type == "AWS_PROXY" || in.Type == "HTTP_PROXY" {
		return nil
	}
	selector := strconv.Itoa(x.integration.Status)
	target, _ := apigwParseServiceURI(in.Uri)
	if in.Type == "AWS" && target.service == "lambda" && strings.HasSuffix(target.path, "/invocations") {
		selector = x.functionError
	}
	chosen, ok := apigwSelectIntegrationResponse(in.IntegrationResponses, selector)
	if !ok {
		return apigwConfigurationError(x, "No match for output mapping and no default output mapping configured. Endpoint Response Status Code: %d", x.integration.Status)
	}
	if _, ok := x.method.MethodResponses[chosen.StatusCode]; !ok {
		return apigwConfigurationError(x, "Output mapping refers to an invalid method response: %s", chosen.StatusCode)
	}
	status, _ := strconv.Atoi(chosen.StatusCode)
	header := http.Header{}
	for _, target := range apigwSortedKeys(chosen.ResponseParameters) {
		name, ok := strings.CutPrefix(target, "method.response.header.")
		if !ok {
			continue
		}
		if value, ok := apigwResponseMappingValue(x, chosen.ResponseParameters[target]); ok {
			header.Set(name, value)
		}
	}
	body, binary, err := apigwConvertPayload(x, x.integration.Body, apigwIsBinary(x.api, x.integration.Header.Get("Content-Type")), apigwResponseTarget(x, chosen.ContentHandling))
	if err != nil {
		return err
	}
	var contentType string
	accept := apigwMediaType(x.header.Get("Accept"))
	tmplType := ""
	if _, ok := chosen.ResponseTemplates[accept]; ok {
		tmplType = accept
	} else if _, ok := chosen.ResponseTemplates["application/json"]; ok {
		tmplType = "application/json"
	} else if keys := apigwSortedKeys(chosen.ResponseTemplates); len(keys) > 0 {
		tmplType = keys[0]
	}
	overrides := apigwOverrides{}
	if binary {
		tmplType = ""
	}
	if tmplType != "" {
		out, err := apigwRenderResponseTemplate(x, chosen.ResponseTemplates[tmplType], body, &overrides)
		if err != nil {
			return apigwConfigurationError(x, "Unable to transform response: %v", err)
		}
		body, contentType = []byte(out), tmplType
	} else {
		contentType = x.integration.Header.Get("Content-Type")
	}
	if contentType != "" && header.Get("Content-Type") == "" {
		header.Set("Content-Type", contentType)
	}
	if overrides.status != 0 {
		status = overrides.status
	}
	for k, v := range overrides.header {
		header.Set(k, v)
	}
	x.response = gateway.Response{Status: status, Header: header, Body: body}
	x.logf("Method response body after transformations: %s", body)
	x.logf("Method response headers: %s", apigwLogValues(url.Values(header)))
	return nil
}

// apigwOverrides is what a response template set in
// $context.responseOverride.
type apigwOverrides struct {
	status int
	header map[string]string
}

// apigwSelectIntegrationResponse matches the selector — the integration's
// status code, or a Lambda function's error message — against each
// integration response's selection pattern as a whole, falling back on the
// one without a pattern.
func apigwSelectIntegrationResponse(responses map[string]APIGWIntegrationResponse, selector string) (APIGWIntegrationResponse, bool) {
	codes := apigwSortedKeys(responses)
	sort.Strings(codes)
	var fallback *APIGWIntegrationResponse
	for _, code := range codes {
		ir := responses[code]
		if ir.SelectionPattern == "" {
			if fallback == nil {
				fallback = &ir
			}
			continue
		}
		re, err := regexp.Compile("^(?:" + ir.SelectionPattern + ")$")
		if err == nil && selector != "" && re.MatchString(selector) {
			return ir, true
		}
	}
	if fallback != nil {
		return *fallback, true
	}
	return APIGWIntegrationResponse{}, false
}

// apigwResponseMappingValue reads an integration response mapping's source.
func apigwResponseMappingValue(x *apigwExecution, source string) (string, bool) {
	if rest, ok := strings.CutPrefix(source, "integration.response."); ok {
		switch {
		case rest == "body":
			return string(x.integration.Body), true
		case strings.HasPrefix(rest, "body."):
			return apigwBodyJSONPath(x.integration.Body, "$."+strings.TrimPrefix(rest, "body."))
		case strings.HasPrefix(rest, "header."):
			v := x.integration.Header.Values(strings.TrimPrefix(rest, "header."))
			if len(v) == 0 {
				return "", false
			}
			return v[len(v)-1], true
		case strings.HasPrefix(rest, "multivalueheader."):
			v := x.integration.Header.Values(strings.TrimPrefix(rest, "multivalueheader."))
			return strings.Join(v, ","), len(v) > 0
		}
		return "", false
	}
	return apigwMappingValue(x, source)
}

func apigwLogMap(m map[string]string) string {
	parts := make([]string, 0, len(m))
	for _, k := range apigwSortedKeys(m) {
		parts = append(parts, k+"="+m[k])
	}
	return "{" + strings.Join(parts, ", ") + "}"
}

func apigwLogValues(v url.Values) string {
	parts := make([]string, 0, len(v))
	for _, k := range apigwSortedKeys(v) {
		parts = append(parts, k+"="+strings.Join(v[k], ","))
	}
	return "{" + strings.Join(parts, ", ") + "}"
}
