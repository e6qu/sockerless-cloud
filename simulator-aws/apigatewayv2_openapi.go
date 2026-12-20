package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/e6qu/sockerless-cloud/sim"
)

// apigwResolveAWSVariables fills the AWS variables an OpenAPI import resolves:
// ${AWS::AccountId}, ${AWS::Partition} and ${AWS::Region}.
func apigwResolveAWSVariables(body []byte) []byte {
	return []byte(strings.NewReplacer(
		"${AWS::AccountId}", awsAccountID(),
		"${AWS::Partition}", awsPartition(),
		"${AWS::Region}", awsRegion(),
	).Replace(string(body)))
}

// oasv2Doc holds what an HTTP API import reads from an OpenAPI 3.0 document
// beyond oasDoc: the HTTP API extensions.
type oasv2Doc struct {
	OpenAPI string `json:"openapi"`
	Swagger string `json:"swagger"`
	Info    struct {
		Title       string          `json:"title"`
		Description string          `json:"description"`
		Version     json.RawMessage `json:"version"`
	} `json:"info"`
	Paths      map[string]map[string]json.RawMessage `json:"paths"`
	Security   []map[string][]string                 `json:"security"`
	Components struct {
		SecuritySchemes map[string]oasv2SecurityScheme `json:"securitySchemes"`
		Integrations    map[string]json.RawMessage     `json:"x-amazon-apigateway-integrations"`
	} `json:"components"`
	Cors                  *APIGWv2Cors `json:"x-amazon-apigateway-cors"`
	ImportExportVersion   string       `json:"x-amazon-apigateway-importexport-version"`
	EndpointConfiguration *struct {
		DisableExecuteApiEndpoint *bool `json:"disableExecuteApiEndpoint"`
	} `json:"x-amazon-apigateway-endpoint-configuration"`
}

type oasv2SecurityScheme struct {
	Type             string           `json:"type"`
	Name             string           `json:"name"`
	In               string           `json:"in"`
	OpenIdConnectUrl string           `json:"openIdConnectUrl"`
	AuthType         string           `json:"x-amazon-apigateway-authtype"`
	Authorizer       *oasv2Authorizer `json:"x-amazon-apigateway-authorizer"`
}

type oasv2Authorizer struct {
	Type                           string            `json:"type"`
	AuthorizerUri                  string            `json:"authorizerUri"`
	AuthorizerCredentials          string            `json:"authorizerCredentials"`
	AuthorizerPayloadFormatVersion json.RawMessage   `json:"authorizerPayloadFormatVersion"`
	AuthorizerResultTtlInSeconds   json.RawMessage   `json:"authorizerResultTtlInSeconds"`
	EnableSimpleResponses          bool              `json:"enableSimpleResponses"`
	IdentitySource                 string            `json:"identitySource"`
	JwtConfiguration               *APIGWv2JWTConfig `json:"jwtConfiguration"`
}

type oasv2Operation struct {
	OperationId    string                 `json:"operationId"`
	RequestBody    json.RawMessage        `json:"requestBody"`
	Security       *[]map[string][]string `json:"security"`
	IsDefaultRoute bool                   `json:"isDefaultRoute"`
	Integration    json.RawMessage        `json:"x-amazon-apigateway-integration"`
}

type oasv2Integration struct {
	Ref                  string                       `json:"$ref"`
	Type                 string                       `json:"type"`
	IntegrationSubtype   string                       `json:"integrationSubtype"`
	HttpMethod           string                       `json:"httpMethod"`
	Uri                  string                       `json:"uri"`
	Credentials          string                       `json:"credentials"`
	ConnectionType       string                       `json:"connectionType"`
	ConnectionId         string                       `json:"connectionId"`
	PayloadFormatVersion json.RawMessage              `json:"payloadFormatVersion"`
	TimeoutInMillis      *int                         `json:"timeoutInMillis"`
	RequestParameters    map[string]string            `json:"requestParameters"`
	ResponseParameters   map[string]map[string]string `json:"responseParameters"`
	TlsConfig            *APIGWv2TLSConfig            `json:"tlsConfig"`
	Description          string                       `json:"description"`
}

