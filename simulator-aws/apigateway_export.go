package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/e6qu/sockerless-cloud/sim"
)

// apigwDeployedApi is the definition a deployment froze: what its stages
// serve and what GetExport writes, whatever the API defines since.
type apigwDeployedApi struct {
	Api              APIGWRestApi                      `json:"api"`
	Paths            map[string]map[string]APIGWMethod `json:"paths"`
	ResourceIds      map[string]string                 `json:"resourceIds,omitempty"`
	Models           []APIGWModel                      `json:"models,omitempty"`
	Authorizers      []APIGWAuthorizer                 `json:"authorizers,omitempty"`
	Validators       []APIGWRequestValidator           `json:"validators,omitempty"`
	GatewayResponses []APIGWGatewayResponse            `json:"gatewayResponses,omitempty"`
}

type APIGWMethodSnapshot struct {
	AuthorizationType string `json:"authorizationType,omitempty"`
	ApiKeyRequired    bool   `json:"apiKeyRequired"`
}

// Keyed like APIGWDeployment.
var apigwDeployedApis sim.Store[apigwDeployedApi]

func apigwListItems[T any](store sim.Store[T], apiId string) []T {
	var out []T
	for _, k := range store.ListPrefix(apiId + "/") {
		out = append(out, k.Item)
	}
	return out
}

// apigwSnapshot freezes the API's definition for a deployment, refusing an
// API without methods or with a method that has no integration.
func apigwSnapshot(api APIGWRestApi) (apigwDeployedApi, string) {
	snap := apigwDeployedApi{Api: api, Paths: map[string]map[string]APIGWMethod{}, ResourceIds: map[string]string{}}
	for _, res := range apigwListItems(apigwResources, api.Id) {
		snap.ResourceIds[res.Path] = res.Id
		for _, k := range apigwMethods.ListPrefix(api.Id + "/" + res.Id + "/") {
			view := apigwMethodView(k.Item)
			if view.MethodIntegration == nil {
				return snap, "No integration defined for method"
			}
			if snap.Paths[res.Path] == nil {
				snap.Paths[res.Path] = map[string]APIGWMethod{}
			}
			snap.Paths[res.Path][k.Item.HttpMethod] = view
		}
	}
	if len(snap.Paths) == 0 {
		return snap, "The REST API doesn't contain any methods"
	}
	snap.Models = apigwListItems(apigwModels, api.Id)
	snap.Authorizers = apigwListItems(apigwAuthorizers, api.Id)
	snap.Validators = apigwListItems(apigwRequestValidators, api.Id)
	snap.GatewayResponses = apigwListItems(apigwGatewayResponses, api.Id)
	return snap, ""
}

func apigwApiSummary(snap apigwDeployedApi) map[string]map[string]APIGWMethodSnapshot {
	out := map[string]map[string]APIGWMethodSnapshot{}
	for path, methods := range snap.Paths {
		out[path] = map[string]APIGWMethodSnapshot{}
		for verb, m := range methods {
			out[path][verb] = APIGWMethodSnapshot{AuthorizationType: m.AuthorizationType, ApiKeyRequired: m.ApiKeyRequired}
		}
	}
	return out
}

// apigwExport writes one deployed API as an OpenAPI 3.0 or Swagger 2.0
// document, with the API Gateway extensions the request names.
type apigwExport struct {
	snap       apigwDeployedApi
	swagger    bool
	extensions map[string]bool
	schemes    map[string]any
}

func (e *apigwExport) has(names ...string) bool {
	return slices.ContainsFunc(names, func(n string) bool { return e.extensions[n] })
}

func (e *apigwExport) modelRef(name string) map[string]any {
	if e.swagger {
		return map[string]any{"$ref": "#/definitions/" + name}
	}
	return map[string]any{"$ref": "#/components/schemas/" + name}
}

