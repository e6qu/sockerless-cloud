package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/gateway"
)

// Amazon API Gateway's execute-api data plane for WebSocket APIs. A client
// opens wss://<api-id>.execute-api.<region>.amazonaws.com/<stage>; the
// $connect route authorizes the opening handshake and its integration
// accepts or refuses it; each text message runs the route its route
// selection expression picks, $default when none matches; $disconnect runs
// once the connection has closed. A backend reaches a client through
// <stage>/@connections/<connection-id> on the same host.

const (
	apigwWSMaxFrame   = 32 * 1024
	apigwWSMaxMessage = 128 * 1024
	apigwWSIdle       = 10 * time.Minute
	apigwWSLifetime   = 2 * time.Hour
)

type apigwWSConnection struct {
	id           string
	deployed     apigwv2DeployedApi
	deploymentID string
	stage        APIGWv2Stage
	domainName   string
	sourceIP     string
	userAgent    string
	connectedAt  time.Time
	header       http.Header
	query        url.Values

	principalID        string
	authorizer         map[string]any
	usageIdentifierKey string
	iam                *lambdaURLCaller
	apiKey             *APIGWApiKey
	caller             apigwCaller

	ws       *wsConn
	mu       sync.Mutex
	active   time.Time
	idle     *time.Timer
	lifetime *time.Timer
	// serverClose is the close frame the server sent, which $disconnect
	// reports.
	serverClose *wsCloseError
}

var apigwWSConnections sync.Map // connection ID → *apigwWSConnection

func (c *apigwWSConnection) apiID() string { return c.deployed.Api.ApiId }

func (c *apigwWSConnection) routeARN(routeKey string) string {
	return awsRegionalARN("execute-api", c.apiID()+"/"+c.stage.StageName+"/"+routeKey)
}

// apigwWSEvent is one route request on a connection.
type apigwWSEvent struct {
	conn        *apigwWSConnection
	route       APIGWv2Route
	eventType   string // CONNECT, MESSAGE or DISCONNECT
	messageID   string
	requestID   string
	requestTime time.Time
	body        []byte
	// disconnect is the close a DISCONNECT event reports.
	disconnect *wsCloseError

	status             int
	refusal            *gateway.Refusal
	clientError        bool
	integrationCalled  bool
	integrationType    string
	integrationLatency int64
	integrationStatus  int
	integrationErr     error
	reply              []byte
	validationError    string
}

// refuse records the answer API Gateway gives an event itself. A 4xx
// refusal before the integration runs is a ClientError.
func (e *apigwWSEvent) refuse(refusal *gateway.Refusal) {
	e.status, e.refusal = refusal.Status, refusal
	e.clientError = !e.integrationCalled && refusal.Status >= 400 && refusal.Status < 500
}

func (c *apigwWSConnection) newEvent(route APIGWv2Route, eventType string, body []byte) *apigwWSEvent {
	e := &apigwWSEvent{conn: c, route: route, eventType: eventType, requestID: apigwv2RequestID(), requestTime: time.Now().UTC(), body: body}
	if eventType == "MESSAGE" {
		e.messageID = apigwv2RequestID()
	}
	return e
}

// apigwWSRequestContext is the requestContext of a proxy event and of a
// REQUEST authorizer's event.
func apigwWSRequestContext(e *apigwWSEvent) map[string]any {
	c := e.conn
	rc := map[string]any{
		"routeKey":          e.route.RouteKey,
		"eventType":         e.eventType,
		"extendedRequestId": e.requestID,
		"requestTime":       apigwv2Time(e.requestTime),
		"messageDirection":  "IN",
		"stage":             c.stage.StageName,
		"connectedAt":       c.connectedAt.UnixMilli(),
		"requestTimeEpoch":  e.requestTime.UnixMilli(),
		"identity":          map[string]any{"sourceIp": c.sourceIP},
		"requestId":         e.requestID,
		"domainName":        c.domainName,
		"connectionId":      c.id,
		"apiId":             c.apiID(),
	}
	if e.messageID != "" {
		rc["messageId"] = e.messageID
	}
	if e.disconnect != nil {
		rc["disconnectStatusCode"] = e.disconnect.code
		rc["disconnectReason"] = e.disconnect.reason
	}
	if c.principalID != "" || len(c.authorizer) > 0 {
		authorizer := map[string]any{"principalId": c.principalID}
		for k, v := range c.authorizer {
			authorizer[k] = v
		}
		rc["authorizer"] = authorizer
	}
	return rc
}

