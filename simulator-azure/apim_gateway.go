package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/gateway"
	"github.com/e6qu/sockerless-cloud/sim/lbplane"
)

// API Management's gateway serves a service's APIs at its gatewayUrl. It
// matches the request to an API by path and to an operation by method and
// URL template, admits the caller by subscription key
// (apim-subscriptions.md.gz), and runs the policy sections of the global,
// product, API and operation scopes (apim-policies.md.gz), in which
// forward-request calls the backend.

var (
	apimServicesByGatewayHost sim.GenerationIndex[APIMService]
	apimAPIsByService         sim.GenerationIndex[APIMApi]
	apimOperationsByAPI       sim.GenerationIndex[APIMOperation]
	apimGatewayHTTPClient     = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	apimGatewayFollowClient   = &http.Client{}
)

const (
	apimDefaultKeyHeader = "Ocp-Apim-Subscription-Key"
	apimDefaultKeyQuery  = "subscription-key"
	// forward-request waits 300 seconds by default (apim-forward-request-policy.md.gz).
	apimDefaultForwardTimeout = 300 * time.Second
	apimMaxBackendBody        = 1 << 40
)

func registerAPIMGateway(srv *sim.Server) {
	srv.WrapHandler(lbplane.HostRouter{Route: apimGatewayRoute}.Wrap)
}

func apimGatewayRoute(_ *http.Request, hostname string) (http.Handler, bool) {
	svc, ok := apimServiceByGatewayHost(hostname)
	if !ok {
		return nil, false
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { apimServe(w, r, svc) }), true
}

// apimParentKey indexes a child resource by the ID of its parent, the part of
// its own ID before sep.
func apimParentKey[T any](sep string, idOf func(T) string) func(T) []string {
	return func(v T) []string {
		id := idOf(v)
		i := strings.LastIndex(id, sep)
		if i < 0 {
			return nil
		}
		return []string{strings.ToLower(id[:i])}
	}
}

func apimServiceByGatewayHost(hostname string) (APIMService, bool) {
	if !strings.Contains(hostname, ".azure-api.") {
		return APIMService{}, false
	}
	return apimServicesByGatewayHost.Lookup(apimServices, strings.ToLower(hostname), func(s APIMService) []string {
		raw, _ := s.Properties["gatewayUrl"].(string)
		u, err := url.Parse(raw)
		if err != nil || u.Hostname() == "" {
			return nil
		}
		return []string{strings.ToLower(u.Hostname())}
	})
}

// apimURL is a request URL as policies see and change it.
type apimURL struct {
	Scheme string
	Host   string
	Port   int
	Path   string
	Query  *apimQuery
}

func (u apimURL) String() string {
	host := u.Host
	defaultPort := u.Scheme == "http" && u.Port == 80 || u.Scheme == "https" && u.Port == 443
	if !defaultPort && u.Port != 0 {
		host += ":" + strconv.Itoa(u.Port)
	}
	return u.Scheme + "://" + host + u.Path + u.Query.String()
}

func apimParseURL(raw string) (apimURL, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return apimURL{}, err
	}
	port := 0
	if p := u.Port(); p != "" {
		port, _ = strconv.Atoi(p)
	} else if u.Scheme == "https" {
		port = 443
	} else if u.Scheme == "http" {
		port = 80
	}
	return apimURL{Scheme: u.Scheme, Host: u.Hostname(), Port: port, Path: u.EscapedPath(), Query: apimParseQuery(u.RawQuery)}, nil
}

// apimQuery keeps a query's parameters in the order the request gave them.
type apimQuery struct {
	names  []string
	values map[string][]string
}

func apimParseQuery(raw string) *apimQuery {
	q := &apimQuery{values: map[string][]string{}}
	for _, pair := range strings.Split(raw, "&") {
		if pair == "" {
			continue
		}
		name, value, _ := strings.Cut(pair, "=")
		if n, err := url.QueryUnescape(name); err == nil {
			name = n
		}
		if v, err := url.QueryUnescape(value); err == nil {
			value = v
		}
		q.add(name, value)
	}
	return q
}

func (q *apimQuery) add(name, value string) {
	if _, ok := q.values[name]; !ok {
		q.names = append(q.names, name)
	}
	q.values[name] = append(q.values[name], value)
}