func (e *apigwExport) stringSchema() map[string]any {
	if e.swagger {
		return map[string]any{"type": "string"}
	}
	return map[string]any{"schema": map[string]any{"type": "string"}}
}

var apigwExportParameterLocations = map[string]string{
	"path": "path", "querystring": "query", "multivaluequerystring": "query", "header": "header", "multivalueheader": "header",
}

func (e *apigwExport) parameters(m APIGWMethod) []any {
	var out []any
	for _, key := range slices.Sorted(maps.Keys(m.RequestParameters)) {
		rest, ok := strings.CutPrefix(key, "method.request.")
		if !ok {
			continue
		}
		location, name, _ := strings.Cut(rest, ".")
		in, ok := apigwExportParameterLocations[location]
		if !ok {
			continue
		}
		p := map[string]any{"name": name, "in": in, "required": m.RequestParameters[key] || in == "path"}
		maps.Copy(p, e.stringSchema())
		out = append(out, p)
	}
	return out
}

func (e *apigwExport) responses(m APIGWMethod) map[string]any {
	out := map[string]any{}
	for _, status := range slices.Sorted(maps.Keys(m.MethodResponses)) {
		mr := m.MethodResponses[status]
		r := map[string]any{"description": status + " response"}
		headers := map[string]any{}
		for _, key := range slices.Sorted(maps.Keys(mr.ResponseParameters)) {
			if name, ok := strings.CutPrefix(key, "method.response.header."); ok {
				headers[name] = e.stringSchema()
			}
		}
		if len(headers) > 0 {
			r["headers"] = headers
		}
		if e.swagger {
			for _, ct := range slices.Sorted(maps.Keys(mr.ResponseModels)) {
				r["schema"] = e.modelRef(mr.ResponseModels[ct])
				break
			}
		} else if len(mr.ResponseModels) > 0 {
			content := map[string]any{}
			for ct, model := range mr.ResponseModels {
				content[ct] = map[string]any{"schema": e.modelRef(model)}
			}
			r["content"] = content
		}
		out[status] = r
	}
	return out
}

func (e *apigwExport) authorizer(id string) (APIGWAuthorizer, bool) {
	for _, a := range e.snap.Authorizers {
		if a.Id == id {
			return a, true
		}
	}
	return APIGWAuthorizer{}, false
}

// security returns the operation's security requirement, declaring each
// scheme it names.
func (e *apigwExport) security(m APIGWMethod) []any {
	req := map[string]any{}
	switch m.AuthorizationType {
	case "AWS_IAM":
		e.schemes["sigv4"] = map[string]any{"type": "apiKey", "name": "Authorization", "in": "header", "x-amazon-apigateway-authtype": "awsSigv4"}
		req["sigv4"] = []string{}
	case "CUSTOM", "COGNITO_USER_POOLS":
		a, ok := e.authorizer(m.AuthorizerId)
		if !ok {
			break
		}
		header := "Unused"
		if name, ok := strings.CutPrefix(a.IdentitySource, "method.request.header."); ok {
			header = name
		}
		authType := "custom"
		if a.Type == "COGNITO_USER_POOLS" {
			authType = "cognito_user_pools"
		}
		scheme := map[string]any{"type": "apiKey", "name": header, "in": "header", "x-amazon-apigateway-authtype": authType}
		if e.has("authorizers", "apigateway") {
			ext := map[string]any{"type": strings.ToLower(a.Type)}
			for k, v := range map[string]string{"authorizerUri": a.AuthorizerUri, "authorizerCredentials": a.AuthorizerCredentials,
				"identitySource": a.IdentitySource, "identityValidationExpression": a.IdentityValidationExpression} {
				if v != "" {
					ext[k] = v
				}
			}
			if a.AuthorizerResultTtlInSeconds != nil {
				ext["authorizerResultTtlInSeconds"] = *a.AuthorizerResultTtlInSeconds
			}
			if len(a.ProviderARNs) > 0 {
				ext["providerARNs"] = a.ProviderARNs
			}
			scheme["x-amazon-apigateway-authorizer"] = ext
		}
		e.schemes[a.Name] = scheme
		scopes := m.AuthorizationScopes
		if scopes == nil {
			scopes = []string{}
		}
		req[a.Name] = scopes
	}
	if m.ApiKeyRequired {
		e.schemes["api_key"] = map[string]any{"type": "apiKey", "name": "x-api-key", "in": "header"}
		req["api_key"] = []string{}
	}
	if len(req) == 0 {
		return nil
	}
	return []any{req}
}

