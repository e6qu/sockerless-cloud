package main

import (
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/e6qu/sockerless-cloud/sim/gateway"
)

// Amazon API Gateway's execute-api data plane for HTTP APIs. A stage is
// served at https://<api-id>.execute-api.<region>.amazonaws.com/<stage>/,
// the $default stage at the root, from the definition its deployment froze:
// API Gateway selects the stage and the route, authorizes the request,
// transforms it into the integration's request, calls the integration and
// transforms its answer, each step a stage of a gateway.Pipeline.

// apigwv2MaxPayload is the 10 MB payload limit of an HTTP API request.
const apigwv2MaxPayload = 10485760

type apigwv2Execution struct {
	deployed     apigwv2DeployedApi
	deploymentID string
	stage        APIGWv2Stage
	route        APIGWv2Route
	integration  APIGWv2Integration

	// The request.
	httpMethod  string
	rawPath     string // a payload format 2.0 rawPath: the path within the endpoint or mapping
	requestPath string // the path the client sent
	path        string // the path without the stage, decoded
	rawQuery    string
	query       url.Values
	header      http.Header
	body        []byte
	pathParams  map[string]string
	domainName  string
	sourceIP    string
	requestID   string
	requestTime time.Time
	began       time.Time
	// basePathMatched is the API mapping a custom domain name request
	// matched.
	basePathMatched string
	credential      string

	// What authorization established.
	iam             *lambdaURLCaller
	jwtClaims       map[string]any
	jwtScopes       []string
	principalID     string
	lambdaContext   map[string]any
	authorizerError string

	// The integration's request and answer.
	endpoint gateway.Request
	// client carries a private integration's request through its VPC link.
	client             *http.Client
	integrationStatus  int
	integrationError   string
	integrationLatency int64
	integrationCalled  bool
	// awsRequestID is the request ID an AWS service integration answered with.
	awsRequestID string
	response     gateway.Response

	// The reply.
	status          int
	responseLength  int64
	responseLatency int64
	errorMessage    string
	errorType       string

	trace *gateway.Trace
}

func (x *apigwv2Execution) logf(format string, args ...any) { x.trace.Logf(format, args...) }

func (x *apigwv2Execution) apiID() string { return x.deployed.Api.ApiId }

// routeARN is the execute-api ARN of the route the request reached, which
// an IAM policy, a Lambda authorizer's policy and a Lambda function's
// resource policy name: the method and path, or $default for the $default
// route.
func (x *apigwv2Execution) routeARN() string {
	if x.route.RouteKey == "$default" {
		return awsRegionalARN("execute-api", x.apiID()+"/"+x.stage.StageName+"/$default")
	}
	return apigwExecuteARN(x.apiID(), x.stage.StageName, x.httpMethod, x.path)
}

// apigwv2RequestID is an HTTP API request ID, 15 characters and a padding
// sign, as the apigw-requestid header carries it.
func apigwv2RequestID() string {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
	b := make([]byte, 15)
	for i := range b {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		if err != nil {
			panic(err)
		}
		b[i] = alphabet[n.Int64()]
	}
	return string(b) + "="
}

// apigwv2Refusal is an answer API Gateway gives itself.
func apigwv2Refusal(status int, message string) *gateway.Refusal {
	return &gateway.Refusal{Status: status, Message: message}
}

func apigwv2InternalError(err error) *gateway.Refusal {
	return &gateway.Refusal{Status: http.StatusInternalServerError, Message: "Internal Server Error", Err: err}
}

func apigwv2NewExecution(r *http.Request, hostname string) *apigwv2Execution {
	x := &apigwv2Execution{
		header:      r.Header.Clone(),
		httpMethod:  r.Method,
		rawPath:     r.URL.EscapedPath(),
		requestPath: r.URL.EscapedPath(),
		rawQuery:    r.URL.RawQuery,
		query:       r.URL.Query(),
		domainName:  hostname,
		requestID:   apigwv2RequestID(),
		requestTime: time.Now().UTC(),
		began:       time.Now(),
		trace:       gateway.NewTrace(),
	}
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		x.sourceIP = host
	}
	return x
}