func (q *apimQuery) set(name string, values []string) {
	if _, ok := q.values[name]; !ok {
		q.names = append(q.names, name)
	}
	q.values[name] = values
}

func (q *apimQuery) del(name string) {
	if _, ok := q.values[name]; !ok {
		return
	}
	delete(q.values, name)
	for i, n := range q.names {
		if n == name {
			q.names = append(q.names[:i], q.names[i+1:]...)
			break
		}
	}
}

func (q *apimQuery) clone() *apimQuery {
	c := &apimQuery{names: append([]string(nil), q.names...), values: map[string][]string{}}
	for k, v := range q.values {
		c.values[k] = append([]string(nil), v...)
	}
	return c
}

// String is the query string with its leading "?", or empty.
func (q *apimQuery) String() string {
	if q == nil || len(q.names) == 0 {
		return ""
	}
	var parts []string
	for _, name := range q.names {
		for _, v := range q.values[name] {
			if v == "" {
				parts = append(parts, url.QueryEscape(name))
				continue
			}
			parts = append(parts, url.QueryEscape(name)+"="+url.QueryEscape(v))
		}
	}
	return "?" + strings.Join(parts, "&")
}

type apimMessage struct {
	Header http.Header
	Body   []byte
	// HasBody is false for a request that carried none, whose
	// context.Request.Body is null.
	HasBody bool
}

type apimResponse struct {
	apimMessage
	Status int
	Reason string
}

type apimLastError struct {
	Source, Reason, Message, Scope, Section, Path, PolicyID string
}

// apimFailure is an error the gateway raises, with the response a caller
// gets when on-error leaves it unchanged.
type apimFailure struct {
	apimLastError
	response *apimResponse
}

func (f *apimFailure) Error() string { return f.Source + ": " + f.Message }

// errApimReturn ends the pipeline with the response return-response or
// mock-response built.
var errApimReturn = errors.New("return response")

type apimExchange struct {
	r          *http.Request
	service    APIMService
	serviceID  string
	gatewayURL string

	api       *APIMApi
	apiName   string
	op        *APIMOperation
	opName    string
	params    map[string]string
	queryTmpl map[string]bool // query parameters the operation's template names
	product   *APIMProduct
	sub       *APIMSubscription
	subKey    string

	method      string
	backendBase apimURL
	relPath     string
	query       *apimQuery
	request     apimMessage
	original    apimURL
	backendID   string
	backendCred map[string]any

	response  *apimResponse
	variables map[string]any
	lastError *apimLastError
	requestID csGuid
	timestamp time.Time
	trace     *gateway.Trace

	scopes  []apimScope
	section string
	path    []string
}

type apimScope struct {
	name string
	doc  *apimPolicyDoc
}

// apimDefaultPolicy is the global policy a service starts with: forward-request
// in the backend section (apim-forward-request-policy.md.gz).
var apimDefaultPolicy = &apimPolicyDoc{Sections: map[string][]*apimPolicyNode{
	"inbound":  {},
	"backend":  {{Name: "forward-request"}},
	"outbound": {},
	"on-error": {},
}}

func apimJSONResponse(status int, message string) *apimResponse {
	body, _ := json.Marshal(struct {
		StatusCode int    `json:"statusCode"`
		Message    string `json:"message"`
	}{status, message})
	return &apimResponse{
		apimMessage: apimMessage{Header: http.Header{"Content-Type": {"application/json"}}, Body: body, HasBody: true},
		Status:      status,
	}
}

// The predefined errors of apim-error-handling-policies.md.gz.
func apimOperationNotFound() *apimFailure {
	return &apimFailure{
		apimLastError: apimLastError{Source: "configuration", Reason: "OperationNotFound", Message: "Unable to match incoming request to an operation.", Section: "inbound"},
		response:      apimJSONResponse(http.StatusNotFound, "Resource not found"),
	}
}

func apimInternalError(source, reason, message string) *apimFailure {
	return &apimFailure{
		apimLastError: apimLastError{Source: source, Reason: reason, Message: message},
		response:      apimJSONResponse(http.StatusInternalServerError, "Internal server error"),
	}
}

