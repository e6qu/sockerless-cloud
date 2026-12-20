package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/e6qu/sockerless-cloud/sim"
)

// oasDoc holds the parts of an OpenAPI 2.0 or 3.0 document that API Gateway
// imports, with the API Gateway extensions to OpenAPI.
type oasDoc struct {
	Swagger  string `json:"swagger"`
	OpenAPI  string `json:"openapi"`
	Info     struct{ Title, Description, Version string }
	BasePath string `json:"basePath"`
	Servers  []struct {
		URL       string `json:"url"`
		Variables map[string]struct {
			Default string `json:"default"`
		} `json:"variables"`
	} `json:"servers"`
	Paths       map[string]map[string]json.RawMessage `json:"paths"`
	Definitions map[string]json.RawMessage            `json:"definitions"`
	Parameters  map[string]oasParameter               `json:"parameters"`
	Responses   map[string]oasResponse                `json:"responses"`
	Components  struct {
		Schemas         map[string]json.RawMessage   `json:"schemas"`
		Parameters      map[string]oasParameter      `json:"parameters"`
		Responses       map[string]oasResponse       `json:"responses"`
		RequestBodies   map[string]oasRequestBody    `json:"requestBodies"`
		SecuritySchemes map[string]oasSecurityScheme `json:"securitySchemes"`
	} `json:"components"`
	SecurityDefinitions map[string]oasSecurityScheme `json:"securityDefinitions"`
	Security            []map[string][]string        `json:"security"`
	Consumes            []string                     `json:"consumes"`
	Produces            []string                     `json:"produces"`

	ApiKeySource          string          `json:"x-amazon-apigateway-api-key-source"`
	BinaryMediaTypes      []string        `json:"x-amazon-apigateway-binary-media-types"`
	MinimumCompression    *int            `json:"x-amazon-apigateway-minimum-compression-size"`
	Policy                json.RawMessage `json:"x-amazon-apigateway-policy"`
	EndpointConfiguration *struct {
		VpcEndpointIds            []string `json:"vpcEndpointIds"`
		DisableExecuteApiEndpoint *bool    `json:"disableExecuteApiEndpoint"`
		IpAddressType             string   `json:"ipAddressType"`
	} `json:"x-amazon-apigateway-endpoint-configuration"`
	GatewayResponses map[string]struct {
		StatusCode         string            `json:"statusCode"`
		ResponseParameters map[string]string `json:"responseParameters"`
		ResponseTemplates  map[string]string `json:"responseTemplates"`
	} `json:"x-amazon-apigateway-gateway-responses"`
	RequestValidators map[string]struct {
		ValidateRequestBody       bool `json:"validateRequestBody"`
		ValidateRequestParameters bool `json:"validateRequestParameters"`
	} `json:"x-amazon-apigateway-request-validators"`
	RequestValidator string            `json:"x-amazon-apigateway-request-validator"`
	Documentation    *oasDocumentation `json:"x-amazon-apigateway-documentation"`
}

type oasSchemaRef struct {
	Ref string `json:"$ref"`
}

type oasParameter struct {
	Ref      string `json:"$ref"`
	Name     string `json:"name"`
	In       string `json:"in"`
	Required bool   `json:"required"`
	Schema   *oasSchemaRef
}

type oasMediaType struct {
	Schema *oasSchemaRef `json:"schema"`
}

type oasRequestBody struct {
	Ref     string                  `json:"$ref"`
	Content map[string]oasMediaType `json:"content"`
}

type oasResponse struct {
	Ref     string                     `json:"$ref"`
	Headers map[string]json.RawMessage `json:"headers"`
	Schema  *oasSchemaRef              `json:"schema"`
	Content map[string]oasMediaType    `json:"content"`
}

type oasIntegrationResponse struct {
	StatusCode         string            `json:"statusCode"`
	ResponseParameters map[string]string `json:"responseParameters"`
	ResponseTemplates  map[string]string `json:"responseTemplates"`
	ContentHandling    string            `json:"contentHandling"`
}

