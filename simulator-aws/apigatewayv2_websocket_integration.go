package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim/gateway"
	"github.com/e6qu/sockerless-cloud/sim/velocity"
)

// apigwWSEvaluate evaluates a WebSocket selection expression: static text
// with $name and ${name} variables, \$ for a literal dollar sign, each
// variable evaluated once. request.body.<path> is a JSONPath into the
// message, "" where nothing matches; it reports false when the expression
// reads a body that is not JSON. vars resolves every other variable.
func apigwWSEvaluate(expr string, body []byte, vars func(string) (string, bool)) (string, bool) {
	var out strings.Builder
	evaluated := true
	resolve := func(name string) string {
		if path, ok := strings.CutPrefix(name, "request.body"); ok {
			if !json.Valid(body) {
				evaluated = false
				return ""
			}
			v, found, err := apigwJSONPathSelect(body, "$"+path)
			if err != nil || !found {
				return ""
			}
			return apigwWSStringify(v)
		}
		if vars != nil {
			if v, ok := vars(name); ok {
				return v
			}
		}
		return ""
	}
	for i := 0; i < len(expr); i++ {
		switch {
		case expr[i] == '\\' && i+1 < len(expr) && expr[i+1] == '$':
			out.WriteByte('$')
			i++
		case expr[i] == '$' && i+1 < len(expr) && expr[i+1] == '{':
			end := strings.IndexByte(expr[i:], '}')
			if end < 0 {
				out.WriteString(expr[i:])
				return out.String(), evaluated
			}
			out.WriteString(resolve(expr[i+2 : i+end]))
			i += end
		case expr[i] == '$':
			j := i + 1
			for j < len(expr) && apigwWSNameByte(expr[j]) {
				j++
			}
			if j == i+1 {
				out.WriteByte('$')
				continue
			}
			out.WriteString(resolve(expr[i+1 : j]))
			i = j - 1
		default:
			out.WriteByte(expr[i])
		}
	}
	return out.String(), evaluated
}

func apigwWSNameByte(b byte) bool {
	return b == '_' || b == '.' || b == '[' || b == ']' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9'
}

// apigwWSStringify renders a selected JSON value as a selection expression
// sees it: a string as it is, an array as "[item1, item2]", anything else
// as JSON.
func apigwWSStringify(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case []any:
		items := make([]string, len(t))
		for i, item := range t {
			items[i] = apigwWSStringify(item)
		}
		return "[" + strings.Join(items, ", ") + "]"
	}
	var b strings.Builder
	apigwEncodeJSON(&b, v)
	return b.String()
}

// apigwWSIntegrate calls a route's integration with an event and answers
// with what the route returns: the backend's answer through a proxy
// integration, the selected integration response's mapping otherwise.
func apigwWSIntegrate(ctx context.Context, e *apigwWSEvent) (gateway.Response, error) {
	id, _ := strings.CutPrefix(e.route.Target, "integrations/")
	e.integrationCalled, e.integrationType = true, e.conn.deployed.Integrations[id].IntegrationType
	began := time.Now()
	resp, err := apigwWSCallIntegration(ctx, e)
	e.integrationLatency = time.Since(began).Milliseconds()
	e.integrationStatus, e.integrationErr = resp.Status, err
	return resp, err
}