func apimServe(w http.ResponseWriter, r *http.Request, svc APIMService) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return
	}
	gatewayURL, _ := svc.Properties["gatewayUrl"].(string)
	original, err := apimParseURL(strings.TrimRight(gatewayURL, "/") + r.URL.EscapedPath() + apimQueryString(r.URL.RawQuery))
	if err != nil {
		apimWrite(w, apimJSONResponse(http.StatusBadRequest, "Bad Request"))
		return
	}
	hasBody := len(body) > 0 || r.ContentLength > 0 || len(r.TransferEncoding) > 0
	header := r.Header.Clone()
	gateway.StripHopByHop(header)
	x := &apimExchange{
		r: r, service: svc, serviceID: svc.ID, gatewayURL: strings.TrimRight(gatewayURL, "/"),
		method: r.Method, original: original, query: original.Query.clone(),
		request:   apimMessage{Header: header, Body: body, HasBody: hasBody},
		variables: map[string]any{}, requestID: csGuid(uuid.NewString()), timestamp: time.Now().UTC(),
		trace: gateway.NewTrace(),
	}
	global, err := x.scopeDoc(x.serviceID + "/policies/policy")
	if err != nil {
		apimWrite(w, x.fail(apimInternalError("configuration", "", err.Error())))
		return
	}
	if global == nil {
		global = apimDefaultPolicy
	}
	x.scopes = []apimScope{{"global", global}}
	if failure := x.route(); failure != nil {
		apimWrite(w, x.fail(failure))
		return
	}
	if failure := x.authorize(); failure != nil {
		apimWrite(w, x.fail(failure))
		return
	}
	if failure := x.loadScopes(); failure != nil {
		apimWrite(w, x.fail(failure))
		return
	}
	apimWrite(w, x.run(r.Context()))
}

func apimQueryString(raw string) string {
	if raw == "" {
		return ""
	}
	return "?" + raw
}

func (x *apimExchange) scopeDoc(policyPath string) (*apimPolicyDoc, error) {
	doc, _, err := apimStoredPolicy(x.serviceID, policyPath)
	return doc, err
}

// route finds the API by the longest path that prefixes the request's, then
// the operation by method and URL template.
func (x *apimExchange) route() *apimFailure {
	path := x.r.URL.EscapedPath()
	prefix := x.serviceID + "/apis/"
	var best *APIMApi
	bestLen := -1
	for _, a := range apimAPIsByService.LookupAll(apimApis, strings.ToLower(x.serviceID), apimParentKey("/apis/", func(a APIMApi) string { return a.ID })) {
		if !strings.HasPrefix(a.ID, prefix) || strings.Contains(a.Name, ";rev=") {
			continue
		}
		if current, ok := a.Properties["isCurrent"].(bool); ok && !current {
			continue
		}
		if set, _ := a.Properties["apiVersionSetId"].(string); set != "" {
			continue
		}
		if !apimAPIServesScheme(a, x.original.Scheme) {
			continue
		}
		apiPath, _ := a.Properties["path"].(string)
		apiPath = strings.Trim(apiPath, "/")
		trimmed := strings.TrimPrefix(path, "/")
		if apiPath != "" && trimmed != apiPath && !strings.HasPrefix(trimmed, apiPath+"/") {
			continue
		}
		if len(apiPath) > bestLen {
			a := a
			best, bestLen = &a, len(apiPath)
		}
	}
	if best == nil {
		return apimOperationNotFound()
	}
	x.api, x.apiName = best, best.Name
	apiPath, _ := best.Properties["path"].(string)
	apiPath = strings.Trim(apiPath, "/")
	rel := strings.TrimPrefix(strings.TrimPrefix(path, "/"), apiPath)
	if rel == "" {
		rel = "/"
	}
	if !strings.HasPrefix(rel, "/") {
		rel = "/" + rel
	}

	type opTarget struct {
		op    APIMOperation
		query []apimQueryTemplate
	}
	table := gateway.Table[opTarget]{}
	opPrefix := best.ID + "/operations/"
	for _, op := range apimOperationsByAPI.LookupAll(apimOperations, strings.ToLower(best.ID), apimParentKey("/operations/", func(o APIMOperation) string { return o.ID })) {
		if !strings.HasPrefix(op.ID, opPrefix) {
			continue
		}
		method, _ := op.Properties["method"].(string)
		template, _ := op.Properties["urlTemplate"].(string)
		pathPart, queryPart, _ := strings.Cut(template, "?")
		if method == "*" {
			method = gateway.AnyMethod
		}
		if err := table.Add(method, "/"+strings.TrimPrefix(pathPart, "/"), opTarget{op: op, query: apimParseQueryTemplate(queryPart)}); err != nil {
			continue
		}
	}
	match, ok, _ := table.Match(x.r.Method, rel)
	if !ok {
		return apimOperationNotFound()
	}
	params := map[string]string{}
	for k, v := range match.Params {
		params[k] = v
	}
	x.queryTmpl = map[string]bool{}
	for _, qt := range match.Route.Target.query {
		values, present := x.query.values[qt.name]
		if !present {
			return apimOperationNotFound()
		}
		x.queryTmpl[qt.name] = true
		if qt.param != "" {
			params[qt.param] = strings.Join(values, ",")
		} else if len(values) == 0 || values[0] != qt.literal {
			return apimOperationNotFound()
		}
	}
	op := match.Route.Target.op
	x.op, x.opName, x.params, x.relPath = &op, op.Name, params, rel

	serviceURL, _ := best.Properties["serviceUrl"].(string)
	if serviceURL != "" {
		base, err := apimParseURL(serviceURL)
		if err != nil {
			return apimInternalError("configuration", "", "the API's serviceUrl is not a URL")
		}
		x.backendBase = base
	}
	return nil
}

