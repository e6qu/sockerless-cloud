package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim/gateway"
	"github.com/e6qu/sockerless-cloud/sim/lbplane"
)

// set-header joins a header's values with commas except for these, whose
// values may hold commas or dates (apim-set-header-policy.md.gz).
var apimHeadersNotJoined = map[string]bool{
	"User-Agent": true, "Www-Authenticate": true, "Proxy-Authenticate": true, "Cookie": true, "Set-Cookie": true, "Warning": true,
	"Date": true, "Expires": true, "If-Modified-Since": true, "If-Unmodified-Since": true, "Last-Modified": true, "Retry-After": true,
}

// The headers set-header can't change.
var apimHeadersFixed = map[string]bool{"Connection": true, "Content-Length": true, "Keep-Alive": true, "Transfer-Encoding": true}

func (x *apimExchange) value(raw string) (any, error) {
	substituted, err := apimSubstituteNamedValues(x.serviceID, raw)
	if err != nil {
		return nil, apimInternalError("", "", err.Error())
	}
	e, isExpr, err := apimCompileValue(substituted)
	if err != nil {
		return nil, apimInternalError("", "", err.Error())
	}
	if !isExpr {
		return strings.TrimSpace(substituted), nil
	}
	return e.eval(apimContextObject{x})
}

func (x *apimExchange) stringValue(raw string) (string, error) {
	v, err := x.value(raw)
	if err != nil {
		return "", err
	}
	return csString(v), nil
}

func (x *apimExchange) attrString(n *apimPolicyNode, name, def string) (string, error) {
	raw, ok := n.attr(name)
	if !ok {
		return def, nil
	}
	return x.stringValue(raw)
}

func (x *apimExchange) attrBool(n *apimPolicyNode, name string, def bool) (bool, error) {
	raw, ok := n.attr(name)
	if !ok {
		return def, nil
	}
	v, err := x.value(raw)
	if err != nil {
		return false, err
	}
	switch b := v.(type) {
	case bool:
		return b, nil
	case string:
		if parsed, ok := csParse("Boolean", b); ok {
			if v, isBool := parsed.(bool); isBool {
				return v, nil
			}
		}
	}
	return false, apimInternalError("", "", fmt.Sprintf("the '%s' attribute must be a Boolean", name))
}

// target is the message a policy changes in the section running now.
func (x *apimExchange) target(inResponse bool) *apimMessage {
	if inResponse || x.section == "outbound" || x.section == "on-error" {
		x.ensureResponse()
		return &x.response.apimMessage
	}
	return &x.request
}

func (x *apimExchange) ensureResponse() {
	if x.response == nil {
		x.response = &apimResponse{apimMessage: apimMessage{Header: http.Header{}}, Status: http.StatusOK}
	}
	if x.response.Header == nil {
		x.response.Header = http.Header{}
	}
}

func (x *apimExchange) execPolicy(ctx context.Context, n *apimPolicyNode, scope string) error {
	return x.execPolicyOn(ctx, n, scope, false)
}

func (x *apimExchange) execPolicyOn(ctx context.Context, n *apimPolicyNode, scope string, inResponse bool) error {
	switch n.Name {
	case "set-header":
		return x.setHeader(n, x.target(inResponse))
	case "set-query-parameter":
		return x.setQueryParameter(n)
	case "set-method":
		method, err := x.stringValue(n.Text)
		if err != nil {
			return err
		}
		x.method = strings.ToUpper(method)
	case "set-body":
		v, err := x.value(n.Text)
		if err != nil {
			return err
		}
		msg := x.target(inResponse)
		if b, ok := v.([]byte); ok {
			msg.Body = b
		} else {
			msg.Body = []byte(csString(v))
		}
		msg.HasBody = true
	case "set-status":
		code, err := x.stringValue(mustAttr(n, "code"))
		if err != nil {
			return err
		}
		status, convErr := strconv.Atoi(code)
		if convErr != nil || status < 100 || status > 999 {
			return apimInternalError("set-status", "", fmt.Sprintf("'%s' is not a status code", code))
		}
		reason, err := x.stringValue(mustAttr(n, "reason"))
		if err != nil {
			return err
		}
		x.ensureResponse()
		x.response.Status, x.response.Reason = status, reason
	case "set-variable":
		name, _ := n.attr("name")
		v, err := x.value(mustAttr(n, "value"))
		if err != nil {
			return err
		}
		switch v.(type) {
		case string, int64, float64, bool, csChar, []byte, time.Time, time.Duration, csGuid, nil:
		default:
			return apimInternalError("set-variable", "", fmt.Sprintf("the type '%s' is not allowed for a context variable", csTypeOf(v)))
		}
		x.variables[name] = v
	case "choose":
		for _, branch := range n.Children {
			take := branch.Name == "otherwise"
			if !take {
				v, err := x.value(mustAttr(branch, "condition"))
				if err != nil {
					return err
				}
				switch b := v.(type) {
				case bool:
					take = b
				case string:
					parsed, ok := csParse("Boolean", b)
					if !ok {
						return apimInternalError("choose", "", "the condition must be a Boolean")
					}
					take, ok = parsed.(bool)
					if !ok {
						return apimInternalError("choose", "", "the condition must be a Boolean")
					}
				default:
					return apimInternalError("choose", "", "the condition must be a Boolean")
				}
			}
			if take {
				x.path = append(x.path, branch.Name)
				err := x.runNested(ctx, branch.Children, scope, inResponse)
				x.path = x.path[:len(x.path)-1]
				return err
			}
		}
	case "return-response":
		x.response = &apimResponse{apimMessage: apimMessage{Header: http.Header{}}, Status: http.StatusOK}
		if err := x.runNested(ctx, n.Children, scope, true); err != nil {
			return err
		}
		return errApimReturn
	case "mock-response":
		return x.mockResponse(n)
	case "check-header":
		return x.checkHeader(n)
	case "rewrite-uri":
		return x.rewriteURI(n)
	case "set-backend-service":
		return x.setBackendService(n)
	case "forward-request":
		return x.forwardRequest(ctx, n)
	default:
		return apimInternalError(n.Name, "", "the policy is not supported")
	}
	return nil
}