func apigwWSCallIntegration(ctx context.Context, e *apigwWSEvent) (gateway.Response, error) {
	c := e.conn
	id, ok := strings.CutPrefix(e.route.Target, "integrations/")
	in, found := c.deployed.Integrations[id]
	if !ok || !found {
		return gateway.Response{}, errors.New("the route's integration does not exist")
	}
	ctx, cancel := context.WithTimeout(ctx, apigwv2Timeout(in))
	defer cancel()
	uri := apigwExpandStageVariables(in.IntegrationUri, c.stage.StageVariables)
	switch in.IntegrationType {
	case "AWS_PROXY":
		path, err := apigwv2LambdaPath(uri)
		if err != nil {
			return gateway.Response{}, err
		}
		payload, err := json.Marshal(apigwWSProxyEvent(e))
		if err != nil {
			return gateway.Response{}, err
		}
		actor, err := apigwWSActor(e, in)
		if err != nil {
			return gateway.Response{}, err
		}
		status, header, body, err := awsCall(ctx, actor, "lambda", http.MethodPost, path, http.Header{"Content-Type": {"application/json"}}, payload)
		if err != nil || status >= 400 {
			return gateway.Response{}, fmt.Errorf("invoking the Lambda function failed: %s", apigwCallFailure(status, body, err))
		}
		if header.Get("X-Amz-Function-Error") != "" {
			return gateway.Response{}, fmt.Errorf("the Lambda function returned an error: %s", body)
		}
		return apigwProxyResponse(body)
	case "HTTP_PROXY":
		header := http.Header{}
		if e.eventType == "CONNECT" {
			header = c.header.Clone()
			for _, hop := range []string{"Upgrade", "Connection", "Sec-Websocket-Key", "Sec-Websocket-Version", "Sec-Websocket-Extensions"} {
				header.Del(hop)
			}
		}
		body, err := apigwWSConvertRequest(e, in)
		if err != nil {
			return gateway.Response{}, err
		}
		client, err := apigwWSClient(c, in, uri)
		if err != nil {
			return gateway.Response{}, err
		}
		return gateway.CallHTTP(ctx, client, gateway.Request{Method: apigwWSMethod(in), URL: uri, Header: header, Body: body}, apigwv2Timeout(in), apigwv2MaxPayload)
	case "MOCK", "HTTP", "AWS":
	default:
		return gateway.Response{}, fmt.Errorf("unsupported integration type %s", in.IntegrationType)
	}
	body, err := apigwWSRequestBody(e, in)
	if err != nil {
		return gateway.Response{}, err
	}
	var resp gateway.Response
	functionError := ""
	switch in.IntegrationType {
	case "MOCK":
		resp = gateway.Response{Status: http.StatusOK, Header: http.Header{}}
		var mock struct {
			StatusCode any `json:"statusCode"`
		}
		if json.Unmarshal(body, &mock) == nil && mock.StatusCode != nil {
			if code, err := strconv.Atoi(fmt.Sprint(mock.StatusCode)); err == nil {
				resp.Status = code
			}
		}
	case "HTTP":
		client, err := apigwWSClient(c, in, uri)
		if err != nil {
			return gateway.Response{}, err
		}
		resp, err = gateway.CallHTTP(ctx, client, gateway.Request{
			Method: apigwWSMethod(in), URL: uri, Header: http.Header{"Content-Type": {"application/json"}}, Body: body,
		}, apigwv2Timeout(in), apigwv2MaxPayload)
		if err != nil {
			return gateway.Response{}, err
		}
	case "AWS":
		target, err := apigwParseServiceURI(uri)
		if err != nil {
			return gateway.Response{}, err
		}
		path := target.path
		if target.action != "" {
			params := url.Values{"Action": {target.action}}
			for k, v := range target.params {
				params[k] = v
			}
			path = "/?" + params.Encode()
		}
		actor, err := apigwWSActor(e, in)
		if err != nil {
			return gateway.Response{}, err
		}
		status, header, out, err := awsCall(ctx, actor, target.service, apigwWSMethod(in), path, http.Header{"Content-Type": {"application/json"}}, body)
		if err != nil && status == 0 {
			return gateway.Response{}, err
		}
		if header == nil {
			header = http.Header{}
		}
		if target.service == "lambda" && strings.HasSuffix(target.path, "/invocations") {
			if header.Get("X-Amz-Function-Error") != "" {
				var fnErr struct {
					ErrorMessage string `json:"errorMessage"`
				}
				if json.Unmarshal(out, &fnErr) == nil {
					functionError = fnErr.ErrorMessage
				}
			}
			if status < 400 {
				status = http.StatusOK
			}
		}
		resp = gateway.Response{Status: status, Header: header, Body: out}
	}
	return apigwWSIntegrationResponse(e, in, resp, functionError)
}

// apigwWSClient is how an HTTP integration reaches its URI: directly, or for
// connectionType VPC_LINK through the VPC link V1 its connectionId names,
// which apigateway-websocket-api-integration-requests offers a WebSocket API.
func apigwWSClient(c *apigwWSConnection, in APIGWv2Integration, uri string) (*http.Client, error) {
	if in.ConnectionType != "VPC_LINK" {
		return apigwIntegrationClient(false)
	}
	return apigwPrivateClient(uri, in.ConnectionId, "", c.stage.StageVariables, false)
}