func apimAPIServesScheme(a APIMApi, scheme string) bool {
	protocols, ok := a.Properties["protocols"].([]any)
	if !ok || len(protocols) == 0 {
		return scheme == "https"
	}
	for _, p := range protocols {
		if s, _ := p.(string); strings.EqualFold(s, scheme) {
			return true
		}
	}
	return false
}

type apimQueryTemplate struct {
	name, param, literal string
}

func apimParseQueryTemplate(raw string) []apimQueryTemplate {
	var out []apimQueryTemplate
	for _, pair := range strings.Split(raw, "&") {
		if pair == "" {
			continue
		}
		name, value, _ := strings.Cut(pair, "=")
		t := apimQueryTemplate{name: name}
		if strings.HasPrefix(value, "{") && strings.HasSuffix(value, "}") {
			t.param = value[1 : len(value)-1]
		} else {
			t.literal = value
		}
		out = append(out, t)
	}
	return out
}

func (x *apimExchange) keyParameterNames() (header, query string) {
	header, query = apimDefaultKeyHeader, apimDefaultKeyQuery
	if names, ok := x.api.Properties["subscriptionKeyParameterNames"].(map[string]any); ok {
		if h, _ := names["header"].(string); h != "" {
			header = h
		}
		if q, _ := names["query"].(string); q != "" {
			query = q
		}
	}
	return header, query
}

// authorize admits the caller: a key for an active subscription whose scope
// covers the API, or no key where the API or one of its open products
// requires none.
func (x *apimExchange) authorize() *apimFailure {
	headerName, queryName := x.keyParameterNames()
	key := x.request.Header.Get(headerName)
	if key == "" {
		if values := x.query.values[queryName]; len(values) > 0 {
			key = values[0]
		}
	}
	required := true
	if v, ok := x.api.Properties["subscriptionRequired"].(bool); ok {
		required = v
	}
	if key == "" {
		if !required {
			return nil
		}
		if p, ok := x.openProduct(); ok {
			x.product = &p
			return nil
		}
		f := &apimFailure{
			apimLastError: apimLastError{Source: "authorization", Reason: "SubscriptionKeyNotFound",
				Message: "Access denied due to missing subscription key. Make sure to include subscription key when making requests to this API.", Section: "inbound"},
			response: apimJSONResponse(http.StatusUnauthorized, "Access denied due to missing subscription key. Make sure to include subscription key when making requests to an API."),
		}
		apiPath, _ := x.api.Properties["path"].(string)
		realm := x.gatewayURL
		if apiPath = strings.Trim(apiPath, "/"); apiPath != "" {
			realm += "/" + apiPath
		}
		f.response.Header.Set("WWW-Authenticate", `AzureApiManagementKey realm="`+realm+`",name="`+headerName+`",type="header"`)
		return f
	}
	invalid := &apimFailure{
		apimLastError: apimLastError{Source: "authorization", Reason: "SubscriptionKeyInvalid",
			Message: "Access denied due to invalid subscription key. Make sure to provide a valid key for an active subscription.", Section: "inbound"},
		response: apimJSONResponse(http.StatusUnauthorized, "Access denied due to invalid subscription key. Make sure to provide a valid key for an active subscription."),
	}
	prefix := x.serviceID + "/subscriptions/"
	for _, s := range apimSubscriptions.List() {
		if !strings.HasPrefix(s.ID, prefix) {
			continue
		}
		keys := apimSubscriptionKeysBody(s.ID)
		if key != keys["primaryKey"] && key != keys["secondaryKey"] {
			continue
		}
		if state, _ := s.Properties["state"].(string); state != "active" {
			return invalid
		}
		scope, _ := s.Properties["scope"].(string)
		product, covers := x.subscriptionCovers(scope)
		if !covers {
			return invalid
		}
		s := s
		x.sub, x.subKey, x.product = &s, key, product
		return nil
	}
	return invalid
}