type oasIntegration struct {
	Type                 string                            `json:"type"`
	Uri                  string                            `json:"uri"`
	HttpMethod           string                            `json:"httpMethod"`
	Credentials          string                            `json:"credentials"`
	ConnectionType       string                            `json:"connectionType"`
	ConnectionId         string                            `json:"connectionId"`
	IntegrationTarget    string                            `json:"integrationTarget"`
	PassthroughBehavior  string                            `json:"passthroughBehavior"`
	ContentHandling      string                            `json:"contentHandling"`
	ResponseTransferMode string                            `json:"responseTransferMode"`
	CacheNamespace       string                            `json:"cacheNamespace"`
	CacheKeyParameters   []string                          `json:"cacheKeyParameters"`
	TimeoutInMillis      int                               `json:"timeoutInMillis"`
	RequestParameters    map[string]string                 `json:"requestParameters"`
	RequestTemplates     map[string]string                 `json:"requestTemplates"`
	TlsConfig            *APIGWTlsConfig                   `json:"tlsConfig"`
	Responses            map[string]oasIntegrationResponse `json:"responses"`
}

type oasOperation struct {
	OperationId      string                 `json:"operationId"`
	Parameters       []oasParameter         `json:"parameters"`
	RequestBody      *oasRequestBody        `json:"requestBody"`
	Consumes         []string               `json:"consumes"`
	Produces         []string               `json:"produces"`
	Responses        map[string]oasResponse `json:"responses"`
	Security         *[]map[string][]string `json:"security"`
	Integration      *oasIntegration        `json:"x-amazon-apigateway-integration"`
	RequestValidator string                 `json:"x-amazon-apigateway-request-validator"`
	Auth             *struct {
		Type string `json:"type"`
	} `json:"x-amazon-apigateway-auth"`
}

type oasAuthorizer struct {
	Type                         string   `json:"type"`
	AuthorizerUri                string   `json:"authorizerUri"`
	AuthorizerCredentials        string   `json:"authorizerCredentials"`
	IdentitySource               string   `json:"identitySource"`
	IdentityValidationExpression string   `json:"identityValidationExpression"`
	AuthorizerResultTtlInSeconds *int     `json:"authorizerResultTtlInSeconds"`
	ProviderARNs                 []string `json:"providerARNs"`
}

type oasSecurityScheme struct {
	Type       string         `json:"type"`
	Name       string         `json:"name"`
	In         string         `json:"in"`
	AuthType   string         `json:"x-amazon-apigateway-authtype"`
	Authorizer *oasAuthorizer `json:"x-amazon-apigateway-authorizer"`
}