func apigwv2ServeExecuteAPI(w http.ResponseWriter, r *http.Request, hostname string) {
	apiID, _ := apigwExecuteAPIID(hostname)
	x := apigwv2NewExecution(r, hostname)
	rec := &apigwv2Recorder{ResponseWriter: w}
	defer apigwv2Observe(x, rec)
	w = rec
	escaped, ok := apigwv2SelectStage(x, apiID)
	if !ok {
		apigwv2WriteRefusal(w, x, apigwv2Refusal(http.StatusNotFound, "Not Found"))
		return
	}
	if x.deployed.Api.DisableExecuteApiEndpoint {
		apigwv2WriteRefusal(w, x, apigwv2Refusal(http.StatusForbidden, "Forbidden"))
		return
	}
	apigwv2ServeSelected(w, r, x, escaped)
}

// apigwv2ServeCustomDomain serves a request a custom domain name mapped to
// an HTTP API stage. A payload format 2.0 rawPath leaves the mapped base path
// out; format 1.0's path keeps it.
func apigwv2ServeCustomDomain(w http.ResponseWriter, r *http.Request, hostname string, t apigwCustomTarget) {
	x := apigwv2NewExecution(r, hostname)
	x.rawPath, x.basePathMatched = t.path, t.basePathMatched
	rec := &apigwv2Recorder{ResponseWriter: w}
	defer apigwv2Observe(x, rec)
	w = rec
	stage, ok := apigwv2Stages.Get(apigwv2StoreKey(t.apiID, t.stage))
	if !ok || !apigwv2UseStage(x, t.apiID, stage, t.path) {
		apigwv2WriteRefusal(w, x, apigwv2Refusal(http.StatusNotFound, "Not Found"))
		return
	}
	apigwv2ServeSelected(w, r, x, t.path)
}

func apigwv2ServeSelected(w http.ResponseWriter, r *http.Request, x *apigwv2Execution, escaped string) {
	body, err := io.ReadAll(io.LimitReader(r.Body, apigwv2MaxPayload+1))
	if err != nil {
		apigwv2WriteRefusal(w, x, apigwv2Refusal(http.StatusBadRequest, "Bad Request"))
		return
	}
	if len(body) > apigwv2MaxPayload {
		apigwv2WriteRefusal(w, x, apigwv2Refusal(http.StatusRequestEntityTooLarge, "Request Entity Too Large"))
		return
	}
	x.body = body
	if apigwv2IsPreflight(x) {
		apigwv2WritePreflight(w, x)
		return
	}
	if !apigwv2SelectRoute(x, escaped) {
		apigwv2WriteRefusal(w, x, apigwv2Refusal(http.StatusNotFound, "Not Found"))
		return
	}
	if !apigwAccountAdmit() || !apigwv2Admit(x) {
		apigwv2WriteRefusal(w, x, apigwv2Refusal(http.StatusTooManyRequests, "Too Many Requests"))
		return
	}
	if len(r.Header.Values("Authorization")) > 0 || r.URL.Query().Has("X-Amz-Signature") {
		x.credential = iamAccessKeyIDFromRequest(r)
	}
	pipeline := gateway.Pipeline[*apigwv2Execution]{
		Authorize: func(ctx context.Context, x *apigwv2Execution) error {
			return apigwv2Authorize(ctx, r, x)
		},
		TransformRequest:  apigwv2IntegrationRequest,
		CallBackend:       apigwv2CallIntegration,
		TransformResponse: apigwv2IntegrationResponse,
	}
	if err := pipeline.Run(r.Context(), x.trace, x); err != nil {
		refusal, ok := gateway.AsRefusal(err)
		if !ok {
			refusal = apigwv2InternalError(err)
		}
		apigwv2WriteRefusal(w, x, refusal)
		return
	}
	apigwv2WriteResponse(w, x)
}

