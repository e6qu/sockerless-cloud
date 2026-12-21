package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/gateway"
	"github.com/e6qu/sockerless-cloud/sim/lbplane"
)

// Amazon API Gateway's execute-api data plane for REST APIs; HTTP APIs share
// the host and apigwv2ServeExecuteAPI serves them. A REST API stage is
// served at https://<api-id>.execute-api.<region>.amazonaws.com/<stage>/,
// from the definition its deployment froze: the request is routed to a
// method, authorized, mapped into the integration request, sent to the
// integration, and its answer mapped into the method response, each step
// a stage of a gateway.Pipeline that TestInvokeMethod runs too.

const apigwExecuteDomain = ".amazonaws.com"

// apigwMaxPayload is the 10 MB payload limit of a REST API request and
// response, which REQUEST_TOO_LARGE reports.
const apigwMaxPayload = 10485760

// apigwDefaultIntegrationTimeout is an integration's timeout when it names
// none, 29 seconds.
const apigwDefaultIntegrationTimeout = 29 * time.Second

func registerAPIGatewayExecuteAPI(srv *sim.Server) {
	srv.WrapHandler(lbplane.HostRouter{
		Domains: []string{apigwExecuteDomain},
		Route: func(r *http.Request, hostname string) (http.Handler, bool) {
			if ep, _, ok := ec2EndpointArrivedThrough(r); ok {
				return apigwRouteThroughEndpoint(ep, hostname)
			}
			if ep, ok := apigwVPCEndpointHost(hostname); ok {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { apigwServeVPCEndpoint(w, r, ep, hostname) }), true
			}
			apiID, ok := apigwExecuteAPIID(hostname)
			if !ok {
				return nil, false
			}
			if api, ep, ok := apigwPrivateAlias(apiID); ok {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { apigwServePrivate(w, r, api, ep, hostname) }), true
			}
			if api, ok := apigwRestApis.Get(apiID); ok {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { apigwServeExecuteAPI(w, r, api, hostname) }), true
			}
			if api, ok := apigwv2Apis.Get(apiID); ok {
				switch api.ProtocolType {
				case "HTTP":
					return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { apigwv2ServeExecuteAPI(w, r, hostname) }), true
				case "WEBSOCKET":
					return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { apigwv2ServeWebSocketAPI(w, r, hostname) }), true
				}
			}
			return nil, false
		},
	}.Wrap)
}

// apigwExecuteAPIID returns the API a default endpoint host names,
// <api-id>.execute-api.<region>.amazonaws.com.
func apigwExecuteAPIID(hostname string) (string, bool) {
	id, rest, ok := strings.Cut(hostname, ".execute-api.")
	if !ok || rest != awsRegion()+apigwExecuteDomain || id == "" || strings.Contains(id, ".") {
		return "", false
	}
	return id, true
}

// apigwExecution is one request's way through an API: the method request,
// the integration request and response, the method response, and what the
// stages learned on the way.
type apigwExecution struct {
	api          APIGWRestApi
	deploymentID string
	stage        string
	stageVars    map[string]string
	settings     map[string]APIGWMethodSetting
	deployed     apigwDeployedApi
	resourceID   string
	resourcePath string
	method       APIGWMethod
	testInvoke   bool

	// The method request.
	httpMethod  string
	path        string // without the stage
	rawQuery    string
	query       url.Values
	header      http.Header
	body        []byte
	pathParams  map[string]string
	domainName  string
	requestPath string // the path the client sent
	sourceIP    string
	requestID   string
	extendedID  string
	// customDomain marks a request a custom domain name mapped; lowerHeaders
	// marks one whose domain has multi-level mappings, which lowercase every
	// header name.
	customDomain bool
	lowerHeaders bool
	requestTime  time.Time
	credential   string // the access key that signed the request, if one did
	// The interface VPC endpoint a private API's request came through, and
	// its VPC.
	sourceVpce string
	sourceVpc  string
	// The caller's address in the VPC, for a request a node of the endpoint
	// carried, and the private custom domain name that mapped the request.
	vpcSourceIP  string
	viaDomainArn string

	// What authorization established.
	identity           map[string]any
	authorizer         map[string]any
	usageIdentifierKey string
	apiKey             *APIGWApiKey
	// Why the request body failed its model, as
	// $context.error.validationErrorString reports it.
	validationError string
	// cacheReady marks a stage whose cache cluster is available;
	// cacheControlIgnored marks a Cache-Control header the caller had no
	// right to send.
	cacheReady          bool
	cacheControlIgnored bool
	// A cache hit's method response needs no integration; a miss's cache
	// key and expiry are where its response goes.
	cacheHit     bool
	cacheKey     string
	cacheExpires time.Time

	// What the stage's logs and metrics report: the reply's status, length
	// and latency, the integration's latency and AWS call status, and the
	// gateway response that refused the request.
	stageAccessLog        *APIGWAccessLogSettings
	status                int
	responseLength        int64
	responseLatency       int64
	integrationCalled     bool
	integrationLatency    int64
	integrationCallStatus int
	refusal               *gateway.Refusal

	// The integration request and the integration's answer.
	endpoint      gateway.Request
	integration   gateway.Response
	functionError string // a Lambda function error's errorMessage

	// The method response.
	response gateway.Response

	trace *gateway.Trace
}