// subscriptionCovers reports whether a subscription scope admits the API,
// and the product a product-scoped one brings.
func (x *apimExchange) subscriptionCovers(scope string) (*APIMProduct, bool) {
	scope = strings.TrimRight(scope, "/")
	if i := sim.CaseInsensitiveIndex(scope, x.serviceID); i >= 0 {
		scope = scope[i+len(x.serviceID):]
	}
	switch {
	case scope == "" || strings.EqualFold(scope, "/apis"):
		return nil, true
	case strings.HasPrefix(strings.ToLower(scope), "/apis/"):
		name, rev, revisioned := strings.Cut(scope[len("/apis/"):], ";rev=")
		if revisioned {
			if current, _ := x.api.Properties["apiRevision"].(string); current != rev {
				return nil, false
			}
		}
		return nil, strings.EqualFold(name, x.apiName)
	case strings.HasPrefix(strings.ToLower(scope), "/products/"):
		productID := x.serviceID + "/products/" + scope[len("/products/"):]
		p, ok := apimProducts.Get(productID)
		if !ok || !x.productHasAPI(p.ID) {
			return nil, false
		}
		return &p, true
	}
	return nil, false
}

func (x *apimExchange) productHasAPI(productID string) bool {
	for _, assoc := range apimProductApiAssociations() {
		if strings.EqualFold(assoc.productID, productID) && strings.EqualFold(assoc.apiID, x.api.ID) {
			return true
		}
	}
	return false
}

// openProduct is a published product holding the API that requires no
// subscription (apim-howto-add-products.md.gz).
func (x *apimExchange) openProduct() (APIMProduct, bool) {
	var open []APIMProduct
	for _, assoc := range apimProductApiAssociations() {
		if !strings.EqualFold(assoc.apiID, x.api.ID) {
			continue
		}
		p, ok := apimProducts.Get(assoc.productID)
		if !ok {
			continue
		}
		required, ok := p.Properties["subscriptionRequired"].(bool)
		state, _ := p.Properties["state"].(string)
		if ok && !required && state == "published" {
			open = append(open, p)
		}
	}
	if len(open) == 0 {
		return APIMProduct{}, false
	}
	sort.Slice(open, func(i, j int) bool { return open[i].ID < open[j].ID })
	return open[0], true
}

// loadScopes reads the product, API and operation policies. With an API,
// all-APIs or all-access subscription no product policy applies.
func (x *apimExchange) loadScopes() *apimFailure {
	if x.product != nil {
		doc, err := x.scopeDoc(x.product.ID + "/policies/policy")
		if err != nil {
			return apimInternalError("configuration", "", err.Error())
		}
		x.scopes = append(x.scopes, apimScope{"product", doc})
	}
	doc, err := x.scopeDoc(x.api.ID + "/policies/policy")
	if err != nil {
		return apimInternalError("configuration", "", err.Error())
	}
	x.scopes = append(x.scopes, apimScope{"api", doc})
	doc, err = x.scopeDoc(x.op.ID + "/policies/policy")
	if err != nil {
		return apimInternalError("configuration", "", err.Error())
	}
	x.scopes = append(x.scopes, apimScope{"operation", doc})
	return nil
}