func mustAttr(n *apimPolicyNode, name string) string {
	v, _ := n.attr(name)
	return v
}

func (x *apimExchange) runNested(ctx context.Context, stmts []*apimPolicyNode, scope string, inResponse bool) error {
	counts := map[string]int{}
	for _, c := range stmts {
		counts[c.Name]++
		x.path = append(x.path, c.Name+"["+strconv.Itoa(counts[c.Name])+"]")
		err := x.execPolicyOn(ctx, c, scope, inResponse)
		x.path = x.path[:len(x.path)-1]
		if err != nil {
			return x.annotate(err, c, scope)
		}
	}
	return nil
}

func (x *apimExchange) existsAction(n *apimPolicyNode) (string, error) {
	action, err := x.attrString(n, "exists-action", "override")
	if err != nil {
		return "", err
	}
	switch action {
	case "override", "skip", "append", "delete":
		return action, nil
	}
	return "", apimInternalError(n.Name, "", fmt.Sprintf("'%s' is not a valid 'exists-action'", action))
}

func (x *apimExchange) childValues(n *apimPolicyNode) ([]string, error) {
	var out []string
	for _, c := range n.Children {
		v, err := x.value(c.Text)
		if err != nil {
			return nil, err
		}
		if v != nil {
			out = append(out, csString(v))
		}
	}
	return out, nil
}

func (x *apimExchange) setHeader(n *apimPolicyNode, msg *apimMessage) error {
	name, err := x.attrString(n, "name", "")
	if err != nil {
		return err
	}
	action, err := x.existsAction(n)
	if err != nil {
		return err
	}
	canonical := http.CanonicalHeaderKey(name)
	if apimHeadersFixed[canonical] {
		return nil
	}
	values, err := x.childValues(n)
	if err != nil {
		return err
	}
	if msg.Header == nil {
		msg.Header = http.Header{}
	}
	existing := msg.Header.Values(name)
	switch action {
	case "delete":
		msg.Header.Del(name)
		return nil
	case "skip":
		if len(existing) > 0 {
			return nil
		}
	case "append":
		values = append(existing, values...)
	}
	msg.Header.Del(name)
	if len(values) == 0 {
		msg.Header.Set(name, "")
		return nil
	}
	if apimHeadersNotJoined[canonical] {
		for _, v := range values {
			msg.Header.Add(name, v)
		}
		return nil
	}
	msg.Header.Set(name, strings.Join(values, ","))
	return nil
}

func (x *apimExchange) setQueryParameter(n *apimPolicyNode) error {
	name, err := x.attrString(n, "name", "")
	if err != nil {
		return err
	}
	action, err := x.existsAction(n)
	if err != nil {
		return err
	}
	values, err := x.childValues(n)
	if err != nil {
		return err
	}
	_, exists := x.query.values[name]
	switch action {
	case "delete":
		x.query.del(name)
	case "skip":
		if !exists {
			x.query.set(name, values)
		}
	case "append":
		x.query.set(name, append(x.query.values[name], values...))
	default:
		x.query.set(name, values)
	}
	return nil
}