func (x *apigwExecution) logf(format string, args ...any) { x.trace.Logf(format, args...) }

// apigwMethodARN is the execute-api ARN of the method the request reached,
// which an IAM policy, a resource policy and a Lambda authorizer's policy
// name.
func (x *apigwExecution) methodARN() string {
	return apigwExecuteARN(x.api.Id, x.stage, x.httpMethod, x.path)
}

func apigwExecuteARN(apiID, stage, method, path string) string {
	return awsRegionalARN("execute-api", apiID+"/"+stage+"/"+method+"/"+strings.TrimPrefix(path, "/"))
}

func apigwNewExecution(r *http.Request, api APIGWRestApi, hostname string) *apigwExecution {
	x := &apigwExecution{
		api:         api,
		header:      r.Header.Clone(),
		httpMethod:  r.Method,
		rawQuery:    r.URL.RawQuery,
		query:       r.URL.Query(),
		domainName:  hostname,
		requestPath: r.URL.EscapedPath(),
		requestID:   sim.NewUUID(),
		extendedID:  apigwExtendedRequestID(),
		requestTime: time.Now().UTC(),
		trace:       gateway.NewTrace(),
	}
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		x.sourceIP = host
	}
	return x
}

func apigwServeExecuteAPI(w http.ResponseWriter, r *http.Request, api APIGWRestApi, hostname string) {
	x := apigwNewExecution(r, api, hostname)
	if api.DisableExecuteApiEndpoint || apigwPrivate(api) {
		apigwWriteGatewayResponse(w, x, &gateway.Refusal{Kind: "ACCESS_DENIED", Status: http.StatusForbidden, Message: "Forbidden"})
		return
	}
	apigwServeStage(w, r, x, "", r.URL.EscapedPath())
}

// apigwServeCustomDomainRest serves a request a custom domain name mapped to
// a REST API stage; the default endpoint's switch does not apply to it.
func apigwServeCustomDomainRest(w http.ResponseWriter, r *http.Request, api APIGWRestApi, hostname string, t apigwCustomTarget) {
	x := apigwNewExecution(r, api, hostname)
	x.customDomain, x.lowerHeaders = true, t.lowerHeaders
	apigwServeStage(w, r, x, t.stage, t.path)
}