// oasScalar reads a member a document may give as a string or a number, as
// payloadFormatVersion is (1.0 or "1.0").
func oasScalar(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var f float64
	if json.Unmarshal(raw, &f) == nil {
		out := strconv.FormatFloat(f, 'f', -1, 64)
		if !strings.Contains(out, ".") {
			out += ".0"
		}
		return out
	}
	return string(raw)
}

// apigwv2Import is one HTTP API import: what it found and what it built, by
// the document's names.
type apigwv2Import struct {
	api          *APIGWv2Api
	doc          *oasv2Doc
	base         string
	errors       []string
	warnings     []string
	info         []string
	authorizers  map[string]APIGWv2Authorizer
	iamSchemes   map[string]bool
	integrations map[string]string
	created      []APIGWv2Integration
	routes       []APIGWv2Route
}

func (im *apigwv2Import) fail(format string, args ...any) {
	im.errors = append(im.errors, fmt.Sprintf(format, args...))
}

func (im *apigwv2Import) warn(format string, args ...any) {
	im.warnings = append(im.warnings, fmt.Sprintf(format, args...))
}

func (im *apigwv2Import) note(format string, args ...any) {
	im.info = append(im.info, fmt.Sprintf(format, args...))
}

func (im *apigwv2Import) settings() {
	api, doc := im.api, im.doc
	if doc.Info.Title != "" {
		api.Name = doc.Info.Title
	}
	api.Description = doc.Info.Description
	api.Version = oasScalar(doc.Info.Version)
	api.CorsConfiguration = doc.Cors
	if msg := apigwv2ValidateCors(doc.Cors); msg != "" {
		im.fail("x-amazon-apigateway-cors: %s", msg)
	}
	if doc.EndpointConfiguration != nil && doc.EndpointConfiguration.DisableExecuteApiEndpoint != nil {
		api.DisableExecuteApiEndpoint = *doc.EndpointConfiguration.DisableExecuteApiEndpoint
	}
	if v := doc.ImportExportVersion; v != "" && v != "1.0" {
		im.warn("x-amazon-apigateway-importexport-version %s is not supported; the only supported value is 1.0", v)
	}
}

// securitySchemes builds an authorizer for each scheme that carries
// x-amazon-apigateway-authorizer, and notes the schemes that name IAM.
func (im *apigwv2Import) securitySchemes() {
	for _, name := range slices.Sorted(maps.Keys(im.doc.Components.SecuritySchemes)) {
		scheme := im.doc.Components.SecuritySchemes[name]
		if strings.HasPrefix(strings.ToLower(scheme.AuthType), "aws") {
			im.iamSchemes[name] = true
			continue
		}
		az := scheme.Authorizer
		if az == nil {
			im.warn("Security scheme '%s' has no x-amazon-apigateway-authorizer and is ignored", name)
			continue
		}
		a := APIGWv2Authorizer{AuthorizerId: apigwRandomLower(10), ApiId: im.api.ApiId, Name: name}
		for _, source := range strings.Split(az.IdentitySource, ",") {
			if source = strings.TrimSpace(source); source != "" {
				a.IdentitySource = append(a.IdentitySource, source)
			}
		}
		if ttl := oasScalar(az.AuthorizerResultTtlInSeconds); ttl != "" {
			n, err := strconv.ParseFloat(ttl, 64)
			if err != nil {
				im.fail("Security scheme '%s': authorizerResultTtlInSeconds %s is not a number", name, ttl)
				continue
			}
			a.AuthorizerResultTtlInSeconds = int(n)
		}
		switch strings.ToLower(az.Type) {
		case "jwt":
			a.AuthorizerType = "JWT"
			a.JwtConfiguration = az.JwtConfiguration
			if a.JwtConfiguration == nil {
				a.JwtConfiguration = &APIGWv2JWTConfig{}
			}
			if a.JwtConfiguration.Issuer == "" && scheme.OpenIdConnectUrl != "" {
				a.JwtConfiguration.Issuer = strings.TrimSuffix(scheme.OpenIdConnectUrl, "/.well-known/openid-configuration")
			}
		case "request":
			a.AuthorizerType = "REQUEST"
			a.AuthorizerUri = az.AuthorizerUri
			a.AuthorizerCredentialsArn = az.AuthorizerCredentials
			a.AuthorizerPayloadFormatVersion = oasScalar(az.AuthorizerPayloadFormatVersion)
			a.EnableSimpleResponses = az.EnableSimpleResponses
		default:
			im.warn("Security scheme '%s': authorizer type %s is not supported for HTTP APIs", name, az.Type)
			continue
		}
		if msg := apigwv2ValidateAuthorizer(*im.api, a); msg != "" {
			im.fail("Security scheme '%s': %s", name, msg)
			continue
		}
		im.authorizers[name] = a
	}
}