// apigwYAMLValue turns a YAML node into the value encoding/json would decode,
// keeping each mapping key as its literal text: an OpenAPI response code such
// as 200 stays the key "200".
func apigwYAMLValue(n *yaml.Node) (any, error) {
	switch n.Kind {
	case yaml.DocumentNode:
		if len(n.Content) == 0 {
			return nil, nil
		}
		return apigwYAMLValue(n.Content[0])
	case yaml.MappingNode:
		out := make(map[string]any, len(n.Content)/2)
		for i := 0; i+1 < len(n.Content); i += 2 {
			v, err := apigwYAMLValue(n.Content[i+1])
			if err != nil {
				return nil, err
			}
			out[n.Content[i].Value] = v
		}
		return out, nil
	case yaml.SequenceNode:
		out := make([]any, 0, len(n.Content))
		for _, c := range n.Content {
			v, err := apigwYAMLValue(c)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
		return out, nil
	case yaml.AliasNode:
		return apigwYAMLValue(n.Alias)
	}
	var v any
	if err := n.Decode(&v); err != nil {
		return nil, err
	}
	return v, nil
}

// apigwOpenAPIJSON returns an OpenAPI document given in JSON or YAML as JSON.
func apigwOpenAPIJSON(body []byte) ([]byte, error) {
	if json.Valid(body) {
		return body, nil
	}
	var node yaml.Node
	if err := yaml.Unmarshal(body, &node); err != nil {
		return nil, err
	}
	v, err := apigwYAMLValue(&node)
	if err != nil {
		return nil, err
	}
	return json.Marshal(v)
}

// apigwParseOpenAPI reads an OpenAPI document in JSON or YAML.
func apigwParseOpenAPI(body []byte) (*oasDoc, error) {
	raw, err := apigwOpenAPIJSON(body)
	if err != nil {
		return nil, err
	}
	var doc oasDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	if doc.Swagger == "" && doc.OpenAPI == "" {
		return nil, fmt.Errorf("the document declares neither swagger nor openapi")
	}
	return &doc, nil
}

func (d *oasDoc) schemes() map[string]oasSecurityScheme {
	if d.OpenAPI != "" {
		return d.Components.SecuritySchemes
	}
	return d.SecurityDefinitions
}

func (d *oasDoc) schemas() map[string]json.RawMessage {
	if d.OpenAPI != "" {
		return d.Components.Schemas
	}
	return d.Definitions
}

// basePath returns the document's base path: swagger's basePath, or the path
// of an OpenAPI 3 document's first server URL with its variables filled.
func (d *oasDoc) basePath() string {
	if d.Swagger != "" {
		return d.BasePath
	}
	if len(d.Servers) == 0 {
		return ""
	}
	s := d.Servers[0]
	u := s.URL
	for name, v := range s.Variables {
		u = strings.ReplaceAll(u, "{"+name+"}", v.Default)
	}
	if parsed, err := url.Parse(u); err == nil {
		return parsed.Path
	}
	return ""
}

func (d *oasDoc) parameter(p oasParameter) oasParameter {
	name := p.Ref[strings.LastIndex(p.Ref, "/")+1:]
	switch {
	case strings.HasPrefix(p.Ref, "#/parameters/"):
		return d.Parameters[name]
	case strings.HasPrefix(p.Ref, "#/components/parameters/"):
		return d.Components.Parameters[name]
	}
	return p
}

func (d *oasDoc) response(r oasResponse) oasResponse {
	name := r.Ref[strings.LastIndex(r.Ref, "/")+1:]
	switch {
	case strings.HasPrefix(r.Ref, "#/responses/"):
		return d.Responses[name]
	case strings.HasPrefix(r.Ref, "#/components/responses/"):
		return d.Components.Responses[name]
	}
	return r
}

// apigwModelName names the model a schema reference points at, or "" for an
// inline schema.
func apigwModelName(ref *oasSchemaRef) string {
	if ref == nil {
		return ""
	}
	for _, prefix := range []string{"#/definitions/", "#/components/schemas/"} {
		if name, ok := strings.CutPrefix(ref.Ref, prefix); ok {
			return name
		}
	}
	return ""
}

// apigwModelSchema rewrites a definition's local references to the model URLs
// API Gateway resolves them by.
func apigwModelSchema(apiId string, schema json.RawMessage) string {
	s := string(schema)
	for _, prefix := range []string{"#/definitions/", "#/components/schemas/"} {
		s = strings.ReplaceAll(s, `"`+prefix, `"https://apigateway.amazonaws.com/restapis/`+apiId+`/models/`)
	}
	return s
}

var apigwOpenAPIVerbs = map[string]string{
	"get": "GET", "put": "PUT", "post": "POST", "delete": "DELETE", "patch": "PATCH",
	"head": "HEAD", "options": "OPTIONS", "x-amazon-apigateway-any-method": "ANY",
}

var apigwRequestParameterLocations = map[string]string{"path": "path", "query": "querystring", "header": "header"}

// apigwImport is one import's state: what it found wrong and the IDs of
// what it created, by name.
type apigwImport struct {
	api         *APIGWRestApi
	doc         *oasDoc
	errors      []string
	warnings    []string
	authorizers map[string]string
	validators  map[string]string
}

func (im *apigwImport) warn(format string, args ...any) {
	im.warnings = append(im.warnings, fmt.Sprintf(format, args...))
}

func (im *apigwImport) fail(format string, args ...any) {
	im.errors = append(im.errors, fmt.Sprintf(format, args...))
}

// apigwImportSettings applies the info object and the API-level extensions.
func (im *apigwImport) apigwImportSettings() {
	api, doc := im.api, im.doc
	if doc.Info.Title != "" {
		api.Name = doc.Info.Title
	}
	if doc.Info.Description != "" {
		api.Description = doc.Info.Description
	}
	if doc.Info.Version != "" {
		api.Version = doc.Info.Version
	}
	if doc.ApiKeySource != "" {
		api.ApiKeySource = doc.ApiKeySource
	}
	if doc.BinaryMediaTypes != nil {
		api.BinaryMediaTypes = doc.BinaryMediaTypes
	}
	if doc.MinimumCompression != nil {
		api.MinimumCompressionSize = doc.MinimumCompression
	}
	if len(doc.Policy) > 0 {
		var policy string
		if json.Unmarshal(doc.Policy, &policy) != nil {
			policy = string(doc.Policy)
		}
		api.Policy = policy
	}
	if ec := doc.EndpointConfiguration; ec != nil {
		if ec.VpcEndpointIds != nil {
			api.EndpointConfiguration.VpcEndpointIds = ec.VpcEndpointIds
		}
		if ec.DisableExecuteApiEndpoint != nil {
			api.DisableExecuteApiEndpoint = *ec.DisableExecuteApiEndpoint
		}
		if ec.IpAddressType != "" {
			api.EndpointConfiguration.IpAddressType = ec.IpAddressType
		}
	}
	if msg := apigwCheckRestApi(api); msg != "" {
		im.fail("%s", msg)
	}
}

// apigwImportComponents creates or updates the models, request validators,
// authorizers and gateway responses the document declares.
func (im *apigwImport) apigwImportComponents() {
	apiId := im.api.Id
	for _, name := range slices.Sorted(maps.Keys(im.doc.schemas())) {
		key := apiId + "/" + name
		m, ok := apigwModels.Get(key)
		if !ok {
			m = APIGWModel{Id: apigwRandomLower(10), Name: name, RestApiId: apiId}
		}
		m.ContentType = "application/json"
		m.Schema = apigwModelSchema(apiId, im.doc.schemas()[name])
		apigwModels.Put(key, m)
	}
	existing := map[string]string{}
	for _, k := range apigwRequestValidators.ListPrefix(apiId + "/") {
		existing[k.Item.Name] = k.Item.Id
	}
	for _, name := range slices.Sorted(maps.Keys(im.doc.RequestValidators)) {
		v := im.doc.RequestValidators[name]
		id := existing[name]
		if id == "" {
			id = apigwRandomLower(6)
		}
		apigwRequestValidators.Put(apiId+"/"+id, APIGWRequestValidator{Id: id, Name: name, RestApiId: apiId,
			ValidateRequestBody: v.ValidateRequestBody, ValidateRequestParameters: v.ValidateRequestParameters})
		im.validators[name] = id
	}
	for name, id := range existing {
		if _, ok := im.validators[name]; !ok {
			im.validators[name] = id
		}
	}
	authorizers := map[string]string{}
	for _, k := range apigwAuthorizers.ListPrefix(apiId + "/") {
		authorizers[k.Item.Name] = k.Item.Id
	}
	for _, name := range slices.Sorted(maps.Keys(im.doc.schemes())) {
		scheme := im.doc.schemes()[name]
		if scheme.Authorizer == nil {
			continue
		}
		az := scheme.Authorizer
		id := authorizers[name]
		if id == "" {
			id = apigwRandomLower(6)
		}
		a := APIGWAuthorizer{
			Id: id, Name: name, RestApiId: apiId,
			Type:                         strings.ToUpper(az.Type),
			AuthType:                     scheme.AuthType,
			AuthorizerUri:                az.AuthorizerUri,
			AuthorizerCredentials:        az.AuthorizerCredentials,
			IdentitySource:               az.IdentitySource,
			IdentityValidationExpression: az.IdentityValidationExpression,
			AuthorizerResultTtlInSeconds: az.AuthorizerResultTtlInSeconds,
			ProviderARNs:                 az.ProviderARNs,
		}
		if a.IdentitySource == "" && scheme.In == "header" && scheme.Name != "" {
			a.IdentitySource = "method.request.header." + scheme.Name
		}
		if msg := apigwCheckAuthorizer(&a); msg != "" {
			im.fail("Unable to create authorizer '%s': %s", name, msg)
			continue
		}
		apigwAuthorizers.Put(apiId+"/"+id, a)
		im.authorizers[name] = id
	}
	for name, id := range authorizers {
		if _, ok := im.authorizers[name]; !ok {
			im.authorizers[name] = id
		}
	}
	for _, responseType := range slices.Sorted(maps.Keys(im.doc.GatewayResponses)) {
		g := im.doc.GatewayResponses[responseType]
		if !slices.Contains(apigwDefaultGatewayResponseTypes, responseType) {
			im.fail("Invalid gateway response type specified: %s", responseType)
			continue
		}
		apigwGatewayResponses.Put(apiId+"/"+responseType, APIGWGatewayResponse{ResponseType: responseType, StatusCode: g.StatusCode,
			ResponseParameters: g.ResponseParameters, ResponseTemplates: g.ResponseTemplates, RestApiId: apiId})
	}
}

// apigwImportResource returns the resource at path, creating each missing
// segment beneath the root.
func (im *apigwImport) apigwImportResource(path string) APIGWResource {
	apiId := im.api.Id
	children := map[string]map[string]APIGWResource{}
	var root APIGWResource
	for _, k := range apigwResources.ListPrefix(apiId + "/") {
		if k.Item.Id == im.api.RootResourceId {
			root = k.Item
			continue
		}
		if children[k.Item.ParentId] == nil {
			children[k.Item.ParentId] = map[string]APIGWResource{}
		}
		children[k.Item.ParentId][k.Item.PathPart] = k.Item
	}
	cur := root
	for _, part := range strings.Split(strings.Trim(path, "/"), "/") {
		if part == "" {
			continue
		}
		next, ok := children[cur.Id][part]
		if !ok {
			next = APIGWResource{Id: apigwRandomLower(10), RestApiId: apiId, ParentId: cur.Id, PathPart: part, Path: apigwChildPath(cur.Path, part)}
			apigwResources.Put(apiId+"/"+next.Id, next)
		}
		cur = next
	}
	return cur
}

// apigwImportSecurity sets the method's authorization from the first security
// requirement the operation, or else the document, names.
func (im *apigwImport) apigwImportSecurity(m *APIGWMethod, op *oasOperation, where string) {
	requirements := im.doc.Security
	if op.Security != nil {
		requirements = *op.Security
	}
	m.AuthorizationType = "NONE"
	if op.Auth != nil && op.Auth.Type != "" {
		m.AuthorizationType = strings.ToUpper(op.Auth.Type)
	}
	if len(requirements) == 0 {
		return
	}
	for name, scopes := range requirements[0] {
		scheme, ok := im.doc.schemes()[name]
		if !ok {
			im.warn("Unable to find security scheme '%s' used by %s", name, where)
			continue
		}
		switch {
		case scheme.Authorizer != nil:
			id, ok := im.authorizers[name]
			if !ok {
				continue
			}
			m.AuthorizerId = id
			if strings.EqualFold(scheme.Authorizer.Type, "cognito_user_pools") {
				m.AuthorizationType = "COGNITO_USER_POOLS"
				m.AuthorizationScopes = scopes
			} else {
				m.AuthorizationType = "CUSTOM"
			}
		case strings.EqualFold(scheme.AuthType, "awsSigv4"):
			m.AuthorizationType = "AWS_IAM"
		case scheme.Type == "apiKey" && strings.EqualFold(scheme.Name, "x-api-key") && scheme.In == "header":
			m.ApiKeyRequired = true
		default:
			im.warn("Unsupported security scheme '%s' used by %s", name, where)
		}
	}
}

func (im *apigwImport) apigwImportModelRef(ref *oasSchemaRef, where string) string {
	name := apigwModelName(ref)
	if name == "" {
		return ""
	}
	if _, ok := im.doc.schemas()[name]; !ok {
		if _, exists := apigwModels.Get(im.api.Id + "/" + name); !exists {
			im.warn("Unable to resolve model reference '%s' in %s", ref.Ref, name+" of "+where)
			return ""
		}
	}
	return name
}

// apigwImportOperation puts one operation's method, method responses,
// integration and integration responses.
func (im *apigwImport) apigwImportOperation(res APIGWResource, path, verb string, pathParams []oasParameter, op *oasOperation) {
	apiId := im.api.Id
	where := fmt.Sprintf("'%s %s'", verb, path)
	m := APIGWMethod{HttpMethod: verb, ResourceId: res.Id, RestApiId: apiId, OperationName: op.OperationId}
	im.apigwImportSecurity(&m, op, where)
	for _, p := range append(slices.Clone(pathParams), op.Parameters...) {
		p = im.doc.parameter(p)
		if p.In == "body" {
			if name := im.apigwImportModelRef(p.Schema, where); name != "" {
				for _, ct := range apigwContentTypes(op.Consumes, im.doc.Consumes) {
					if m.RequestModels == nil {
						m.RequestModels = map[string]string{}
					}
					m.RequestModels[ct] = name
				}
			}
			continue
		}
		location, ok := apigwRequestParameterLocations[p.In]
		if !ok {
			continue
		}
		if m.RequestParameters == nil {
			m.RequestParameters = map[string]bool{}
		}
		m.RequestParameters["method.request."+location+"."+p.Name] = p.Required || p.In == "path"
	}
	if rb := op.RequestBody; rb != nil {
		if name, ok := strings.CutPrefix(rb.Ref, "#/components/requestBodies/"); ok {
			b := im.doc.Components.RequestBodies[name]
			rb = &b
		}
		for ct, media := range rb.Content {
			if name := im.apigwImportModelRef(media.Schema, where); name != "" {
				if m.RequestModels == nil {
					m.RequestModels = map[string]string{}
				}
				m.RequestModels[ct] = name
			}
		}
	}
	validator := im.doc.RequestValidator
	if op.RequestValidator != "" {
		validator = op.RequestValidator
	}
	if validator != "" {
		id, ok := im.validators[validator]
		if !ok {
			im.fail("Unable to put method '%s' on resource at path '%s': Invalid Request Validator name specified: %s", verb, path, validator)
			return
		}
		m.RequestValidatorId = id
	}
	if msg := apigwCheckMethod(&m); msg != "" {
		im.fail("Unable to put method '%s' on resource at path '%s': %s", verb, path, msg)
		return
	}
	key := apigwMethodKey(apiId, res.Id, verb)
	apigwDropMethod(apiId, res.Id, verb)
	apigwMethods.Put(key, m)
	for _, status := range slices.Sorted(maps.Keys(op.Responses)) {
		if len(status) != 3 || strings.Trim(status, "0123456789") != "" {
			im.warn("Ignoring response '%s' of %s: API Gateway method responses take a status code", status, where)
			continue
		}
		r := im.doc.response(op.Responses[status])
		mr := APIGWMethodResponse{StatusCode: status}
		for header := range r.Headers {
			if mr.ResponseParameters == nil {
				mr.ResponseParameters = map[string]bool{}
			}
			mr.ResponseParameters["method.response.header."+header] = false
		}
		models := map[string]string{}
		if name := im.apigwImportModelRef(r.Schema, where); name != "" {
			for _, ct := range apigwContentTypes(op.Produces, im.doc.Produces) {
				models[ct] = name
			}
		}
		for ct, media := range r.Content {
			if name := im.apigwImportModelRef(media.Schema, where); name != "" {
				models[ct] = name
			}
		}
		if len(models) > 0 {
			mr.ResponseModels = models
		}
		apigwMethodResponses.Put(apigwMethodResponseKey(apiId, res.Id, verb, status), mr)
	}
	if op.Integration == nil {
		return
	}
	oi := op.Integration
	in := APIGWIntegration{
		HttpMethod: verb, ResourceId: res.Id, RestApiId: apiId,
		Type:                  strings.ToUpper(oi.Type),
		Uri:                   oi.Uri,
		IntegrationHttpMethod: strings.ToUpper(oi.HttpMethod),
		Credentials:           oi.Credentials,
		ConnectionType:        strings.ToUpper(oi.ConnectionType),
		ConnectionId:          oi.ConnectionId,
		IntegrationTarget:     oi.IntegrationTarget,
		PassthroughBehavior:   strings.ToUpper(oi.PassthroughBehavior),
		ContentHandling:       strings.ToUpper(oi.ContentHandling),
		ResponseTransferMode:  strings.ToUpper(oi.ResponseTransferMode),
		CacheNamespace:        oi.CacheNamespace,
		CacheKeyParameters:    oi.CacheKeyParameters,
		TimeoutInMillis:       oi.TimeoutInMillis,
		RequestParameters:     oi.RequestParameters,
		RequestTemplates:      oi.RequestTemplates,
		TlsConfig:             oi.TlsConfig,
	}
	if msg := apigwCheckIntegration(&in); msg != "" {
		im.fail("Unable to put integration on '%s' for resource at path '%s': %s", verb, path, msg)
		return
	}
	apigwIntegrations.Put(key, in)
	for _, pattern := range slices.Sorted(maps.Keys(oi.Responses)) {
		ir := oi.Responses[pattern]
		if pattern == "default" {
			pattern = ""
		}
		if _, ok := apigwMethodResponses.Get(apigwMethodResponseKey(apiId, res.Id, verb, ir.StatusCode)); !ok {
			im.fail("Unable to put integration response on '%s' for resource at path '%s': Invalid mapping expression specified: Validation Result: warnings : [], errors : [No method response exists for method.]", verb, path)
			continue
		}
		apigwIntegrationResponses.Put(apigwMethodResponseKey(apiId, res.Id, verb, ir.StatusCode), APIGWIntegrationResponse{
			StatusCode: ir.StatusCode, SelectionPattern: pattern, ResponseParameters: ir.ResponseParameters,
			ResponseTemplates: ir.ResponseTemplates, ContentHandling: strings.ToUpper(ir.ContentHandling),
		})
	}
}

// apigwContentTypes returns the operation's media types, else the document's,
// else application/json.
func apigwContentTypes(op, doc []string) []string {
	if len(op) > 0 {
		return op
	}
	if len(doc) > 0 {
		return doc
	}
	return []string{"application/json"}
}

// apigwImportPaths builds the resource tree and methods the document's paths
// describe, under the base path the basepath parameter keeps.
func (im *apigwImport) apigwImportPaths(basepathMode string) {
	prefix := ""
	switch base := strings.Trim(im.doc.basePath(), "/"); basepathMode {
	case "prepend":
		prefix = base
	case "split":
		if _, rest, ok := strings.Cut(base, "/"); ok {
			prefix = rest
		}
	}
	for _, path := range slices.Sorted(maps.Keys(im.doc.Paths)) {
		item := im.doc.Paths[path]
		full := "/" + strings.Trim(strings.Trim(prefix, "/")+"/"+strings.Trim(path, "/"), "/")
		res := im.apigwImportResource(full)
		var pathParams []oasParameter
		if raw, ok := item["parameters"]; ok {
			if err := json.Unmarshal(raw, &pathParams); err != nil {
				im.fail("Unable to read the parameters of path '%s': %v", path, err)
				continue
			}
		}
		for _, field := range slices.Sorted(maps.Keys(item)) {
			verb, ok := apigwOpenAPIVerbs[field]
			if !ok {
				continue
			}
			var op oasOperation
			if err := json.Unmarshal(item[field], &op); err != nil {
				im.fail("Unable to read operation '%s %s': %v", verb, full, err)
				continue
			}
			im.apigwImportOperation(res, full, verb, pathParams, &op)
		}
	}
}

// apigwPerApiStores lists, for each store keyed under a REST API's ID, how to
// drop and how to snapshot the API's entries.
type apigwPerApiStore struct {
	drop     func(apiId string)
	snapshot func(apiId string) (restore func())
}

func apigwStoreOf[T any](store *sim.Store[T]) apigwPerApiStore {
	return apigwPerApiStore{
		drop: func(apiId string) { apigwDropKeyed(*store, apiId) },
		snapshot: func(apiId string) func() {
			saved := (*store).ListPrefix(apiId + "/")
			return func() {
				apigwDropKeyed(*store, apiId)
				for _, k := range saved {
					(*store).Put(k.ID, k.Item)
				}
			}
		},
	}
}

// apigwDefinitionStores hold what an OpenAPI definition describes; PutRestApi
// in overwrite mode replaces them, and stages and deployments survive it.
func apigwDefinitionStores() []apigwPerApiStore {
	return []apigwPerApiStore{
		apigwStoreOf(&apigwResources), apigwStoreOf(&apigwMethods), apigwStoreOf(&apigwIntegrations),
		apigwStoreOf(&apigwMethodResponses), apigwStoreOf(&apigwIntegrationResponses), apigwStoreOf(&apigwModels),
		apigwStoreOf(&apigwRequestValidators), apigwStoreOf(&apigwAuthorizers), apigwStoreOf(&apigwGatewayResponses),
	}
}

func apigwAllApiStores() []apigwPerApiStore {
	return append(apigwDefinitionStores(), apigwStoreOf(&apigwDocParts), apigwStoreOf(&apigwDocVersions),
		apigwStoreOf(&apigwDeployments), apigwStoreOf(&apigwDeployedApis), apigwStoreOf(&apigwStages))
}

// apigwRunImport applies the document to the API and answers the result: the
// API with its warnings, or BadRequestException listing what failed, with
// every store as it was before.
func apigwRunImport(w http.ResponseWriter, r *http.Request, api APIGWRestApi, body []byte, overwrite bool, status int) {
	doc, err := apigwParseOpenAPI(apigwResolveAWSVariables(body))
	if err != nil {
		AWSError(w, "BadRequestException", "Invalid OpenAPI input: "+err.Error(), http.StatusBadRequest)
		return
	}
	q := r.URL.Query()
	basepath := q.Get("basepath")
	if basepath == "" {
		basepath = "ignore"
	}
	if !slices.Contains([]string{"ignore", "prepend", "split"}, basepath) {
		AWSError(w, "BadRequestException", "Invalid basepath parameter specified: "+basepath, http.StatusBadRequest)
		return
	}
	var restores []func()
	for _, s := range append(apigwDefinitionStores(), apigwStoreOf(&apigwDocParts)) {
		restores = append(restores, s.snapshot(api.Id))
	}
	if overwrite {
		root, _ := apigwResources.Get(api.Id + "/" + api.RootResourceId)
		for _, s := range apigwDefinitionStores() {
			s.drop(api.Id)
		}
		apigwResources.Put(api.Id+"/"+root.Id, root)
	}
	im := &apigwImport{api: &api, doc: doc, authorizers: map[string]string{}, validators: map[string]string{}}
	im.apigwImportSettings()
	if len(im.errors) == 0 {
		im.apigwImportComponents()
		im.apigwImportPaths(basepath)
	}
	if doc.Documentation != nil && q.Get("ignore") != "documentation" {
		_, errs := apigwImportDocParts(api.Id, doc.Documentation, overwrite)
		im.errors = append(im.errors, errs...)
	}
	failOnWarnings := strings.EqualFold(q.Get("failonwarnings"), "true")
	if len(im.errors) > 0 || (failOnWarnings && len(im.warnings) > 0) {
		for _, restore := range restores {
			restore()
		}
		msg := "Errors found during import:\n\t" + strings.Join(im.errors, "\n\t")
		if len(im.errors) == 0 {
			msg = "Warnings found during import:\n\t" + strings.Join(im.warnings, "\n\t")
		}
		AWSError(w, "BadRequestException", msg, http.StatusBadRequest)
		return
	}
	sort.Strings(im.warnings)
	api.Warnings = im.warnings
	apigwRestApis.Put(api.Id, api)
	sim.WriteJSON(w, status, apigwRestApiOut(api))
}

func handleAPIGWImportRestApi(w http.ResponseWriter, r *http.Request) {
	body := apigwReadRawBody(r)
	api := APIGWRestApi{Id: apigwRandomLower(10), CreatedDate: time.Now().Unix(), ApiStatus: apigwStatusAvailable}
	api.EndpointConfiguration = &APIGWEndpointConfiguration{}
	if t := r.URL.Query().Get("endpointConfigurationTypes"); t != "" {
		api.EndpointConfiguration.Types = []string{t}
	}
	apigwDefaultRestApi(&api)
	root := APIGWResource{Id: apigwRandomLower(10), RestApiId: api.Id, Path: "/"}
	api.RootResourceId = root.Id
	apigwResources.Put(api.Id+"/"+root.Id, root)
	rec := &apigwStatusRecorder{ResponseWriter: w}
	apigwRunImport(rec, r, api, body, false, http.StatusCreated)
	if rec.status != http.StatusCreated {
		apigwResources.Delete(api.Id + "/" + root.Id)
	}
}

type apigwStatusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *apigwStatusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func handleAPIGWPutRestApi(w http.ResponseWriter, r *http.Request) {
	id := sim.PathParam(r, "restApiId")
	api, ok := apigwRestApis.Get(id)
	if !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid Rest API identifier specified")
		return
	}
	mode := r.URL.Query().Get("mode")
	if mode == "" {
		mode = "merge"
	}
	if mode != "merge" && mode != "overwrite" {
		AWSError(w, "BadRequestException", "Invalid mode specified: "+mode, http.StatusBadRequest)
		return
	}
	apigwDefaultRestApi(&api)
	apigwRunImport(w, r, api, apigwReadRawBody(r), mode == "overwrite", http.StatusOK)
}