// apigwServeStage serves the escaped path within a stage; an empty stage
// name means the path's first segment names the stage.
func apigwServeStage(w http.ResponseWriter, r *http.Request, x *apigwExecution, stageName, escaped string) {
	api := x.api
	if stageName == "" {
		stage, rest, _ := strings.Cut(strings.TrimPrefix(escaped, "/"), "/")
		stageName, _ = url.PathUnescape(stage)
		escaped = "/" + rest
	}
	st, ok := apigwStages.Get(apigwStageKey(api.Id, stageName))
	if !ok || stageName == "" {
		apigwWriteGatewayResponse(w, x, &gateway.Refusal{Kind: "MISSING_AUTHENTICATION_TOKEN", Status: http.StatusForbidden, Message: "Forbidden"})
		return
	}
	deployed, ok := apigwDeployedApis.Get(apigwDeploymentKey(api.Id, st.DeploymentId))
	if !ok {
		apigwWriteGatewayResponse(w, x, &gateway.Refusal{Kind: "MISSING_AUTHENTICATION_TOKEN", Status: http.StatusForbidden, Message: "Forbidden"})
		return
	}
	x.stage, x.deploymentID, x.stageVars, x.deployed = stageName, st.DeploymentId, st.Variables, deployed
	x.settings, x.stageAccessLog = st.MethodSettings, st.AccessLogSettings
	rec := &apigwv2Recorder{ResponseWriter: w}
	w = rec
	defer apigwObserve(x, rec)
	x.cacheReady = st.CacheClusterEnabled && st.CacheClusterStatus == "AVAILABLE"
	x.path = escaped
	body, err := io.ReadAll(io.LimitReader(r.Body, apigwMaxPayload+1))
	if err != nil {
		apigwWriteGatewayResponse(w, x, &gateway.Refusal{Kind: "DEFAULT_4XX", Status: http.StatusBadRequest, Message: "Bad Request", Err: err})
		return
	}
	if len(body) > apigwMaxPayload {
		apigwWriteGatewayResponse(w, x, &gateway.Refusal{Kind: "REQUEST_TOO_LARGE", Status: http.StatusRequestEntityTooLarge, Message: fmt.Sprintf("HTTP content length exceeded %d bytes", apigwMaxPayload)})
		return
	}
	x.body = body
	match, ok, _ := apigwRoutes(api.Id, st.DeploymentId, deployed).Match(r.Method, x.path)
	if !ok {
		apigwWriteGatewayResponse(w, x, &gateway.Refusal{Kind: "MISSING_AUTHENTICATION_TOKEN", Status: http.StatusForbidden, Message: "Missing Authentication Token"})
		return
	}
	x.resourcePath, x.pathParams = match.Route.Template, match.Params
	x.method = deployed.Paths[x.resourcePath][match.Route.Method]
	x.resourceID = deployed.ResourceIds[x.resourcePath]
	if len(r.Header.Values("Authorization")) > 0 || r.URL.Query().Has("X-Amz-Signature") {
		x.credential = iamAccessKeyIDFromRequest(r)
	}
	err = apigwPipeline(r).Run(r.Context(), x.trace, x)
	if err != nil {
		apigwWriteGatewayResponse(w, x, apigwRefusalOf(err))
		return
	}
	apigwWriteMethodResponse(w, x)
}

// apigwPipeline is the stages a request passes; the HTTP request r is what
// AWS_IAM authorization verifies the signature of.
func apigwPipeline(r *http.Request) gateway.Pipeline[*apigwExecution] {
	return gateway.Pipeline[*apigwExecution]{
		Authorize: func(ctx context.Context, x *apigwExecution) error {
			return apigwAuthorize(ctx, r, x)
		},
		TransformRequest: func(ctx context.Context, x *apigwExecution) error {
			if err := apigwIntegrationRequest(ctx, x); err != nil {
				return err
			}
			return apigwCacheLookup(r, x)
		},
		CallBackend: func(ctx context.Context, x *apigwExecution) error {
			if x.cacheHit {
				return nil
			}
			return apigwCallIntegration(ctx, x)
		},
		TransformResponse: func(ctx context.Context, x *apigwExecution) error {
			if x.cacheHit {
				return nil
			}
			if err := apigwIntegrationResponse(ctx, x); err != nil {
				return err
			}
			apigwCacheStore(x)
			return nil
		},
	}
}

func apigwRefusalOf(err error) *gateway.Refusal {
	if refusal, ok := gateway.AsRefusal(err); ok {
		return refusal
	}
	return &gateway.Refusal{Kind: "DEFAULT_5XX", Status: http.StatusInternalServerError, Message: "Internal server error", Err: err}
}

var apigwRouteTables sync.Map // deployment key → *gateway.Table[string]

// apigwRoutes returns the route table of a deployment, whose definition
// never changes once frozen.
func apigwRoutes(apiID, deploymentID string, deployed apigwDeployedApi) *gateway.Table[string] {
	key := apigwDeploymentKey(apiID, deploymentID)
	if cached, ok := apigwRouteTables.Load(key); ok {
		if table, ok := cached.(*gateway.Table[string]); ok {
			return table
		}
	}
	table := apigwRouteTable(deployed.Paths)
	apigwRouteTables.Store(key, table)
	return table
}