// apigwv2SelectStage finds the stage a request names: the stage its first
// path segment names, else the $default stage, which serves the whole
// path. It returns the escaped path within the stage.
func apigwv2SelectStage(x *apigwv2Execution, apiID string) (string, bool) {
	first, rest, _ := strings.Cut(strings.TrimPrefix(x.rawPath, "/"), "/")
	escaped := ""
	stageName, err := url.PathUnescape(first)
	if err == nil && stageName != "" && stageName != "$default" {
		if s, ok := apigwv2Stages.Get(apigwv2StoreKey(apiID, stageName)); ok {
			x.stage, escaped = s, "/"+rest
		}
	}
	if x.stage.StageName == "" {
		s, ok := apigwv2Stages.Get(apigwv2StoreKey(apiID, "$default"))
		if !ok {
			return "", false
		}
		x.stage, escaped = s, x.rawPath
		if escaped == "" {
			escaped = "/"
		}
	}
	if !apigwv2UseStage(x, apiID, x.stage, escaped) {
		return "", false
	}
	return escaped, true
}

// apigwv2UseStage points x at the deployment a stage serves and the decoded
// path within it.
func apigwv2UseStage(x *apigwv2Execution, apiID string, stage APIGWv2Stage, escaped string) bool {
	if stage.DeploymentId == "" {
		return false
	}
	deployed, ok := apigwv2DeployedApis.Get(apigwv2StoreKey(apiID, stage.DeploymentId))
	if !ok {
		return false
	}
	x.stage, x.deployed, x.deploymentID = stage, deployed, stage.DeploymentId
	decoded, err := url.PathUnescape(escaped)
	if err != nil {
		decoded = escaped
	}
	x.path = decoded
	return true
}

var apigwv2RouteTables sync.Map // deployment key → *gateway.Table[int]

// apigwv2RouteTable returns the route table of a deployment, whose definition
// never changes once frozen. Each route's target is its index in the
// deployment's routes.
func apigwv2RouteTable(x *apigwv2Execution) *gateway.Table[int] {
	key := apigwv2StoreKey(x.apiID(), x.deploymentID)
	if cached, ok := apigwv2RouteTables.Load(key); ok {
		if table, ok := cached.(*gateway.Table[int]); ok {
			return table
		}
	}
	table := &gateway.Table[int]{}
	for i, rt := range x.deployed.Routes {
		method, path, ok := strings.Cut(rt.RouteKey, " ")
		if !ok {
			continue
		}
		// The control plane only accepts route keys the table parses.
		_ = table.Add(method, path, i)
	}
	apigwv2RouteTables.Store(key, table)
	return table
}

// apigwv2SelectRoute picks the most specific route — a full match, then a
// greedy path variable, the exact method over ANY — and the $default route
// when no other matches.
func apigwv2SelectRoute(x *apigwv2Execution, escaped string) bool {
	match, ok, _ := apigwv2RouteTable(x).Match(x.httpMethod, escaped)
	switch {
	case ok:
		x.route, x.pathParams = x.deployed.Routes[match.Route.Target], match.Params
	default:
		found := false
		for _, rt := range x.deployed.Routes {
			if rt.RouteKey == "$default" {
				x.route, found = rt, true
				break
			}
		}
		if !found {
			return false
		}
	}
	id, ok := strings.CutPrefix(x.route.Target, "integrations/")
	if !ok {
		return false
	}
	x.integration, ok = x.deployed.Integrations[id]
	return ok
}

var (
	apigwv2BucketsMu sync.Mutex
	apigwv2Buckets   = map[string]*apigwBucket{}
)