// integration resolves an operation's x-amazon-apigateway-integration,
// following a $ref into components.x-amazon-apigateway-integrations so that
// operations naming the same component share one integration. It answers the
// integration's ID, or "" when there is none to attach.
func (im *apigwv2Import) integration(raw json.RawMessage, where string) string {
	if len(raw) == 0 {
		return ""
	}
	var spec oasv2Integration
	if err := json.Unmarshal(raw, &spec); err != nil {
		im.fail("%s: unable to read x-amazon-apigateway-integration: %v", where, err)
		return ""
	}
	key := ""
	if spec.Ref != "" {
		name, ok := strings.CutPrefix(spec.Ref, "#/components/x-amazon-apigateway-integrations/")
		component, found := im.doc.Components.Integrations[name]
		if !ok || !found {
			im.fail("%s: the integration reference %s resolves to nothing", where, spec.Ref)
			return ""
		}
		if id, ok := im.integrations[name]; ok {
			return id
		}
		if err := json.Unmarshal(component, &spec); err != nil {
			im.fail("%s: unable to read integration %s: %v", where, name, err)
			return ""
		}
		key = name
	}
	kind := strings.ToUpper(spec.Type)
	if kind != "AWS_PROXY" && kind != "HTTP_PROXY" {
		im.warn("%s: integration type %s is not supported for HTTP APIs, which support only AWS_PROXY and HTTP_PROXY integrations", where, spec.Type)
		return ""
	}
	it := APIGWv2Integration{
		ApiId: im.api.ApiId, IntegrationId: apigwRandomLower(7), ConnectionType: "INTERNET",
		IntegrationType: kind, IntegrationSubtype: spec.IntegrationSubtype, IntegrationMethod: spec.HttpMethod,
		IntegrationUri: spec.Uri, CredentialsArn: spec.Credentials, ConnectionId: spec.ConnectionId,
		PayloadFormatVersion: oasScalar(spec.PayloadFormatVersion), TimeoutInMillis: apigwv2HTTPDefaultTimeout,
		RequestParameters: spec.RequestParameters, ResponseParameters: spec.ResponseParameters,
		TlsConfig: spec.TlsConfig, Description: spec.Description,
	}
	if spec.ConnectionType != "" {
		it.ConnectionType = spec.ConnectionType
	}
	if spec.TimeoutInMillis != nil {
		it.TimeoutInMillis = *spec.TimeoutInMillis
	}
	if msg := apigwv2ValidateIntegration(*im.api, it); msg != "" {
		im.fail("%s: %s", where, msg)
		return ""
	}
	im.created = append(im.created, it)
	if key != "" {
		im.integrations[key] = it.IntegrationId
	}
	return it.IntegrationId
}

// apigwv2OpenAPIPathParam matches an OpenAPI path template's parameter.
var apigwv2OpenAPIPathParam = regexp.MustCompile(`\{[^}]+\}`)