func apigwSetNonEmpty(out map[string]any, key string, v any) {
	switch t := v.(type) {
	case string:
		if t == "" {
			return
		}
	case int:
		if t == 0 {
			return
		}
	case []string:
		if len(t) == 0 {
			return
		}
	case map[string]string:
		if len(t) == 0 {
			return
		}
	}
	out[key] = v
}

func apigwExportIntegration(in APIGWIntegration) map[string]any {
	out := map[string]any{"type": strings.ToLower(in.Type)}
	apigwSetNonEmpty(out, "httpMethod", in.IntegrationHttpMethod)
	apigwSetNonEmpty(out, "uri", in.Uri)
	apigwSetNonEmpty(out, "credentials", in.Credentials)
	if in.ConnectionType == "VPC_LINK" {
		out["connectionType"] = in.ConnectionType
		apigwSetNonEmpty(out, "connectionId", in.ConnectionId)
	}
	apigwSetNonEmpty(out, "integrationTarget", in.IntegrationTarget)
	apigwSetNonEmpty(out, "passthroughBehavior", strings.ToLower(in.PassthroughBehavior))
	apigwSetNonEmpty(out, "contentHandling", in.ContentHandling)
	apigwSetNonEmpty(out, "responseTransferMode", in.ResponseTransferMode)
	apigwSetNonEmpty(out, "requestParameters", in.RequestParameters)
	apigwSetNonEmpty(out, "requestTemplates", in.RequestTemplates)
	apigwSetNonEmpty(out, "timeoutInMillis", in.TimeoutInMillis)
	apigwSetNonEmpty(out, "cacheNamespace", in.CacheNamespace)
	apigwSetNonEmpty(out, "cacheKeyParameters", in.CacheKeyParameters)
	if in.TlsConfig != nil {
		out["tlsConfig"] = in.TlsConfig
	}
	responses := map[string]any{}
	for _, status := range slices.Sorted(maps.Keys(in.IntegrationResponses)) {
		ir := in.IntegrationResponses[status]
		r := map[string]any{"statusCode": status}
		apigwSetNonEmpty(r, "responseParameters", ir.ResponseParameters)
		apigwSetNonEmpty(r, "responseTemplates", ir.ResponseTemplates)
		apigwSetNonEmpty(r, "contentHandling", ir.ContentHandling)
		pattern := ir.SelectionPattern
		if pattern == "" {
			pattern = "default"
		}
		responses[pattern] = r
	}
	if len(responses) > 0 {
		out["responses"] = responses
	}
	return out
}

func (e *apigwExport) validatorName(id string) string {
	for _, v := range e.snap.Validators {
		if v.Id == id {
			return v.Name
		}
	}
	return ""
}