// apigwv2Admit takes a token from the route's throttle: the stage's route
// settings for the route key, else its default route settings.
func apigwv2Admit(x *apigwv2Execution) bool {
	settings, ok := x.stage.RouteSettings[x.route.RouteKey]
	if !ok || (settings.ThrottlingBurstLimit == nil && settings.ThrottlingRateLimit == nil) {
		if x.stage.DefaultRouteSettings == nil {
			return true
		}
		settings = *x.stage.DefaultRouteSettings
	}
	if settings.ThrottlingBurstLimit == nil && settings.ThrottlingRateLimit == nil {
		return true
	}
	burst, rate := 0, 0.0
	if settings.ThrottlingBurstLimit != nil {
		burst = *settings.ThrottlingBurstLimit
	}
	if settings.ThrottlingRateLimit != nil {
		rate = *settings.ThrottlingRateLimit
	}
	now := time.Now()
	key := fmt.Sprintf("%s/%s/%s|%g|%d", x.apiID(), x.stage.StageName, x.route.RouteKey, rate, burst)
	apigwv2BucketsMu.Lock()
	defer apigwv2BucketsMu.Unlock()
	b, ok := apigwv2Buckets[key]
	if !ok {
		b = &apigwBucket{tokens: float64(burst), at: now}
		apigwv2Buckets[key] = b
	}
	b.tokens = min(float64(burst), b.tokens+now.Sub(b.at).Seconds()*rate)
	b.at = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// apigwv2IsPreflight reports a CORS preflight request API Gateway answers
// itself: an OPTIONS request with an origin and the method it asks about,
// to an API with a CORS configuration.
func apigwv2IsPreflight(x *apigwv2Execution) bool {
	return x.deployed.Api.CorsConfiguration != nil && x.httpMethod == http.MethodOptions &&
		x.header.Get("Origin") != "" && x.header.Get("Access-Control-Request-Method") != ""
}

// apigwv2AllowedOrigin is the Access-Control-Allow-Origin value for the
// request's origin: * for a configuration that allows every origin, the
// origin itself for one it names or whose scheme it allows.
func apigwv2AllowedOrigin(cors *APIGWv2Cors, origin string) (string, bool) {
	if cors == nil || origin == "" {
		return "", false
	}
	for _, allowed := range cors.AllowOrigins {
		switch {
		case allowed == "*":
			return "*", true
		case strings.EqualFold(allowed, origin):
			return origin, true
		case strings.HasSuffix(allowed, "://*") && strings.HasPrefix(strings.ToLower(origin), strings.ToLower(strings.TrimSuffix(allowed, "*"))):
			return origin, true
		}
	}
	return "", false
}

func apigwv2WritePreflight(w http.ResponseWriter, x *apigwv2Execution) {
	cors := x.deployed.Api.CorsConfiguration
	header := w.Header()
	if origin, ok := apigwv2AllowedOrigin(cors, x.header.Get("Origin")); ok {
		header.Set("Access-Control-Allow-Origin", origin)
		if len(cors.AllowMethods) > 0 {
			header.Set("Access-Control-Allow-Methods", strings.Join(cors.AllowMethods, ","))
		}
		if len(cors.AllowHeaders) > 0 {
			header.Set("Access-Control-Allow-Headers", strings.Join(cors.AllowHeaders, ","))
		}
		if cors.AllowCredentials {
			header.Set("Access-Control-Allow-Credentials", "true")
		}
		if cors.MaxAge != nil {
			header.Set("Access-Control-Max-Age", strconv.Itoa(*cors.MaxAge))
		}
		if origin != "*" {
			header.Add("Vary", "Origin")
		}
	}
	header.Set("Apigw-Requestid", x.requestID)
	w.WriteHeader(http.StatusNoContent)
}

// apigwv2CORSHeaders replaces the integration's CORS headers with the API's
// configuration, for a request that carries an origin.
func apigwv2CORSHeaders(x *apigwv2Execution, header http.Header) {
	cors := x.deployed.Api.CorsConfiguration
	if cors == nil {
		return
	}
	for name := range header {
		if strings.HasPrefix(strings.ToLower(name), "access-control-") {
			header.Del(name)
		}
	}
	origin, ok := apigwv2AllowedOrigin(cors, x.header.Get("Origin"))
	if !ok {
		return
	}
	header.Set("Access-Control-Allow-Origin", origin)
	if cors.AllowCredentials {
		header.Set("Access-Control-Allow-Credentials", "true")
	}
	if len(cors.ExposeHeaders) > 0 {
		header.Set("Access-Control-Expose-Headers", strings.Join(cors.ExposeHeaders, ","))
	}
	if origin != "*" {
		header.Add("Vary", "Origin")
	}
}

// apigwv2WriteRefusal answers a request API Gateway refused or could not
// complete with {"message": ...}.
func apigwv2WriteRefusal(w http.ResponseWriter, x *apigwv2Execution, refusal *gateway.Refusal) {
	x.logf("Execution failed: %s", refusal.Message)
	x.errorMessage, x.errorType = refusal.Message, refusal.Kind
	if refusal.Err != nil && x.integrationError == "" {
		x.integrationError = refusal.Err.Error()
	}
	header := w.Header()
	for k, values := range refusal.Header {
		for _, v := range values {
			header.Add(k, v)
		}
	}
	apigwv2CORSHeaders(x, header)
	header.Set("Content-Type", "application/json")
	header.Set("Apigw-Requestid", x.requestID)
	w.WriteHeader(refusal.Status)
	_, _ = io.WriteString(w, `{"message":`+apigwJSONString(refusal.Message)+`}`)
}

func apigwv2WriteResponse(w http.ResponseWriter, x *apigwv2Execution) {
	header := w.Header()
	for k, values := range x.response.Header {
		header[k] = values
	}
	gateway.StripHopByHop(header)
	header.Del("Content-Length")
	apigwv2CORSHeaders(x, header)
	header.Set("Apigw-Requestid", x.requestID)
	status := x.response.Status
	if status == 0 {
		status = http.StatusOK
	}
	w.WriteHeader(status)
	if x.httpMethod != http.MethodHead {
		_, _ = w.Write(x.response.Body)
	}
}

// apigwv2ContextValue reads a $context variable.
func apigwv2ContextValue(x *apigwv2Execution, name string) (string, bool) {
	if claim, ok := strings.CutPrefix(name, "authorizer.claims."); ok {
		v, ok := x.jwtClaims[claim]
		if !ok {
			return "", false
		}
		return apigwv2ClaimString(v), true
	}
	if name == "authorizer.error" {
		return x.authorizerError, x.authorizerError != ""
	}
	if name == "authorizer.principalId" && x.principalID != "" {
		return x.principalID, true
	}
	if key, ok := strings.CutPrefix(name, "authorizer."); ok {
		v, ok := x.lambdaContext[key]
		if !ok {
			return "", false
		}
		return apigwv2ClaimString(v), true
	}
	if field, ok := strings.CutPrefix(name, "identity."); ok {
		switch field {
		case "sourceIp":
			return x.sourceIP, true
		case "userAgent":
			return x.header.Get("User-Agent"), true
		}
		if x.iam == nil {
			return "", false
		}
		switch field {
		case "accountId":
			return x.iam.AccountID, true
		case "caller":
			return x.iam.CallerID, true
		case "user":
			return x.iam.UserID, true
		case "userArn":
			return x.iam.UserArn, true
		}
		return "", false
	}
	switch name {
	case "accountId":
		return awsAccountID(), true
	case "apiId":
		return x.apiID(), true
	case "domainName":
		return x.domainName, true
	case "domainPrefix":
		return strings.SplitN(x.domainName, ".", 2)[0], true
	case "extendedRequestId", "requestId":
		return x.requestID, true
	case "httpMethod":
		return x.httpMethod, true
	case "path":
		return x.requestPath, true
	case "customDomain.basePathMatched":
		return x.basePathMatched, x.basePathMatched != ""
	case "protocol":
		return "HTTP/1.1", true
	case "requestTime":
		return x.requestTime.Format("02/Jan/2006:15:04:05 -0700"), true
	case "requestTimeEpoch":
		return strconv.FormatInt(x.requestTime.UnixMilli(), 10), true
	case "routeKey":
		return x.route.RouteKey, true
	case "stage":
		return x.stage.StageName, true
	case "integrationErrorMessage", "integration.error":
		return x.integrationError, x.integrationError != ""
	case "integrationStatus", "integration.integrationStatus":
		return apigwv2StatusString(x.integrationStatus)
	case "integration.status":
		return apigwv2StatusString(x.response.Status)
	case "integrationLatency", "integration.latency":
		if !x.integrationCalled {
			return "", false
		}
		return strconv.FormatInt(x.integrationLatency, 10), true
	case "integration.requestId", "awsEndpointRequestId":
		return x.awsRequestID, x.awsRequestID != ""
	case "status":
		return apigwv2StatusString(x.status)
	case "responseLength":
		return strconv.FormatInt(x.responseLength, 10), true
	case "responseLatency":
		return strconv.FormatInt(x.responseLatency, 10), true
	case "dataProcessed":
		return strconv.FormatInt(x.dataProcessed(), 10), true
	case "error.message":
		return x.errorMessage, x.errorMessage != ""
	case "error.messageString":
		if x.errorMessage == "" {
			return "", false
		}
		return strconv.Quote(x.errorMessage), true
	case "error.responseType":
		return x.errorType, x.errorType != ""
	}
	return "", false
}

// apigwv2ClaimString is how API Gateway passes a claim or context value
// on: a string as it is, anything else in its printed form.
func apigwv2ClaimString(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case nil:
		return ""
	}
	return fmt.Sprint(v)
}