// apigwWSHeaders are a $connect event's headers, as the opening handshake
// carried them and with API Gateway's forwarding headers.
func apigwWSHeaders(c *apigwWSConnection) (map[string]string, map[string][]string) {
	single, multi := map[string]string{}, map[string][]string{}
	for name, values := range c.header {
		if len(values) == 0 {
			continue
		}
		single[name], multi[name] = values[len(values)-1], values
	}
	single["Host"], multi["Host"] = c.domainName, []string{c.domainName}
	return single, multi
}

func apigwWSQuery(q url.Values) (map[string]string, map[string][]string) {
	if len(q) == 0 {
		return nil, nil
	}
	single, multi := map[string]string{}, map[string][]string{}
	for k, values := range q {
		single[k], multi[k] = values[len(values)-1], values
	}
	return single, multi
}

// apigwWSProxyEvent is the event an AWS_PROXY integration receives: the
// opening handshake's headers and query string for $connect, the message
// body for a message, and the placeholder headers of a $disconnect event.
func apigwWSProxyEvent(e *apigwWSEvent) map[string]any {
	event := map[string]any{"requestContext": apigwWSRequestContext(e), "isBase64Encoded": false}
	switch e.eventType {
	case "CONNECT":
		event["headers"], event["multiValueHeaders"] = apigwWSHeaders(e.conn)
		if single, multi := apigwWSQuery(e.conn.query); single != nil {
			event["queryStringParameters"], event["multiValueQueryStringParameters"] = single, multi
		}
	case "DISCONNECT":
		host := e.conn.domainName
		event["headers"] = map[string]string{"Host": host, "x-api-key": "", "X-Forwarded-For": "", "x-restapi": ""}
		event["multiValueHeaders"] = map[string][]string{"Host": {host}, "x-api-key": {""}, "X-Forwarded-For": {""}, "x-restapi": {""}}
	case "MESSAGE":
		event["body"] = string(e.body)
	}
	return event
}

// apigwWSGatewayMessage is the message API Gateway sends a client itself.
func apigwWSGatewayMessage(e *apigwWSEvent, message string) []byte {
	out, _ := json.Marshal(struct {
		Message      string `json:"message"`
		ConnectionID string `json:"connectionId"`
		RequestID    string `json:"requestId"`
	}{message, e.conn.id, e.requestID})
	return out
}

func apigwv2ServeWebSocketAPI(w http.ResponseWriter, r *http.Request, hostname string) {
	apiID, _ := apigwExecuteAPIID(hostname)
	first, rest, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if first == "" {
		sim.WriteJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
		return
	}
	apigwWSServeStage(w, r, hostname, apiID, first, rest, true)
}

// apigwWSServeCustomDomain serves the WebSocket API stage a custom domain
// name's API mapping selects: apigateway-websocket-api-selection-expressions
// selects it by $request.basepath, and a backend reaches the stage's
// connections at the mapping's base path, as
// apigateway-how-to-call-websocket-api-connections has it drop the stage.
func apigwWSServeCustomDomain(w http.ResponseWriter, r *http.Request, hostname string, t apigwCustomTarget) {
	path, err := url.PathUnescape(t.path)
	if err != nil {
		sim.WriteJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
		return
	}
	stage, rest := t.stage, strings.TrimPrefix(path, "/")
	if stage == "" {
		stage, rest, _ = strings.Cut(rest, "/")
	}
	apigwWSServeStage(w, r, hostname, t.apiID, stage, rest, false)
}