func apigwRouteTable(paths map[string]map[string]APIGWMethod) *gateway.Table[string] {
	table := &gateway.Table[string]{}
	for path, methods := range paths {
		for verb := range methods {
			// The resource tree only holds templates API Gateway accepted.
			_ = table.Add(verb, path, path)
		}
	}
	return table
}

func apigwExtendedRequestID() string {
	return strings.ToUpper(apigwRandomLower(1)) + apigwRandomLower(7) + "="
}

// apigwGatewayErrorTypes is the x-amzn-ErrorType API Gateway sends with each
// gateway response type.
var apigwGatewayErrorTypes = map[string]string{
	"ACCESS_DENIED":                  "AccessDeniedException",
	"API_CONFIGURATION_ERROR":        "InternalServerErrorException",
	"AUTHORIZER_CONFIGURATION_ERROR": "AuthorizerConfigurationException",
	"AUTHORIZER_FAILURE":             "AuthorizerFailureException",
	"BAD_REQUEST_PARAMETERS":         "BadRequestException",
	"BAD_REQUEST_BODY":               "BadRequestException",
	"EXPIRED_TOKEN":                  "ExpiredTokenException",
	"INTEGRATION_FAILURE":            "InternalServerErrorException",
	"INTEGRATION_TIMEOUT":            "InternalServerErrorException",
	"INVALID_API_KEY":                "ForbiddenException",
	"INVALID_SIGNATURE":              "InvalidSignatureException",
	"MISSING_AUTHENTICATION_TOKEN":   "MissingAuthenticationTokenException",
	"QUOTA_EXCEEDED":                 "LimitExceededException",
	"REQUEST_TOO_LARGE":              "RequestTooLargeException",
	"RESOURCE_NOT_FOUND":             "ResourceNotFoundException",
	"THROTTLED":                      "TooManyRequestsException",
	"UNAUTHORIZED":                   "UnauthorizedException",
	"UNSUPPORTED_MEDIA_TYPE":         "UnsupportedMediaTypeException",
	"DEFAULT_4XX":                    "BadRequestException",
	"DEFAULT_5XX":                    "InternalServerErrorException",
}

// apigwGatewayResponseFor is the response the API defines for a type, or the
// DEFAULT_4XX or DEFAULT_5XX one its status falls back on.
func apigwGatewayResponseFor(responses []APIGWGatewayResponse, responseType string, status int) (APIGWGatewayResponse, bool) {
	fallback := "DEFAULT_5XX"
	if status < 500 {
		fallback = "DEFAULT_4XX"
	}
	var found *APIGWGatewayResponse
	for i := range responses {
		switch responses[i].ResponseType {
		case responseType:
			return responses[i], true
		case fallback:
			found = &responses[i]
		}
	}
	if found != nil {
		return *found, true
	}
	return APIGWGatewayResponse{}, false
}

// apigwWriteGatewayResponse answers a request API Gateway refused or could
// not complete. The API's own gateway response for the type, or its
// default for the status class, sets the status, adds headers and renders
// the body; without one the body is {"message": ...}.
// apigwIAMDenial matches the refusal of an IAM or resource policy
// evaluation, whose default body names its member Message rather than
// message.
var apigwIAMDenial = regexp.MustCompile(`^User: \S+ is not authorized to perform: execute-api:Invoke on resource: `)