// apigwv2HeaderValue reads a header, its values joined with commas.
func apigwv2HeaderValue(h http.Header, name string) (string, bool) {
	values := h.Values(name)
	if len(values) == 0 {
		return "", false
	}
	return strings.Join(values, ","), true
}

// apigwv2MapValue evaluates a parameter mapping value against the request,
// and against the integration's response when resp is set: a selection
// expression, a template of ${...} expressions, or a static value.
func apigwv2MapValue(x *apigwv2Execution, value string, resp *gateway.Response) string {
	if strings.Contains(value, "${") {
		var b strings.Builder
		rest := value
		for {
			start := strings.Index(rest, "${")
			if start < 0 {
				b.WriteString(rest)
				break
			}
			end := strings.Index(rest[start:], "}")
			if end < 0 {
				b.WriteString(rest)
				break
			}
			b.WriteString(rest[:start])
			expr := rest[start+2 : start+end]
			if v, ok := apigwv2Select(x, "$"+expr, resp); ok {
				b.WriteString(v)
			}
			rest = rest[start+end+1:]
		}
		return b.String()
	}
	if strings.HasPrefix(value, "$") {
		if v, ok := apigwv2Select(x, value, resp); ok {
			return v
		}
		if apigwv2IsSelection(value) {
			return ""
		}
	}
	return value
}