// rewriteURI replaces the path the backend sees with the template, filled
// from the operation's matched parameters.
func (x *apimExchange) rewriteURI(n *apimPolicyNode) error {
	template, err := x.attrString(n, "template", "")
	if err != nil {
		return err
	}
	copyUnmatched, err := x.attrBool(n, "copy-unmatched-params", true)
	if err != nil {
		return err
	}
	pathPart, queryPart, _ := strings.Cut(template, "?")
	query := &apimQuery{values: map[string][]string{}}
	for _, qt := range apimParseQueryTemplate(queryPart) {
		value := qt.literal
		if qt.param != "" {
			if v, ok := x.params[qt.param]; ok {
				value = v
			} else {
				value = "{" + qt.param + "}"
			}
		}
		query.add(qt.name, value)
	}
	if copyUnmatched {
		for _, name := range x.query.names {
			if x.queryTmpl[name] {
				continue
			}
			if _, inTemplate := query.values[name]; inTemplate {
				continue
			}
			query.set(name, x.query.values[name])
		}
	}
	x.relPath = "/" + strings.TrimPrefix(gateway.Expand(pathPart, x.params), "/")
	x.query = query
	return nil
}

func (x *apimExchange) setBackendService(n *apimPolicyNode) error {
	if raw, ok := n.attr("backend-id"); ok {
		id, err := x.stringValue(raw)
		if err != nil {
			return err
		}
		b, found := apimBackends.Get(apimBackendKeyFor(x.serviceID, id))
		if !found {
			return apimInternalError("set-backend-service", "", fmt.Sprintf("backend '%s' not found", id))
		}
		base, err := apimParseURL(fmt.Sprint(b.Properties["url"]))
		if err != nil {
			return apimInternalError("set-backend-service", "", fmt.Sprintf("backend '%s' has no URL", id))
		}
		x.backendBase, x.backendID = base, b.Name
		x.backendCred, _ = b.Properties["credentials"].(map[string]any)
		return nil
	}
	raw, err := x.attrString(n, "base-url", "")
	if err != nil {
		return err
	}
	base, perr := apimParseURL(raw)
	if perr != nil || base.Host == "" {
		return apimInternalError("set-backend-service", "", fmt.Sprintf("'%s' is not an absolute URL", raw))
	}
	x.backendBase, x.backendID, x.backendCred = base, "", nil
	return nil
}

// apimBackendKeyFor is the backends store key of a backend in the service.
func apimBackendKeyFor(serviceID, backend string) string {
	parts := strings.Split(serviceID, "/")
	// /subscriptions/{sub}/resourceGroups/{rg}/providers/Microsoft.ApiManagement/service/{name}
	if len(parts) < 9 {
		return ""
	}
	return apimBackendKey(parts[2], parts[4], parts[8], backend)
}

// requestURL is the URL forward-request calls: the backend's base, the
// operation's path as matched or rewritten, and the query.
func (x *apimExchange) requestURL() apimURL {
	u := x.backendBase
	u.Path = strings.TrimRight(u.Path, "/") + x.relPath
	if x.relPath == "/" && strings.TrimRight(x.backendBase.Path, "/") != "" {
		u.Path = strings.TrimRight(x.backendBase.Path, "/")
	}
	u.Query = x.query
	return u
}

func (x *apimExchange) forwardRequest(ctx context.Context, n *apimPolicyNode) error {
	if x.backendBase.Host == "" {
		return apimInternalError("forward-request", "BackendConnectionFailure", "the API has no backend service URL")
	}
	timeout := apimDefaultForwardTimeout
	if raw, ok := n.attr("timeout-ms"); ok {
		s, err := x.stringValue(raw)
		if err != nil {
			return err
		}
		ms, convErr := strconv.Atoi(s)
		if convErr != nil || ms < 0 {
			return apimInternalError("forward-request", "", fmt.Sprintf("'%s' is not a timeout", s))
		}
		timeout = time.Duration(ms) * time.Millisecond
	} else if raw, ok := n.attr("timeout"); ok {
		s, err := x.stringValue(raw)
		if err != nil {
			return err
		}
		secs, convErr := strconv.Atoi(s)
		if convErr != nil || secs < 0 {
			return apimInternalError("forward-request", "", fmt.Sprintf("'%s' is not a timeout", s))
		}
		timeout = time.Duration(secs) * time.Second
	}
	follow, err := x.attrBool(n, "follow-redirects", false)
	if err != nil {
		return err
	}
	failOnError, err := x.attrBool(n, "fail-on-error-status-code", false)
	if err != nil {
		return err
	}
	u := x.requestURL()
	header := x.request.Header.Clone()
	clientIP, _ := lbplane.ClientAddress(x.r)
	lbplane.AppendToHeaderList(header, "X-Forwarded-For", ", ", clientIP)
	if creds := x.backendCred; creds != nil {
		if hs, ok := creds["header"].(map[string]any); ok {
			for name, vals := range hs {
				header.Del(name)
				if list, ok := vals.([]any); ok {
					for _, v := range list {
						header.Add(name, fmt.Sprint(v))
					}
				}
			}
		}
		if qs, ok := creds["query"].(map[string]any); ok {
			u.Query = u.Query.clone()
			for name, vals := range qs {
				var values []string
				if list, ok := vals.([]any); ok {
					for _, v := range list {
						values = append(values, fmt.Sprint(v))
					}
				}
				u.Query.set(name, values)
			}
		}
	}
	client := apimGatewayHTTPClient
	if follow {
		client = apimGatewayFollowClient
	}
	answer, callErr := gateway.CallHTTP(ctx, client, gateway.Request{Method: x.method, URL: u.String(), Header: header, Body: x.request.Body}, timeout, apimMaxBackendBody)
	if callErr != nil {
		var be *gateway.BackendError
		if errors.As(callErr, &be) && be.Timeout {
			return apimInternalError("forward-request", "Timeout", "Request to the backend service timed out")
		}
		return apimInternalError("forward-request", "BackendConnectionFailure", "The backend service could not be reached: "+callErr.Error())
	}
	x.response = &apimResponse{apimMessage: apimMessage{Header: answer.Header, Body: answer.Body, HasBody: len(answer.Body) > 0}, Status: answer.Status}
	if failOnError && answer.Status >= 400 && answer.Status <= 599 {
		failure := apimInternalError("forward-request", "", fmt.Sprintf("The backend responded with status code %d", answer.Status))
		failure.response = x.response
		return failure
	}
	return nil
}