func (im *apigwv2Import) paths(basepathMode string) {
	prefix := ""
	base := strings.Trim(im.base, "/")
	switch basepathMode {
	case "prepend":
		prefix = base
	case "split":
		if _, rest, ok := strings.Cut(base, "/"); ok {
			prefix = rest
		}
	}
	keys := map[string]string{}
	for _, path := range slices.Sorted(maps.Keys(im.doc.Paths)) {
		item := im.doc.Paths[path]
		full := "/" + strings.Trim(strings.Trim(prefix, "/")+"/"+strings.Trim(path, "/"), "/")
		for _, field := range slices.Sorted(maps.Keys(item)) {
			verb, ok := apigwOpenAPIVerbs[field]
			if !ok {
				continue
			}
			where := verb + " " + full
			var op oasv2Operation
			if err := json.Unmarshal(item[field], &op); err != nil {
				im.fail("%s: unable to read the operation: %v", where, err)
				continue
			}
			routeKey := verb + " " + full
			if op.IsDefaultRoute {
				routeKey = "$default"
			}
			if other, dup := keys[routeKey]; dup {
				im.fail("%s: route key %s is already defined by %s", where, routeKey, other)
				continue
			}
			keys[routeKey] = where
			if len(op.RequestBody) > 0 {
				im.note("%s: requestBody is ignored, because HTTP APIs do not support request validation", where)
			}
			rt := APIGWv2Route{ApiId: im.api.ApiId, RouteId: apigwRandomLower(7), RouteKey: routeKey, AuthorizationType: "NONE", OperationName: op.OperationId}
			if id := im.integration(op.Integration, where); id != "" {
				rt.Target = "integrations/" + id
			}
			security := im.doc.Security
			if op.Security != nil {
				security = *op.Security
			}
			im.security(&rt, security, where)
			if msg := apigwv2ValidateRouteKey("HTTP", rt.RouteKey); msg != "" {
				im.fail("%s: %s", where, msg)
				continue
			}
			im.routes = append(im.routes, rt)
		}
	}
}

// security sets a route's authorization from its one security requirement;
// API Gateway refuses an operation with several.
func (im *apigwv2Import) security(rt *APIGWv2Route, security []map[string][]string, where string) {
	var names []string
	var scopes []string
	for _, requirement := range security {
		for name, s := range requirement {
			names = append(names, name)
			scopes = s
		}
	}
	switch {
	case len(names) == 0:
		return
	case len(names) > 1:
		im.fail("%s: an operation can have only one of IAM authorization, a Lambda authorizer or a JWT authorizer", where)
		return
	}
	name := names[0]
	if im.iamSchemes[name] {
		rt.AuthorizationType = "AWS_IAM"
		return
	}
	a, ok := im.authorizers[name]
	if !ok {
		im.fail("%s: the security requirement names %s, which no security scheme with an authorizer defines", where, name)
		return
	}
	rt.AuthorizerId = a.AuthorizerId
	switch a.AuthorizerType {
	case "JWT":
		rt.AuthorizationType = "JWT"
		rt.AuthorizationScopes = scopes
	default:
		rt.AuthorizationType = "CUSTOM"
	}
}

// apigwv2DropDefinition removes what an OpenAPI definition describes for an
// API: its routes, integrations and authorizers.
func apigwv2DropDefinition(apiID string) {
	for _, k := range apigwv2Routes.ListPrefix(apiID + "/") {
		apigwv2Routes.Delete(k.ID)
	}
	for _, k := range apigwv2Integrations.ListPrefix(apiID + "/") {
		apigwv2Integrations.Delete(k.ID)
	}
	for _, k := range apigwv2Authorizers.ListPrefix(apiID + "/") {
		apigwv2Authorizers.Delete(k.ID)
	}
}