func apigwv2IsSelection(expr string) bool {
	for _, prefix := range []string{"$request.", "$response.", "$context.", "$stageVariables."} {
		if strings.HasPrefix(expr, prefix) {
			return true
		}
	}
	return false
}

// apigwv2SelectionBodyLimit is where API Gateway truncates a body before it
// applies a JSON path to it.
const apigwv2SelectionBodyLimit = 100 * 1024

func apigwv2Select(x *apigwv2Execution, expr string, resp *gateway.Response) (string, bool) {
	switch {
	case expr == "$request.body":
		return string(x.body), true
	case strings.HasPrefix(expr, "$request.body."):
		body := x.body
		if len(body) > apigwv2SelectionBodyLimit {
			body = body[:apigwv2SelectionBodyLimit]
		}
		return apigwBodyJSONPath(body, "$"+strings.TrimPrefix(expr, "$request.body"))
	case expr == "$request.path":
		return x.path, true
	case strings.HasPrefix(expr, "$request.path."):
		v, ok := x.pathParams[strings.TrimPrefix(expr, "$request.path.")]
		return v, ok
	case strings.HasPrefix(expr, "$request.header."):
		return apigwv2HeaderValue(x.header, strings.TrimPrefix(expr, "$request.header."))
	case strings.HasPrefix(expr, "$request.querystring."):
		values, ok := x.query[strings.TrimPrefix(expr, "$request.querystring.")]
		if !ok {
			return "", false
		}
		return strings.Join(values, ","), true
	case strings.HasPrefix(expr, "$context."):
		return apigwv2ContextValue(x, strings.TrimPrefix(expr, "$context."))
	case strings.HasPrefix(expr, "$stageVariables."):
		v, ok := x.stage.StageVariables[strings.TrimPrefix(expr, "$stageVariables.")]
		return v, ok
	case resp != nil && expr == "$response.body":
		return string(resp.Body), true
	case resp != nil && strings.HasPrefix(expr, "$response.body."):
		body := resp.Body
		if len(body) > apigwv2SelectionBodyLimit {
			body = body[:apigwv2SelectionBodyLimit]
		}
		return apigwBodyJSONPath(body, "$"+strings.TrimPrefix(expr, "$response.body"))
	case resp != nil && strings.HasPrefix(expr, "$response.header."):
		return apigwv2HeaderValue(resp.Header, strings.TrimPrefix(expr, "$response.header."))
	}
	return "", false
}