// apigwWSServeStage serves a WebSocket API stage: the opening handshake at
// its root and @connections/<id> below it. The execute-api endpoint serves
// only while the API keeps it enabled.
func apigwWSServeStage(w http.ResponseWriter, r *http.Request, hostname, apiID, stageName, rest string, executeAPI bool) {
	notFound := func() { sim.WriteJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"}) }
	stage, ok := apigwv2Stages.Get(apigwv2StoreKey(apiID, stageName))
	if stageName == "" || !ok || stage.DeploymentId == "" {
		notFound()
		return
	}
	deployed, ok := apigwv2DeployedApis.Get(apigwv2StoreKey(apiID, stage.DeploymentId))
	if !ok {
		notFound()
		return
	}
	if executeAPI && deployed.Api.DisableExecuteApiEndpoint {
		sim.WriteJSON(w, http.StatusForbidden, map[string]string{"message": "Forbidden"})
		return
	}
	if id, ok := strings.CutPrefix(rest, "@connections/"); ok && id != "" && !strings.Contains(id, "/") {
		apigwWSServeConnections(w, r, apiID, stage.StageName, id)
		return
	}
	if rest != "" {
		notFound()
		return
	}
	if !wsIsUpgrade(r) {
		w.Header().Set("Sec-WebSocket-Version", "13")
		sim.WriteJSON(w, http.StatusUpgradeRequired, map[string]string{"message": "Upgrade Required"})
		return
	}
	c := &apigwWSConnection{
		id: apigwv2RequestID(), deployed: deployed, deploymentID: stage.DeploymentId, stage: stage,
		domainName: hostname, userAgent: r.UserAgent(), connectedAt: time.Now().UTC(),
		header: r.Header.Clone(), query: r.URL.Query(), caller: apigwCallerOf(r),
	}
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		c.sourceIP = host
	}
	c.header.Set("X-Forwarded-For", c.sourceIP)
	c.header.Set("X-Forwarded-Proto", "http")
	if r.TLS != nil {
		c.header.Set("X-Forwarded-Proto", "https")
	}
	if local, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr); ok {
		if _, port, err := net.SplitHostPort(local.String()); err == nil {
			c.header.Set("X-Forwarded-Port", port)
		}
	}
	extra, e, refusal := apigwWSConnect(r, c)
	if refusal != nil {
		for k, v := range refusal.Header {
			w.Header()[k] = v
		}
		sim.WriteJSON(w, refusal.Status, map[string]string{"message": refusal.Message})
		apigwWSObserve(e)
		return
	}
	e.status = http.StatusOK
	apigwWSObserve(e)
	ws, err := wsAccept(w, r, extra)
	if err != nil {
		return
	}
	c.ws = ws
	c.active = c.connectedAt
	apigwWSConnections.Store(c.id, c)
	c.idle = time.AfterFunc(apigwWSIdle, func() { c.close(wsCloseGoingAway, "Going away") })
	c.lifetime = time.AfterFunc(apigwWSLifetime, func() { c.close(wsCloseGoingAway, "Going away") })
	apigwWSRead(c)
}

// apigwWSConnect runs the $connect route: its authorization and its
// integration, whose answer accepts the connection with a 2xx status and
// may set handshake headers such as Sec-WebSocket-Protocol.
func apigwWSConnect(r *http.Request, c *apigwWSConnection) (http.Header, *apigwWSEvent, *gateway.Refusal) {
	route, ok := c.route("$connect")
	if !ok {
		route = APIGWv2Route{RouteKey: "$connect"}
	}
	e := c.newEvent(route, "CONNECT", nil)
	if !ok {
		return nil, e, nil
	}
	refuse := func(refusal *gateway.Refusal) (http.Header, *apigwWSEvent, *gateway.Refusal) {
		e.refuse(refusal)
		return nil, e, refusal
	}
	switch route.AuthorizationType {
	case "AWS_IAM":
		if refusal := apigwWSAuthorizeIAM(r, c); refusal != nil {
			return refuse(refusal)
		}
	case "CUSTOM":
		if refusal := apigwWSAuthorizeLambda(r.Context(), e); refusal != nil {
			return refuse(refusal)
		}
	}
	if route.ApiKeyRequired {
		if refusal := apigwWSRequireAPIKey(c); refusal != nil {
			return refuse(refusal)
		}
	}
	if route.Target == "" {
		return nil, e, nil
	}
	resp, err := apigwWSIntegrate(r.Context(), e)
	if err != nil {
		return refuse(&gateway.Refusal{Status: http.StatusInternalServerError, Message: "Internal server error", Err: err})
	}
	if resp.Status < 200 || resp.Status > 299 {
		return refuse(&gateway.Refusal{Status: resp.Status, Message: http.StatusText(resp.Status)})
	}
	extra := http.Header{}
	for name, values := range resp.Header {
		switch http.CanonicalHeaderKey(name) {
		case "Upgrade", "Connection", "Sec-Websocket-Accept", "Content-Length", "Content-Type", "Transfer-Encoding":
			continue
		}
		extra[http.CanonicalHeaderKey(name)] = values
	}
	return extra, e, nil
}