func apigwWSMethod(in APIGWv2Integration) string {
	if in.IntegrationMethod == "" {
		return http.MethodPost
	}
	return in.IntegrationMethod
}

// apigwWSActor is who an integration calls a service as. Caller
// credentials are the ones that signed the connection's opening handshake.
func apigwWSActor(e *apigwWSEvent, in APIGWv2Integration) (awsActor, error) {
	return apigwCredentialsActor(in.CredentialsArn, e.conn.routeARN(e.route.RouteKey), e.requestID, e.conn.caller)
}

// apigwWSTemplate picks the template a selection expression keys, falling
// back on $default. An integration without a template selection expression
// keys its template by the message's content type, application/json.
func apigwWSTemplate(templates map[string]string, expr string, body []byte, vars func(string) (string, bool)) (string, bool) {
	key := "application/json"
	if expr != "" {
		key, _ = apigwWSEvaluate(expr, body, vars)
	}
	if t, ok := templates[key]; ok {
		return t, true
	}
	t, ok := templates["$default"]
	return t, ok
}

// apigwWSRequestBody maps the message through the integration's request
// template, or passes it through as its passthrough behavior allows.
func apigwWSRequestBody(e *apigwWSEvent, in APIGWv2Integration) ([]byte, error) {
	if in.ContentHandlingStrategy == "CONVERT_TO_BINARY" {
		return apigwWSConvertRequest(e, in)
	}
	tmpl, ok := apigwWSTemplate(in.RequestTemplates, in.TemplateSelectionExpression, e.body, nil)
	if !ok {
		switch {
		case in.PassthroughBehavior == "NEVER", in.PassthroughBehavior == "WHEN_NO_TEMPLATES" && len(in.RequestTemplates) > 0:
			return nil, errors.New("no request template matches and the passthrough behavior refuses the message")
		}
		return e.body, nil
	}
	out, err := apigwWSRender(e, tmpl, e.body)
	return []byte(out), err
}

// apigwWSConvertRequest is the message as the integration receives it:
// websocket-api-develop-binary-media-types has CONVERT_TO_BINARY decode a
// text frame's base64 into the binary payload, which no template maps.
func apigwWSConvertRequest(e *apigwWSEvent, in APIGWv2Integration) ([]byte, error) {
	if in.ContentHandlingStrategy != "CONVERT_TO_BINARY" {
		return e.body, nil
	}
	decoded, err := base64.StdEncoding.DecodeString(string(e.body))
	if err != nil {
		return nil, fmt.Errorf("CONVERT_TO_BINARY could not decode the message as base64: %w", err)
	}
	return decoded, nil
}

// apigwWSIntegrationResponse selects the integration response by the
// integration's status code, or a Lambda function's error message, and maps
// the backend's answer through its response template.
func apigwWSIntegrationResponse(e *apigwWSEvent, in APIGWv2Integration, resp gateway.Response, functionError string) (gateway.Response, error) {
	selector := strconv.Itoa(resp.Status)
	target, _ := apigwParseServiceURI(in.IntegrationUri)
	if in.IntegrationType == "AWS" && target.service == "lambda" {
		selector = functionError
	}
	var chosen *APIGWv2IntegrationResponse
	var fallback *APIGWv2IntegrationResponse
	for _, ir := range e.conn.deployed.IntegrationResponses[in.IntegrationId] {
		if ir.IntegrationResponseKey == "$default" {
			fallback = &ir
			continue
		}
		if apigwWSResponseKeyMatches(ir.IntegrationResponseKey, selector) && chosen == nil {
			chosen = &ir
		}
	}
	if chosen == nil {
		chosen = fallback
	}
	if chosen == nil {
		return gateway.Response{}, fmt.Errorf("no integration response matches %q", selector)
	}
	if chosen.ContentHandlingStrategy == "CONVERT_TO_TEXT" {
		resp.Body = []byte(base64.StdEncoding.EncodeToString(resp.Body))
	}
	vars := func(name string) (string, bool) {
		switch {
		case name == "integration.response.statuscode":
			return strconv.Itoa(resp.Status), true
		case strings.HasPrefix(name, "integration.response.header."):
			return resp.Header.Get(strings.TrimPrefix(name, "integration.response.header.")), true
		case strings.HasPrefix(name, "integration.response.multivalueheader."):
			return strings.Join(resp.Header.Values(strings.TrimPrefix(name, "integration.response.multivalueheader.")), ","), true
		}
		return "", false
	}
	tmpl, ok := apigwWSTemplate(chosen.ResponseTemplates, chosen.TemplateSelectionExpression, e.body, vars)
	if !ok {
		return resp, nil
	}
	out, err := apigwWSRender(e, tmpl, resp.Body)
	if err != nil {
		return gateway.Response{}, err
	}
	return gateway.Response{Status: resp.Status, Header: resp.Header, Body: []byte(out)}, nil
}