func (e *apigwExport) operation(m APIGWMethod) map[string]any {
	op := map[string]any{}
	apigwSetNonEmpty(op, "operationId", m.OperationName)
	params := e.parameters(m)
	if e.swagger && len(m.RequestModels) > 0 {
		cts := slices.Sorted(maps.Keys(m.RequestModels))
		op["consumes"] = cts
		model := m.RequestModels[cts[0]]
		params = append(params, map[string]any{"in": "body", "name": model, "required": true, "schema": e.modelRef(model)})
	}
	if len(params) > 0 {
		op["parameters"] = params
	}
	if !e.swagger && len(m.RequestModels) > 0 {
		content := map[string]any{}
		for ct, model := range m.RequestModels {
			content[ct] = map[string]any{"schema": e.modelRef(model)}
		}
		op["requestBody"] = map[string]any{"content": content, "required": true}
	}
	op["responses"] = e.responses(m)
	if sec := e.security(m); sec != nil {
		op["security"] = sec
	}
	if e.has("integrations", "apigateway") && m.MethodIntegration != nil {
		op["x-amazon-apigateway-integration"] = apigwExportIntegration(*m.MethodIntegration)
	}
	if e.has("apigateway") && m.RequestValidatorId != "" {
		apigwSetNonEmpty(op, "x-amazon-apigateway-request-validator", e.validatorName(m.RequestValidatorId))
	}
	return op
}

func (e *apigwExport) schemas() map[string]any {
	modelURL := "https://apigateway.amazonaws.com/restapis/" + e.snap.Api.Id + "/models/"
	ref := "#/components/schemas/"
	if e.swagger {
		ref = "#/definitions/"
	}
	out := map[string]any{}
	for _, m := range e.snap.Models {
		var schema any
		if err := json.Unmarshal([]byte(strings.ReplaceAll(m.Schema, modelURL, ref)), &schema); err != nil {
			schema = map[string]any{}
		}
		out[m.Name] = schema
	}
	return out
}

func (e *apigwExport) apiExtensions(doc map[string]any) {
	api := e.snap.Api
	apigwSetNonEmpty(doc, "x-amazon-apigateway-binary-media-types", api.BinaryMediaTypes)
	apigwSetNonEmpty(doc, "x-amazon-apigateway-api-key-source", api.ApiKeySource)
	if api.MinimumCompressionSize != nil {
		doc["x-amazon-apigateway-minimum-compression-size"] = *api.MinimumCompressionSize
	}
	if api.Policy != "" {
		var policy any
		if json.Unmarshal([]byte(api.Policy), &policy) == nil {
			doc["x-amazon-apigateway-policy"] = policy
		}
	}
	if ec := api.EndpointConfiguration; ec != nil && (len(ec.VpcEndpointIds) > 0 || api.DisableExecuteApiEndpoint) {
		ext := map[string]any{"disableExecuteApiEndpoint": api.DisableExecuteApiEndpoint}
		apigwSetNonEmpty(ext, "vpcEndpointIds", ec.VpcEndpointIds)
		doc["x-amazon-apigateway-endpoint-configuration"] = ext
	}
	validators := map[string]any{}
	for _, v := range e.snap.Validators {
		validators[v.Name] = map[string]any{"validateRequestBody": v.ValidateRequestBody, "validateRequestParameters": v.ValidateRequestParameters}
	}
	if len(validators) > 0 {
		doc["x-amazon-apigateway-request-validators"] = validators
	}
	responses := map[string]any{}
	for _, g := range e.snap.GatewayResponses {
		r := map[string]any{}
		apigwSetNonEmpty(r, "statusCode", g.StatusCode)
		apigwSetNonEmpty(r, "responseParameters", g.ResponseParameters)
		apigwSetNonEmpty(r, "responseTemplates", g.ResponseTemplates)
		responses[g.ResponseType] = r
	}
	if len(responses) > 0 {
		doc["x-amazon-apigateway-gateway-responses"] = responses
	}
}