func (c *apigwWSConnection) route(key string) (APIGWv2Route, bool) {
	for _, rt := range c.deployed.Routes {
		if rt.RouteKey == key {
			return rt, true
		}
	}
	return APIGWv2Route{}, false
}

// apigwWSAuthorizeIAM verifies the opening handshake's Signature Version 4
// signature and the caller's execute-api:Invoke permission on $connect.
func apigwWSAuthorizeIAM(r *http.Request, c *apigwWSConnection) *gateway.Refusal {
	forbidden := &gateway.Refusal{Status: http.StatusForbidden, Message: "Forbidden"}
	if iamAccessKeyIDFromRequest(r) == "" {
		return forbidden
	}
	result, sigErr := sigv4Verify(r, nil)
	if sigErr != nil {
		return &gateway.Refusal{Status: http.StatusForbidden, Message: sigErr.message}
	}
	if result == sigv4NoCredential {
		return forbidden
	}
	c.caller.verified = true
	denial, allowed, registered := iamAuthorizeDenial(r, "execute-api:Invoke", c.routeARN("$connect"), nil)
	if !registered {
		return &gateway.Refusal{Status: http.StatusForbidden, Message: "The security token included in the request is invalid."}
	}
	if denial.Explicit || !allowed {
		return forbidden
	}
	caller := lambdaURLCallerFor(iamAccessKeyIDFromRequest(r))
	c.iam = &caller
	return nil
}

// apigwWSIdentityValue reads a WebSocket identity source,
// route.request.header.<name> or route.request.querystring.<name>.
func apigwWSIdentityValue(c *apigwWSConnection, source string) string {
	if name, ok := strings.CutPrefix(source, "route.request.header."); ok {
		return c.header.Get(name)
	}
	if name, ok := strings.CutPrefix(source, "route.request.querystring."); ok {
		return c.query.Get(name)
	}
	return ""
}