// apigwWSResponseKeyMatches matches an integration response key, a
// /pattern/ the whole selector must match, or a literal.
func apigwWSResponseKeyMatches(key, selector string) bool {
	if len(key) >= 2 && strings.HasPrefix(key, "/") && strings.HasSuffix(key, "/") {
		re, err := regexp.Compile("^(?:" + key[1:len(key)-1] + ")$")
		return err == nil && re.MatchString(selector)
	}
	return key == selector
}

// apigwWSInput is $input over a payload; params are the opening
// handshake's for $connect.
type apigwWSInput struct {
	e    *apigwWSEvent
	body []byte
}

func (in apigwWSInput) Get(name string) (any, bool) {
	if name == "body" {
		return string(in.body), true
	}
	return nil, false
}

func (in apigwWSInput) Method(name string, args []any) (any, bool, error) {
	header, query := http.Header{}, url.Values{}
	if in.e.eventType == "CONNECT" {
		header, query = in.e.conn.header, in.e.conn.query
	}
	switch {
	case name == "json" && len(args) == 1:
		v, ok, err := apigwJSONPathSelect(in.body, fmt.Sprint(args[0]))
		if err != nil || !ok {
			return "", true, err
		}
		var b strings.Builder
		apigwEncodeJSON(&b, v)
		return b.String(), true, nil
	case name == "path" && len(args) == 1:
		v, ok, err := apigwJSONPathSelect(in.body, fmt.Sprint(args[0]))
		if err != nil || !ok {
			return nil, true, err
		}
		return apigwVelocityValue(v), true, nil
	case name == "params" && len(args) == 0:
		params := velocity.NewMap()
		params.Put("path", velocity.NewMap())
		qs := velocity.NewMap()
		for _, k := range apigwSortedKeys(query) {
			qs.Put(k, query.Get(k))
		}
		params.Put("querystring", qs)
		hs := velocity.NewMap()
		for _, k := range apigwSortedKeys(header) {
			hs.Put(k, header.Get(k))
		}
		params.Put("header", hs)
		return params, true, nil
	case name == "params" && len(args) == 1:
		key := fmt.Sprint(args[0])
		if v := query.Get(key); v != "" {
			return v, true, nil
		}
		return header.Get(key), true, nil
	case name == "getBody" && len(args) == 0:
		return string(in.body), true, nil
	}
	return nil, false, nil
}

// apigwWSRender renders a mapping template over a payload, with the
// connection's $context and the stage's variables.
func apigwWSRender(e *apigwWSEvent, src string, body []byte) (string, error) {
	tmpl, err := apigwParseTemplate(src)
	if err != nil {
		return "", err
	}
	stageVars := velocity.NewMap()
	for _, k := range apigwSortedKeys(e.conn.stage.StageVariables) {
		stageVars.Put(k, e.conn.stage.StageVariables[k])
	}
	ctx := apigwWSRequestContext(e)
	identity := map[string]any{"sourceIp": e.conn.sourceIP, "userAgent": e.conn.userAgent}
	if key := e.conn.apiKey; key != nil {
		identity["apiKey"], identity["apiKeyId"] = key.Value, key.Id
	}
	ctx["identity"] = identity
	var out strings.Builder
	err = tmpl.Execute(&out, map[string]any{
		"input":          apigwWSInput{e: e, body: body},
		"util":           apigwUtil{},
		"context":        apigwMapValue(ctx),
		"stageVariables": stageVars,
	})
	return out.String(), err
}