func (x *apimExchange) checkHeader(n *apimPolicyNode) error {
	name, err := x.attrString(n, "name", "")
	if err != nil {
		return err
	}
	codeText, err := x.attrString(n, "failed-check-httpcode", "")
	if err != nil {
		return err
	}
	code, convErr := strconv.Atoi(codeText)
	if convErr != nil {
		return apimInternalError("check-header", "", fmt.Sprintf("'%s' is not a status code", codeText))
	}
	message, err := x.attrString(n, "failed-check-error-message", "")
	if err != nil {
		return err
	}
	ignoreCase, err := x.attrBool(n, "ignore-case", false)
	if err != nil {
		return err
	}
	allowed, err := x.childValues(n)
	if err != nil {
		return err
	}
	refuse := func(reason, lastMessage string) error {
		return &apimFailure{
			apimLastError: apimLastError{Source: "check-header", Reason: reason, Message: lastMessage},
			response:      apimJSONResponse(code, message),
		}
	}
	values := x.request.Header.Values(name)
	if len(values) == 0 {
		return refuse("HeaderNotFound", fmt.Sprintf("Header %s was not found in the request. Access denied.", name))
	}
	if len(allowed) == 0 {
		return nil
	}
	for _, v := range values {
		for _, a := range allowed {
			if v == a || ignoreCase && strings.EqualFold(v, a) {
				return nil
			}
		}
	}
	return refuse("HeaderValueNotAllowed", fmt.Sprintf("Header %s value of %s is not allowed. Access denied.", name, strings.Join(values, ",")))
}

// mockResponse answers with the example the operation declares for the
// status code and content type.
func (x *apimExchange) mockResponse(n *apimPolicyNode) error {
	status := http.StatusOK
	if raw, ok := n.attr("status-code"); ok {
		status, _ = strconv.Atoi(raw)
	}
	contentType, _ := n.attr("content-type")
	res := &apimResponse{apimMessage: apimMessage{Header: http.Header{}}, Status: status}
	if responses, ok := x.op.Properties["responses"].([]any); ok {
		for _, raw := range responses {
			resp, _ := raw.(map[string]any)
			if code, _ := resp["statusCode"].(float64); int(code) != status {
				continue
			}
			reps, _ := resp["representations"].([]any)
			for _, rawRep := range reps {
				rep, _ := rawRep.(map[string]any)
				ct, _ := rep["contentType"].(string)
				if contentType != "" && !strings.EqualFold(ct, contentType) {
					continue
				}
				if ct != "" {
					res.Header.Set("Content-Type", ct)
				}
				if examples, ok := rep["examples"].(map[string]any); ok {
					if ex, ok := examples["default"].(map[string]any); ok {
						res.Body = apimExampleBody(ex["value"])
						res.HasBody = len(res.Body) > 0
					}
				}
				break
			}
			break
		}
	}
	if contentType != "" && res.Header.Get("Content-Type") == "" {
		res.Header.Set("Content-Type", contentType)
	}
	x.response = res
	return errApimReturn
}

func apimExampleBody(v any) []byte {
	switch v := v.(type) {
	case nil:
		return nil
	case string:
		return []byte(v)
	}
	b, _ := json.Marshal(v)
	return b
}