// apigwWSAuthorizeLambda runs the $connect route's REQUEST authorizer: its
// policy must allow the route's ARN, which ends in $connect.
func apigwWSAuthorizeLambda(ctx context.Context, e *apigwWSEvent) *gateway.Refusal {
	c := e.conn
	internal := func(err error) *gateway.Refusal {
		return &gateway.Refusal{Status: http.StatusInternalServerError, Message: "Internal server error", Err: err}
	}
	a, ok := c.deployed.Authorizers[e.route.AuthorizerId]
	if !ok {
		return internal(errors.New("the route's authorizer does not exist"))
	}
	identity := make([]string, 0, len(a.IdentitySource))
	for _, source := range a.IdentitySource {
		v := apigwWSIdentityValue(c, source)
		if v == "" {
			return &gateway.Refusal{Status: http.StatusUnauthorized, Message: "Unauthorized"}
		}
		identity = append(identity, v)
	}
	ttl := time.Duration(a.AuthorizerResultTtlInSeconds) * time.Second
	cacheKey := c.apiID() + "/" + a.AuthorizerId + "/" + strings.Join(identity, "\x00")
	if ttl > 0 {
		apigwv2AuthorizerCacheMu.Lock()
		cached, hit := apigwv2AuthorizerCache[cacheKey]
		apigwv2AuthorizerCacheMu.Unlock()
		if hit && time.Now().Before(cached.expires) {
			return apigwWSAdmit(c, cached)
		}
	}
	path, err := apigwv2LambdaPath(a.AuthorizerUri)
	if err != nil {
		return internal(err)
	}
	event := map[string]any{"type": "REQUEST", "methodArn": c.routeARN("$connect"), "requestContext": apigwWSRequestContext(e)}
	event["headers"], event["multiValueHeaders"] = apigwWSHeaders(c)
	event["queryStringParameters"], event["multiValueQueryStringParameters"] = apigwWSQuery(c.query)
	if event["queryStringParameters"] == nil {
		event["queryStringParameters"], event["multiValueQueryStringParameters"] = map[string]string{}, map[string][]string{}
	}
	stageVars := c.stage.StageVariables
	if stageVars == nil {
		stageVars = map[string]string{}
	}
	event["stageVariables"] = stageVars
	payload, err := json.Marshal(event)
	if err != nil {
		return internal(err)
	}
	actor := awsActor{Service: "apigateway.amazonaws.com", Source: awsRegionalARN("execute-api", c.apiID()+"/authorizers/"+a.AuthorizerId), Role: a.AuthorizerCredentialsArn}
	status, header, body, err := awsCall(ctx, actor, "lambda", http.MethodPost, path, http.Header{"Content-Type": {"application/json"}}, payload)
	if err != nil || status >= 400 {
		return internal(errors.New(apigwCallFailure(status, body, err)))
	}
	if header.Get("X-Amz-Function-Error") != "" {
		var fnErr struct {
			ErrorMessage string `json:"errorMessage"`
		}
		if json.Unmarshal(body, &fnErr) == nil && fnErr.ErrorMessage == "Unauthorized" {
			return &gateway.Refusal{Status: http.StatusUnauthorized, Message: "Unauthorized"}
		}
		return internal(fmt.Errorf("the authorizer failed: %s", body))
	}
	var out struct {
		PrincipalID        any             `json:"principalId"`
		PolicyDocument     json.RawMessage `json:"policyDocument"`
		Context            map[string]any  `json:"context"`
		UsageIdentifierKey string          `json:"usageIdentifierKey"`
	}
	if err := json.Unmarshal(body, &out); err != nil || out.PrincipalID == nil || len(out.PolicyDocument) == 0 || string(out.PolicyDocument) == "null" {
		return internal(fmt.Errorf("the response from the Lambda authorizer is invalid: %s", body))
	}
	policy := string(out.PolicyDocument)
	if strings.HasPrefix(policy, `"`) {
		_ = json.Unmarshal(out.PolicyDocument, &policy)
	}
	result := apigwv2AuthorizerResult{
		authorized:         apigwPolicyDecision(policy, c.routeARN("$connect")) == "allowed",
		principalID:        fmt.Sprint(out.PrincipalID),
		context:            out.Context,
		usageIdentifierKey: out.UsageIdentifierKey,
	}
	if ttl > 0 {
		result.expires = time.Now().Add(ttl)
		apigwv2AuthorizerCacheMu.Lock()
		apigwv2AuthorizerCache[cacheKey] = result
		apigwv2AuthorizerCacheMu.Unlock()
	}
	return apigwWSAdmit(c, result)
}

func apigwWSAdmit(c *apigwWSConnection, result apigwv2AuthorizerResult) *gateway.Refusal {
	if !result.authorized {
		return &gateway.Refusal{Status: http.StatusForbidden, Message: "Forbidden"}
	}
	c.principalID, c.authorizer, c.usageIdentifierKey = result.principalID, result.context, result.usageIdentifierKey
	return nil
}

// touch records the client's activity, which keeps an idle connection open.
func (c *apigwWSConnection) touch() {
	c.mu.Lock()
	c.active = time.Now().UTC()
	c.mu.Unlock()
	c.idle.Reset(apigwWSIdle)
}

func (c *apigwWSConnection) lastActive() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.active
}

// close starts a closing handshake the server initiates; the reading
// goroutine finishes it when the client answers or wsCloseAwait passes.
func (c *apigwWSConnection) close(code int, reason string) {
	c.mu.Lock()
	if c.serverClose != nil {
		c.mu.Unlock()
		return
	}
	c.serverClose = &wsCloseError{code: code, reason: reason}
	c.mu.Unlock()
	_ = c.ws.writeClose(code, reason)
	_ = c.ws.conn.SetReadDeadline(time.Now().Add(wsCloseAwait))
}

func (c *apigwWSConnection) closedByServer() *wsCloseError {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.serverClose
}