// run executes inbound, backend and outbound, and on-error after any of
// them fails.
func (x *apimExchange) run(ctx context.Context) *apimResponse {
	pipeline := gateway.Pipeline[*apimExchange]{
		TransformRequest:  func(ctx context.Context, x *apimExchange) error { return x.runSection(ctx, "inbound") },
		CallBackend:       func(ctx context.Context, x *apimExchange) error { return x.runSection(ctx, "backend") },
		TransformResponse: func(ctx context.Context, x *apimExchange) error { return x.runSection(ctx, "outbound") },
	}
	err := pipeline.Run(ctx, x.trace, x)
	switch {
	case err == nil, errors.Is(err, errApimReturn):
		if x.response == nil {
			x.response = &apimResponse{apimMessage: apimMessage{Header: http.Header{}}, Status: http.StatusOK}
		}
		return x.response
	}
	var failure *apimFailure
	if !errors.As(err, &failure) {
		failure = apimInternalError(x.section, "", err.Error())
	}
	return x.fail(failure)
}

// fail runs on-error with the failure as context.LastError, starting from
// the response the failure carries.
func (x *apimExchange) fail(failure *apimFailure) *apimResponse {
	last := failure.apimLastError
	if last.Section == "" {
		last.Section = x.section
	}
	x.lastError = &last
	x.response = failure.response
	if err := x.runSection(context.Background(), "on-error"); err != nil && !errors.Is(err, errApimReturn) {
		return failure.response
	}
	return x.response
}

func apimWrite(w http.ResponseWriter, res *apimResponse) {
	for name, values := range res.Header {
		w.Header()[name] = values
	}
	w.Header().Del("Content-Length")
	w.WriteHeader(res.Status)
	_, _ = w.Write(res.Body)
}

// sectionStatements is the section at scope level, or its parent's when the
// scope's document leaves it out.
func (x *apimExchange) sectionStatements(level int, section string) ([]*apimPolicyNode, int) {
	for ; level >= 0; level-- {
		doc := x.scopes[level].doc
		if doc == nil {
			continue
		}
		if stmts, ok := doc.Sections[section]; ok {
			return stmts, level
		}
		if level == 0 {
			return apimDefaultPolicy.Sections[section], 0
		}
	}
	return apimDefaultPolicy.Sections[section], 0
}

func (x *apimExchange) runSection(ctx context.Context, section string) error {
	x.section = section
	stmts, level := x.sectionStatements(len(x.scopes)-1, section)
	return x.runScope(ctx, stmts, level, section)
}

func (x *apimExchange) runScope(ctx context.Context, stmts []*apimPolicyNode, level int, section string) error {
	counts := map[string]int{}
	for _, n := range stmts {
		counts[n.Name]++
		if n.Name == "base" {
			if level == 0 {
				continue
			}
			parent, parentLevel := x.sectionStatements(level-1, section)
			if err := x.runScope(ctx, parent, parentLevel, section); err != nil {
				return err
			}
			continue
		}
		x.path = append(x.path, n.Name+"["+strconv.Itoa(counts[n.Name])+"]")
		err := x.execPolicy(ctx, n, x.scopes[level].name)
		x.path = x.path[:len(x.path)-1]
		if err != nil {
			return x.annotate(err, n, x.scopes[level].name)
		}
	}
	return nil
}

// annotate fills the scope, section, path and policy id of a failure a
// policy raised.
func (x *apimExchange) annotate(err error, n *apimPolicyNode, scope string) error {
	var failure *apimFailure
	if !errors.As(err, &failure) {
		var exc *csException
		if errors.As(err, &exc) {
			failure = apimInternalError(n.Name, "ExpressionValueEvaluationFailure", "Expression evaluation failed. "+exc.msg)
		} else {
			return err
		}
	}
	if failure.Scope == "" {
		failure.Scope = scope
		failure.Section = x.section
		failure.Path = strings.Join(x.path, `\`)
		failure.PolicyID, _ = n.attr("id")
		if failure.Source == "" {
			failure.Source = n.Name
		}
	}
	return failure
}