// apigwv2RunImport builds an API from an OpenAPI 3.0 definition, replacing
// the definition an existing API had, and answers the API with its import
// information and warnings, or BadRequestException with nothing changed.
func apigwv2RunImport(w http.ResponseWriter, r *http.Request, api APIGWv2Api, replace bool, status int) {
	var req struct {
		Body string `json:"body"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		apigwv2BadRequest(w, "%s", err.Error())
		return
	}
	if strings.TrimSpace(req.Body) == "" {
		apigwv2BadRequest(w, "%s", errAPIGWv2EmptyBody.Error())
		return
	}
	raw, err := apigwOpenAPIJSON(apigwResolveAWSVariables([]byte(req.Body)))
	if err != nil {
		apigwv2BadRequest(w, "Invalid OpenAPI input: %s", err.Error())
		return
	}
	var doc oasv2Doc
	if err := json.Unmarshal(raw, &doc); err != nil {
		apigwv2BadRequest(w, "Invalid OpenAPI input: %s", err.Error())
		return
	}
	var shared oasDoc
	if err := json.Unmarshal(raw, &shared); err != nil {
		apigwv2BadRequest(w, "Invalid OpenAPI input: %s", err.Error())
		return
	}
	if !strings.HasPrefix(doc.OpenAPI, "3.") {
		apigwv2BadRequest(w, "Errors found during import:\n\tHTTP APIs support only OpenAPI 3.0 definitions")
		return
	}
	q := r.URL.Query()
	basepath := q.Get("basepath")
	if basepath == "" {
		basepath = "ignore"
	}
	if !slices.Contains([]string{"ignore", "prepend", "split"}, basepath) {
		apigwv2BadRequest(w, "Invalid basepath parameter specified: %s", basepath)
		return
	}
	im := &apigwv2Import{api: &api, doc: &doc, base: shared.basePath(), authorizers: map[string]APIGWv2Authorizer{}, iamSchemes: map[string]bool{}, integrations: map[string]string{}}
	im.settings()
	im.securitySchemes()
	im.paths(basepath)
	failOnWarnings := strings.EqualFold(q.Get("failOnWarnings"), "true")
	if len(im.errors) > 0 || (failOnWarnings && len(im.warnings) > 0) {
		msg := "Errors found during import:\n\t" + strings.Join(im.errors, "\n\t")
		if len(im.errors) == 0 {
			msg = "Warnings found during import:\n\t" + strings.Join(im.warnings, "\n\t")
		}
		apigwv2BadRequest(w, "%s", msg)
		return
	}
	if replace {
		apigwv2DropDefinition(api.ApiId)
	}
	apigwv2Apis.Put(api.ApiId, api)
	for _, a := range im.authorizers {
		apigwv2Authorizers.Put(apigwv2StoreKey(api.ApiId, a.AuthorizerId), a)
	}
	for _, it := range im.created {
		apigwv2Integrations.Put(apigwv2StoreKey(api.ApiId, it.IntegrationId), it)
	}
	for _, rt := range im.routes {
		apigwv2Routes.Put(apigwv2StoreKey(api.ApiId, rt.RouteId), rt)
	}
	apigwv2Changed(api.ApiId)
	sim.WriteJSON(w, status, struct {
		APIGWv2Api
		ImportInfo []string `json:"importInfo,omitempty"`
		Warnings   []string `json:"warnings,omitempty"`
	}{api, im.info, im.warnings})
}

func handleAPIGWv2ImportApi(w http.ResponseWriter, r *http.Request) {
	apiID := apigwRandomLower(10)
	apigwv2RunImport(w, r, APIGWv2Api{
		ApiId: apiID, Name: "", ProtocolType: "HTTP", CreatedDate: apigwv2Now(),
		ApiEndpoint:               "https://" + apiID + ".execute-api." + awsRegion() + ".amazonaws.com",
		ApiKeySelectionExpression: "$request.header.x-api-key",
		RouteSelectionExpression:  apigwv2HTTPRouteSelection,
	}, false, http.StatusCreated)
}

func handleAPIGWv2ReimportApi(w http.ResponseWriter, r *http.Request) {
	apiID := sim.PathParam(r, "apiId")
	api, ok := apigwv2Apis.Get(apiID)
	if !ok {
		apigwv2APINotFound(w, apiID)
		return
	}
	if api.ProtocolType != "HTTP" {
		apigwv2BadRequest(w, "ReimportApi is supported only for HTTP APIs")
		return
	}
	apigwv2RunImport(w, r, api, true, http.StatusCreated)
}

// apigwv2ExportPathParams lists the path parameters a route's path declares.
func apigwv2ExportPathParams(path string) []any {
	var out []any
	for _, m := range apigwv2OpenAPIPathParam.FindAllString(path, -1) {
		out = append(out, map[string]any{"name": strings.Trim(m, "{}"), "in": "path", "required": true, "schema": map[string]any{"type": "string"}})
	}
	return out
}

func apigwv2ExportIntegration(it APIGWv2Integration) map[string]any {
	out := map[string]any{
		"type":                 strings.ToLower(it.IntegrationType),
		"uri":                  it.IntegrationUri,
		"payloadFormatVersion": it.PayloadFormatVersion,
		"connectionType":       it.ConnectionType,
		"timeoutInMillis":      it.TimeoutInMillis,
	}
	put := func(k, v string) {
		if v != "" {
			out[k] = v
		}
	}
	put("httpMethod", it.IntegrationMethod)
	put("integrationSubtype", it.IntegrationSubtype)
	put("credentials", it.CredentialsArn)
	put("connectionId", it.ConnectionId)
	put("description", it.Description)
	if len(it.RequestParameters) > 0 {
		out["requestParameters"] = it.RequestParameters
	}
	if len(it.ResponseParameters) > 0 {
		out["responseParameters"] = it.ResponseParameters
	}
	if it.TlsConfig != nil {
		out["tlsConfig"] = it.TlsConfig
	}
	return out
}

func apigwv2ExportScheme(a APIGWv2Authorizer) map[string]any {
	az := map[string]any{"identitySource": strings.Join(a.IdentitySource, ", ")}
	if a.AuthorizerResultTtlInSeconds > 0 {
		az["authorizerResultTtlInSeconds"] = a.AuthorizerResultTtlInSeconds
	}
	if a.AuthorizerType == "JWT" {
		az["type"] = "jwt"
		az["jwtConfiguration"] = a.JwtConfiguration
		return map[string]any{"type": "oauth2", "flows": map[string]any{}, "x-amazon-apigateway-authorizer": az}
	}
	az["type"] = "request"
	az["authorizerUri"] = a.AuthorizerUri
	az["authorizerPayloadFormatVersion"] = a.AuthorizerPayloadFormatVersion
	az["enableSimpleResponses"] = a.EnableSimpleResponses
	if a.AuthorizerCredentialsArn != "" {
		az["authorizerCredentials"] = a.AuthorizerCredentialsArn
	}
	name, in := "Unused", "header"
	if len(a.IdentitySource) == 1 {
		if h, ok := strings.CutPrefix(a.IdentitySource[0], "$request.header."); ok {
			name = h
		} else if q, ok := strings.CutPrefix(a.IdentitySource[0], "$request.querystring."); ok {
			name, in = q, "query"
		}
	}
	return map[string]any{"type": "apiKey", "name": name, "in": in, "x-amazon-apigateway-authorizer": az}
}

// apigwv2ExportDocument renders an API as the OpenAPI 3.0 definition an import
// rebuilds it from, with or without the API Gateway extensions.
func apigwv2ExportDocument(d apigwv2DeployedApi, stageName string, extensions bool) map[string]any {
	api := d.Api
	info := map[string]any{"title": api.Name, "version": api.Version}
	if api.Version == "" {
		info["version"] = api.CreatedDate
	}
	if api.Description != "" {
		info["description"] = api.Description
	}
	doc := map[string]any{
		"openapi": "3.0.1",
		"info":    info,
		"servers": []any{map[string]any{
			"url":       api.ApiEndpoint + "/{basePath}",
			"variables": map[string]any{"basePath": map[string]any{"default": strings.TrimPrefix(stageName, "$default")}},
		}},
	}
	schemes := map[string]any{}
	authorizerNames := map[string]string{}
	for id, a := range d.Authorizers {
		authorizerNames[id] = a.Name
		schemes[a.Name] = apigwv2ExportScheme(a)
	}
	paths := map[string]any{}
	for _, rt := range d.Routes {
		method, path := "x-amazon-apigateway-any-method", "/$default"
		if rt.RouteKey != "$default" {
			verb, p, _ := strings.Cut(rt.RouteKey, " ")
			path = p
			if verb != "ANY" {
				method = strings.ToLower(verb)
			}
		}
		if method == "x-amazon-apigateway-any-method" && !extensions {
			continue
		}
		op := map[string]any{"responses": map[string]any{"default": map[string]any{"description": "Default response for " + rt.RouteKey}}}
		if params := apigwv2ExportPathParams(path); len(params) > 0 {
			op["parameters"] = params
		}
		if rt.OperationName != "" {
			op["operationId"] = rt.OperationName
		}
		if extensions {
			if rt.RouteKey == "$default" {
				op["isDefaultRoute"] = true
			}
			if id, ok := strings.CutPrefix(rt.Target, "integrations/"); ok {
				if it, ok := d.Integrations[id]; ok {
					op["x-amazon-apigateway-integration"] = apigwv2ExportIntegration(it)
				}
			}
			switch rt.AuthorizationType {
			case "AWS_IAM":
				schemes["sigv4"] = map[string]any{"type": "apiKey", "name": "Authorization", "in": "header", "x-amazon-apigateway-authtype": "awsSigv4"}
				op["security"] = []any{map[string]any{"sigv4": []string{}}}
			case "JWT", "CUSTOM":
				scopes := rt.AuthorizationScopes
				if scopes == nil {
					scopes = []string{}
				}
				op["security"] = []any{map[string]any{authorizerNames[rt.AuthorizerId]: scopes}}
			}
		}
		entry, ok := paths[path].(map[string]any)
		if !ok {
			entry = map[string]any{}
			paths[path] = entry
		}
		entry[method] = op
	}
	doc["paths"] = paths
	if extensions {
		if len(schemes) > 0 {
			doc["components"] = map[string]any{"securitySchemes": schemes}
		}
		if api.CorsConfiguration != nil {
			doc["x-amazon-apigateway-cors"] = api.CorsConfiguration
		}
		if api.DisableExecuteApiEndpoint {
			doc["x-amazon-apigateway-endpoint-configuration"] = map[string]any{"disableExecuteApiEndpoint": true}
		}
		doc["x-amazon-apigateway-importexport-version"] = "1.0"
	}
	return doc
}

func handleAPIGWv2ExportApi(w http.ResponseWriter, r *http.Request) {
	apiID := sim.PathParam(r, "apiId")
	api, ok := apigwv2Apis.Get(apiID)
	if !ok {
		apigwv2APINotFound(w, apiID)
		return
	}
	if api.ProtocolType != "HTTP" {
		apigwv2BadRequest(w, "ExportApi is supported only for HTTP APIs")
		return
	}
	if spec := sim.PathParam(r, "specification"); spec != "OAS30" {
		apigwv2BadRequest(w, "Invalid specification %s: OAS30 is the only supported value", spec)
		return
	}
	q := r.URL.Query()
	outputType := q.Get("outputType")
	if outputType != "JSON" && outputType != "YAML" {
		apigwv2BadRequest(w, "Invalid outputType %s: the valid values are JSON and YAML", outputType)
		return
	}
	if v := q.Get("exportVersion"); v != "" && v != "1.0" {
		apigwv2BadRequest(w, "Invalid exportVersion %s: the only supported version is 1.0", v)
		return
	}
	extensions := !strings.EqualFold(q.Get("includeExtensions"), "false")
	stageName := q.Get("stageName")
	source := apigwv2Snapshot(api)
	if stageName != "" {
		stage, ok := apigwv2Stages.Get(apigwv2StoreKey(apiID, stageName))
		if !ok {
			apigwv2StageNotFound(w, stageName)
			return
		}
		deployed, ok := apigwv2DeployedApis.Get(apigwv2StoreKey(apiID, stage.DeploymentId))
		if !ok {
			apigwv2BadRequest(w, "Stage %s has no deployment to export", stageName)
			return
		}
		source = deployed
	}
	out, err := json.MarshalIndent(apigwv2ExportDocument(source, stageName, extensions), "", "  ")
	if err == nil && outputType == "YAML" {
		var generic any
		if err = json.Unmarshal(out, &generic); err == nil {
			out, err = yaml.Marshal(generic)
		}
	}
	if err != nil {
		apigwv2BadRequest(w, "%s", err.Error())
		return
	}
	// ExportApiResponse has a single @httpPayload blob, so write the raw document.
	w.Header().Set("Content-Type", "application/octet-stream")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(out)
}