// apigwWSRead reads the client's messages until the connection closes, then
// runs $disconnect.
func apigwWSRead(c *apigwWSConnection) {
	reader := wsMessageReader{c: c.ws, maxFrame: apigwWSMaxFrame, maxMessage: apigwWSMaxMessage, activity: c.touch}
	var ended *wsCloseError
	for ended == nil {
		message, err := reader.next()
		if err == nil {
			go apigwWSMessage(c, message)
			continue
		}
		var clientClose *wsClientClose
		var serverClose *wsCloseError
		switch {
		case c.closedByServer() != nil:
			ended = c.closedByServer()
		case errors.As(err, &clientClose):
			_ = c.ws.writeClose(clientClose.code, "")
			ended = &wsCloseError{code: clientClose.code, reason: clientClose.reason}
			if clientClose.code == wsCloseNoStatus {
				ended.reason = "Client-side close frame status not set"
			}
		case errors.As(err, &serverClose):
			c.mu.Lock()
			c.serverClose = serverClose
			c.mu.Unlock()
			_ = c.ws.writeClose(serverClose.code, serverClose.reason)
			c.ws.awaitClose()
			ended = serverClose
		default:
			ended = &wsCloseError{code: wsCloseAbnormal, reason: "Connection closed abnormally"}
		}
	}
	_ = c.ws.conn.Close()
	c.idle.Stop()
	c.lifetime.Stop()
	apigwWSConnections.Delete(c.id)
	route, ok := c.route("$disconnect")
	if !ok || route.Target == "" {
		return
	}
	e := c.newEvent(route, "DISCONNECT", nil)
	e.disconnect = ended
	e.status = http.StatusOK
	if _, err := apigwWSIntegrate(context.Background(), e); err != nil {
		e.refuse(&gateway.Refusal{Status: http.StatusInternalServerError, Message: "Internal server error", Err: err})
	}
	apigwWSObserve(e)
}

// apigwWSMessage runs the route a message selects and, for a route with a
// route response, sends the integration's answer back.
func apigwWSMessage(c *apigwWSConnection, message []byte) {
	key, _ := apigwWSEvaluate(c.deployed.Api.RouteSelectionExpression, message, nil)
	route, ok := c.route(key)
	if !ok || strings.HasPrefix(key, "$") {
		route, ok = c.route("$default")
	}
	if !ok {
		route = APIGWv2Route{RouteKey: key}
	}
	e := c.newEvent(route, "MESSAGE", message)
	e.status = http.StatusOK
	defer func() {
		apigwWSObserve(e)
		if e.reply != nil {
			_ = c.ws.writeText(e.reply)
		}
	}()
	if !ok {
		e.refuse(&gateway.Refusal{Status: http.StatusForbidden, Message: "Forbidden"})
		e.reply = apigwWSGatewayMessage(e, "Forbidden")
		return
	}
	if !apigwv2Admit(&apigwv2Execution{deployed: c.deployed, stage: c.stage, route: route}) {
		e.refuse(&gateway.Refusal{Status: http.StatusTooManyRequests, Message: "Too Many Requests"})
		c.close(1008, "Too Many Requests")
		return
	}
	if route.Target == "" {
		e.refuse(&gateway.Refusal{Status: http.StatusInternalServerError, Message: "Internal server error"})
		e.reply = apigwWSGatewayMessage(e, "Internal server error")
		return
	}
	if !apigwWSValidate(e) {
		return
	}
	resp, err := apigwWSIntegrate(context.Background(), e)
	if err != nil {
		e.refuse(&gateway.Refusal{Status: http.StatusInternalServerError, Message: "Internal server error", Err: err})
		e.reply = apigwWSGatewayMessage(e, "Internal server error")
		return
	}
	if apigwWSTwoWay(c, route) && len(resp.Body) > 0 {
		e.reply = resp.Body
	}
}

// apigwWSTwoWay reports a route with a $default route response, the only
// route response a WebSocket API takes.
func apigwWSTwoWay(c *apigwWSConnection, route APIGWv2Route) bool {
	for _, rr := range c.deployed.RouteResponses[route.RouteId] {
		if rr.RouteResponseKey == "$default" {
			return true
		}
	}
	return false
}