func apigwWriteGatewayResponse(w http.ResponseWriter, x *apigwExecution, refusal *gateway.Refusal) {
	x.refusal = refusal
	status := refusal.Status
	x.logf("Execution failed: %s", refusal.Message)
	header := w.Header()
	for k, values := range refusal.Header {
		for _, v := range values {
			header.Add(k, v)
		}
	}
	key := "message"
	if refusal.Kind == "ACCESS_DENIED" && apigwIAMDenial.MatchString(refusal.Message) {
		key = "Message"
	}
	body := fmt.Sprintf(`{%q:%s}`, key, apigwJSONString(refusal.Message))
	if refusal.Message == "" {
		body = `{"message":null}`
	}
	if custom, ok := apigwGatewayResponseFor(x.deployed.GatewayResponses, refusal.Kind, status); ok {
		if code, err := strconv.Atoi(custom.StatusCode); err == nil && code > 0 {
			status = code
		}
		for target, source := range custom.ResponseParameters {
			name, ok := strings.CutPrefix(target, "gatewayresponse.header.")
			if !ok {
				continue
			}
			if value, ok := apigwGatewayResponseValue(x, source); ok {
				header.Set(name, value)
			}
		}
		if tmpl, ok := apigwPickTemplate(custom.ResponseTemplates, "application/json"); ok {
			body = apigwSubstitute(x, tmpl, refusal)
		}
	}
	if errorType := apigwGatewayErrorTypes[refusal.Kind]; errorType != "" {
		header.Set("X-Amzn-ErrorType", errorType)
	}
	header.Set("Content-Type", "application/json")
	header.Set("X-Amzn-RequestId", x.requestID)
	header.Set("X-Amz-Apigw-Id", x.extendedID)
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

// apigwGatewayResponseValue reads a gateway response parameter's source: a
// quoted static value, a method request parameter, a stage variable or a
// context variable.
func apigwGatewayResponseValue(x *apigwExecution, source string) (string, bool) {
	if len(source) >= 2 && source[0] == '\'' && source[len(source)-1] == '\'' {
		return source[1 : len(source)-1], true
	}
	if name, ok := strings.CutPrefix(source, "stageVariables."); ok {
		v, ok := x.stageVars[name]
		return v, ok
	}
	if name, ok := strings.CutPrefix(source, "context."); ok {
		v, ok := apigwContextValue(x, name)
		return v, ok
	}
	return apigwMethodRequestValue(x, source)
}

// apigwSubstitute renders a gateway response template, which substitutes
// $context, $stageVariables and method request parameters and evaluates
// nothing else.
func apigwSubstitute(x *apigwExecution, tmpl string, refusal *gateway.Refusal) string {
	var b strings.Builder
	for i := 0; i < len(tmpl); i++ {
		if tmpl[i] != '$' {
			b.WriteByte(tmpl[i])
			continue
		}
		end := i + 1
		for end < len(tmpl) && (isAPIGWVarChar(tmpl[end]) || tmpl[end] == '.') {
			end++
		}
		for end > i+1 && tmpl[end-1] == '.' {
			end--
		}
		ref := tmpl[i+1 : end]
		value, ok := "", false
		switch {
		case ref == "context.error.message":
			value, ok = refusal.Message, true
		case ref == "context.error.messageString":
			value, ok = apigwJSONString(refusal.Message), true
		case ref == "context.error.responseType":
			value, ok = refusal.Kind, true
		case ref == "context.error.validationErrorString":
			value, ok = x.validationError, true
		case strings.HasPrefix(ref, "context."):
			value, ok = apigwContextValue(x, strings.TrimPrefix(ref, "context."))
		case strings.HasPrefix(ref, "stageVariables."):
			value, ok = x.stageVars[strings.TrimPrefix(ref, "stageVariables.")]
		}
		if !ok {
			b.WriteString(tmpl[i:end])
		} else {
			b.WriteString(value)
		}
		i = end - 1
	}
	return b.String()
}

func isAPIGWVarChar(c byte) bool {
	return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

func apigwJSONString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// apigwWriteMethodResponse sends the method response the integration
// response mapped.
func apigwWriteMethodResponse(w http.ResponseWriter, x *apigwExecution) {
	header := w.Header()
	for k, values := range x.response.Header {
		for _, v := range values {
			header.Add(k, v)
		}
	}
	if header.Get("Content-Type") == "" {
		header.Set("Content-Type", "application/json")
	}
	header.Set("X-Amzn-RequestId", x.requestID)
	header.Set("X-Amz-Apigw-Id", x.extendedID)
	if x.cacheControlIgnored {
		header.Set("Warning", apigwCacheControlWarning)
	}
	w.WriteHeader(x.response.Status)
	_, _ = w.Write(x.response.Body)
}

// apigwContextValue is one $context variable by its dotted name.
func apigwContextValue(x *apigwExecution, name string) (string, bool) {
	v, ok := apigwLookup(apigwContext(x), strings.Split(name, "."))
	if !ok || v == nil {
		return "", false
	}
	switch t := v.(type) {
	case string:
		return t, true
	case map[string]any:
		return "", false
	}
	return fmt.Sprint(v), true
}

func apigwLookup(m map[string]any, path []string) (any, bool) {
	var cur any = m
	for _, p := range path {
		node, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		if cur, ok = node[p]; !ok {
			return nil, false
		}
	}
	return cur, true
}

// apigwContext is the $context map: the request context a mapping template,
// a parameter mapping and a Lambda proxy event's requestContext read.
func apigwContext(x *apigwExecution) map[string]any {
	identity := map[string]any{
		"sourceIp":                      x.sourceIP,
		"userAgent":                     x.header.Get("User-Agent"),
		"accountId":                     nil,
		"caller":                        nil,
		"user":                          nil,
		"userArn":                       nil,
		"accessKey":                     nil,
		"apiKey":                        nil,
		"apiKeyId":                      nil,
		"cognitoAuthenticationProvider": nil,
		"cognitoAuthenticationType":     nil,
		"cognitoIdentityId":             nil,
		"cognitoIdentityPoolId":         nil,
		"principalOrgId":                nil,
	}
	for k, v := range x.identity {
		identity[k] = v
	}
	if x.apiKey != nil {
		identity["apiKey"], identity["apiKeyId"] = x.apiKey.Value, x.apiKey.Id
	}
	if x.sourceVpce != "" {
		identity["vpceId"], identity["vpcId"] = x.sourceVpce, x.sourceVpc
	}
	authorizer := map[string]any{}
	for k, v := range x.authorizer {
		authorizer[k] = v
	}
	return map[string]any{
		"accountId":         awsAccountID(),
		"apiId":             x.api.Id,
		"authorizer":        authorizer,
		"deploymentId":      x.deploymentID,
		"domainName":        x.domainName,
		"domainPrefix":      strings.SplitN(x.domainName, ".", 2)[0],
		"extendedRequestId": x.extendedID,
		"httpMethod":        x.httpMethod,
		"identity":          identity,
		"path":              x.requestPath,
		"protocol":          "HTTP/1.1",
		"requestId":         x.requestID,
		"requestTime":       x.requestTime.Format("02/Jan/2006:15:04:05 -0700"),
		"requestTimeEpoch":  x.requestTime.UnixMilli(),
		"resourceId":        x.resourceID,
		"resourcePath":      x.resourcePath,
		"stage":             x.stage,
	}
}

// apigwMethodRequestValue reads method.request.{path,querystring,header,
// multivaluequerystring,multivalueheader}.<name> and method.request.body
// with an optional JSONPath.
func apigwMethodRequestValue(x *apigwExecution, source string) (string, bool) {
	rest, ok := strings.CutPrefix(source, "method.request.")
	if !ok {
		return "", false
	}
	if rest == "body" {
		return string(x.body), true
	}
	if expr, ok := strings.CutPrefix(rest, "body."); ok {
		return apigwBodyJSONPath(x.body, "$."+expr)
	}
	location, name, ok := strings.Cut(rest, ".")
	if !ok {
		return "", false
	}
	switch location {
	case "path":
		v, ok := x.pathParams[name]
		return v, ok
	case "querystring":
		values, ok := x.query[name]
		if !ok || len(values) == 0 {
			return "", false
		}
		return values[len(values)-1], true
	case "multivaluequerystring":
		values, ok := x.query[name]
		return strings.Join(values, ","), ok && len(values) > 0
	case "header":
		values := x.header.Values(name)
		if len(values) == 0 {
			return "", false
		}
		return values[len(values)-1], true
	case "multivalueheader":
		values := x.header.Values(name)
		return strings.Join(values, ","), len(values) > 0
	}
	return "", false
}

// apigwPickTemplate chooses the mapping template for a content type: its
// own, or else none.
func apigwPickTemplate(templates map[string]string, contentType string) (string, bool) {
	if len(templates) == 0 {
		return "", false
	}
	if t, ok := templates[contentType]; ok {
		return t, true
	}
	for k, t := range templates {
		if strings.EqualFold(k, contentType) {
			return t, true
		}
	}
	return "", false
}

// apigwSortedKeys lists a map's keys in order, so logs and events render
// the same way each time.
func apigwSortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