func (e *apigwExport) document(d APIGWDeployment, stageName string) map[string]any {
	api := e.snap.Api
	info := map[string]any{"title": api.Name, "version": time.Unix(d.CreatedDate, 0).UTC().Format(time.RFC3339)}
	apigwSetNonEmpty(info, "description", api.Description)
	host := api.Id + ".execute-api." + awsRegion() + ".amazonaws.com"
	doc := map[string]any{"info": info}
	if e.swagger {
		doc["swagger"] = "2.0"
		doc["host"] = host
		doc["basePath"] = "/" + stageName
		doc["schemes"] = []string{"https"}
	} else {
		doc["openapi"] = "3.0.1"
		doc["servers"] = []any{map[string]any{
			"url":       "https://" + host + "/{basePath}",
			"variables": map[string]any{"basePath": map[string]any{"default": stageName}},
		}}
	}
	paths := map[string]any{}
	for path, methods := range e.snap.Paths {
		item := map[string]any{}
		for verb, m := range methods {
			key := strings.ToLower(verb)
			if verb == "ANY" {
				key = "x-amazon-apigateway-any-method"
			}
			item[key] = e.operation(m)
		}
		paths[path] = item
	}
	doc["paths"] = paths
	schemas := e.schemas()
	if e.swagger {
		apigwSetNonEmptyMap(doc, "definitions", schemas)
		apigwSetNonEmptyMap(doc, "securityDefinitions", e.schemes)
	} else {
		components := map[string]any{}
		apigwSetNonEmptyMap(components, "schemas", schemas)
		apigwSetNonEmptyMap(components, "securitySchemes", e.schemes)
		apigwSetNonEmptyMap(doc, "components", components)
	}
	if e.has("apigateway") {
		e.apiExtensions(doc)
	}
	return doc
}

func apigwSetNonEmptyMap(out map[string]any, key string, v map[string]any) {
	if len(v) > 0 {
		out[key] = v
	}
}

var apigwExportMediaTypes = map[string]string{"application/json": "json", "application/yaml": "yaml"}

func handleAPIGWGetExport(w http.ResponseWriter, r *http.Request) {
	restApiId := sim.PathParam(r, "restApiId")
	stageName := sim.PathParam(r, "stageName")
	exportType := sim.PathParam(r, "exportType")
	if _, ok := apigwRestApis.Get(restApiId); !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid REST API identifier specified")
		return
	}
	stage, ok := apigwStages.Get(apigwStageKey(restApiId, stageName))
	if !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid stage identifier specified")
		return
	}
	if exportType != "oas30" && exportType != "swagger" {
		AWSError(w, "BadRequestException", "No export type called "+exportType+" exists", http.StatusBadRequest)
		return
	}
	accepts := r.Header.Get("Accept")
	if accepts == "" || accepts == "*/*" {
		accepts = "application/json"
	}
	format, ok := apigwExportMediaTypes[accepts]
	if !ok {
		AWSError(w, "BadRequestException", "Unsupported accept type specified: "+accepts, http.StatusBadRequest)
		return
	}
	d, _ := apigwDeployments.Get(apigwDeploymentKey(restApiId, stage.DeploymentId))
	snap, ok := apigwDeployedApis.Get(apigwDeploymentKey(restApiId, stage.DeploymentId))
	if !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid Deployment identifier specified")
		return
	}
	e := &apigwExport{snap: snap, swagger: exportType == "swagger", extensions: map[string]bool{}, schemes: map[string]any{}}
	for _, v := range strings.Split(r.URL.Query().Get("extensions"), ",") {
		if v = strings.TrimSpace(v); v != "" {
			e.extensions[v] = true
		}
	}
	doc := e.document(d, stageName)
	if v, ok := apigwDocVersions.Get(stage.RestApiId + "/" + stage.DocumentationVersion); ok && stage.DocumentationVersion != "" {
		apigwDocPropagation{parts: v.Parts, swagger: e.swagger}.document(doc)
	}
	if documentation, ok := apigwExportDocumentation(stage); ok {
		doc["x-amazon-apigateway-documentation"] = documentation
	}
	var body []byte
	var err error
	if format == "yaml" {
		body, err = yaml.Marshal(doc)
	} else {
		body, err = json.MarshalIndent(doc, "", "  ")
	}
	if err != nil {
		AWSError(w, "InternalFailure", err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", accepts)
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%s_%s_%s.%s", restApiId, stageName, exportType, format))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}
