package main

import (
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/e6qu/sockerless-cloud/sim"
)

var (
	apigwAuthorizationTypes    = []string{"NONE", "AWS_IAM", "CUSTOM", "COGNITO_USER_POOLS"}
	apigwAuthorizerTypes       = []string{"TOKEN", "REQUEST", "COGNITO_USER_POOLS"}
	apigwIntegrationTypes      = []string{"HTTP", "AWS", "MOCK", "HTTP_PROXY", "AWS_PROXY"}
	apigwConnectionTypes       = []string{"INTERNET", "VPC_LINK"}
	apigwPassthroughBehaviors  = []string{"WHEN_NO_MATCH", "WHEN_NO_TEMPLATES", "NEVER"}
	apigwContentHandlings      = []string{"CONVERT_TO_BINARY", "CONVERT_TO_TEXT"}
	apigwResponseTransferModes = []string{"BUFFERED", "STREAM"}
)

const (
	apigwIntegrationTimeoutMin = 50
	// Regional and private APIs may raise the integration timeout past the
	// 29-second default; edge-optimized APIs may not.
	apigwIntegrationTimeoutDefault = 29000
)

// apigwCheckMethod fills a method's defaults and returns why API Gateway
// refuses it, or "".
func apigwCheckMethod(m *APIGWMethod) string {
	if !slices.Contains(apigwAuthorizationTypes, m.AuthorizationType) {
		return fmt.Sprintf("Invalid authorization type specified: %s. Valid values are NONE, AWS_IAM, CUSTOM, COGNITO_USER_POOLS", m.AuthorizationType)
	}
	switch m.AuthorizationType {
	case "CUSTOM", "COGNITO_USER_POOLS":
		if m.AuthorizerId == "" {
			return "Invalid authorizer ID specified. Setting the authorization type to " + m.AuthorizationType + " requires a valid authorizer."
		}
		a, ok := apigwAuthorizers.Get(m.RestApiId + "/" + m.AuthorizerId)
		if !ok {
			return "Invalid authorizer ID specified"
		}
		if (a.Type == "COGNITO_USER_POOLS") != (m.AuthorizationType == "COGNITO_USER_POOLS") {
			return fmt.Sprintf("Unable to set authorization type %s with authorizer of type %s", m.AuthorizationType, a.Type)
		}
	default:
		m.AuthorizerId = ""
	}
	if len(m.AuthorizationScopes) > 0 && m.AuthorizationType != "COGNITO_USER_POOLS" {
		return "Authorization scopes are only supported for COGNITO_USER_POOLS authorization"
	}
	if m.RequestValidatorId != "" {
		if _, ok := apigwRequestValidators.Get(m.RestApiId + "/" + m.RequestValidatorId); !ok {
			return "Invalid Request Validator identifier specified"
		}
	}
	return apigwCheckModelRefs(m.RestApiId, m.RequestModels)
}

// apigwCheckModelRefs refuses a request or response model map that names a
// model the API does not define.
func apigwCheckModelRefs(apiId string, models map[string]string) string {
	for _, ct := range slices.Sorted(maps.Keys(models)) {
		if _, ok := apigwModels.Get(apiId + "/" + models[ct]); !ok {
			return "Invalid model identifier specified: " + models[ct]
		}
	}
	return ""
}

// apigwCheckIntegration fills an integration's documented defaults and
// returns why API Gateway refuses it, or "".
func apigwCheckIntegration(in *APIGWIntegration) string {
	if !slices.Contains(apigwIntegrationTypes, in.Type) {
		return fmt.Sprintf("Invalid integration type specified: %s", in.Type)
	}
	if in.ConnectionType == "" {
		in.ConnectionType = "INTERNET"
	}
	if !slices.Contains(apigwConnectionTypes, in.ConnectionType) {
		return fmt.Sprintf("Invalid connection type specified: %s", in.ConnectionType)
	}
	if in.ConnectionType == "VPC_LINK" {
		if in.ConnectionId == "" && in.IntegrationTarget == "" {
			return "ConnectionId is required for connectionType VPC_LINK"
		}
	} else {
		in.ConnectionId = ""
	}
	switch in.Type {
	case "HTTP", "HTTP_PROXY":
		if in.IntegrationHttpMethod == "" {
			return "Enumeration value for HttpMethod must be non-empty"
		}
		if in.ConnectionType == "INTERNET" && !strings.HasPrefix(in.Uri, "http://") && !strings.HasPrefix(in.Uri, "https://") {
			return "Invalid HTTP endpoint specified for URI"
		}
	case "AWS", "AWS_PROXY":
		if in.IntegrationHttpMethod == "" {
			return "Enumeration value for HttpMethod must be non-empty"
		}
		if !strings.HasPrefix(in.Uri, "arn:") {
			return "AWS ARN for integration must contain path or action"
		}
	}
	if in.PassthroughBehavior == "" {
		in.PassthroughBehavior = "WHEN_NO_MATCH"
	}
	if !slices.Contains(apigwPassthroughBehaviors, in.PassthroughBehavior) {
		return fmt.Sprintf("Invalid passthrough behavior specified: %s", in.PassthroughBehavior)
	}
	if in.ContentHandling != "" && !slices.Contains(apigwContentHandlings, in.ContentHandling) {
		return fmt.Sprintf("Invalid content handling specified: %s", in.ContentHandling)
	}
	if in.ResponseTransferMode != "" && !slices.Contains(apigwResponseTransferModes, in.ResponseTransferMode) {
		return fmt.Sprintf("Invalid response transfer mode specified: %s", in.ResponseTransferMode)
	}
	if in.TimeoutInMillis == 0 {
		in.TimeoutInMillis = apigwIntegrationTimeoutDefault
	}
	edge := true
	if api, ok := apigwRestApis.Get(in.RestApiId); ok && api.EndpointConfiguration != nil && api.EndpointConfiguration.Types[0] != "EDGE" {
		edge = false
	}
	if in.TimeoutInMillis < apigwIntegrationTimeoutMin || (edge && in.TimeoutInMillis > apigwIntegrationTimeoutDefault) {
		return fmt.Sprintf("Timeout should be between %d ms and %d ms", apigwIntegrationTimeoutMin, apigwIntegrationTimeoutDefault)
	}
	if in.CacheNamespace == "" {
		in.CacheNamespace = in.ResourceId
	}
	if in.CacheKeyParameters == nil {
		in.CacheKeyParameters = []string{}
	}
	m, _ := apigwMethods.Get(apigwMethodKey(in.RestApiId, in.ResourceId, in.HttpMethod))
	for _, p := range in.CacheKeyParameters {
		if _, ok := m.RequestParameters[p]; !ok {
			return fmt.Sprintf("Invalid cache key parameter specified: %s", p)
		}
	}
	return ""
}

func apigwStatusResponses[T any](store sim.Store[T], methodKey string) map[string]T {
	out := map[string]T{}
	for _, k := range store.ListPrefix(methodKey + "/") {
		out[strings.TrimPrefix(k.ID, methodKey+"/")] = k.Item
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// apigwIntegrationView returns the integration as GetIntegration answers it,
// with its integration responses.
func apigwIntegrationView(in APIGWIntegration) APIGWIntegration {
	in.IntegrationResponses = apigwStatusResponses(apigwIntegrationResponses, apigwMethodKey(in.RestApiId, in.ResourceId, in.HttpMethod))
	return in
}

// apigwMethodView returns the method as GetMethod answers it, with its method
// responses and its integration.
func apigwMethodView(m APIGWMethod) APIGWMethod {
	key := apigwMethodKey(m.RestApiId, m.ResourceId, m.HttpMethod)
	m.MethodResponses = apigwStatusResponses(apigwMethodResponses, key)
	m.MethodIntegration = nil
	if in, ok := apigwIntegrations.Get(key); ok {
		view := apigwIntegrationView(in)
		m.MethodIntegration = &view
	}
	return m
}

// apigwResourceView fills resourceMethods: the method names alone, or each
// whole method under embed=methods.
func apigwResourceView(res APIGWResource, embed bool) APIGWResource {
	res.ResourceMethods = nil
	for _, k := range apigwMethods.ListPrefix(res.RestApiId + "/" + res.Id + "/") {
		if res.ResourceMethods == nil {
			res.ResourceMethods = map[string]any{}
		}
		if embed {
			res.ResourceMethods[k.Item.HttpMethod] = apigwMethodView(k.Item)
		} else {
			res.ResourceMethods[k.Item.HttpMethod] = struct{}{}
		}
	}
	return res
}

func apigwEmbedsMethods(r *http.Request) bool {
	for _, v := range r.URL.Query()["embed"] {
		if slices.Contains(strings.Split(v, ","), "methods") {
			return true
		}
	}
	return false
}

func handleAPIGWListResources(w http.ResponseWriter, r *http.Request) {
	apiId := sim.PathParam(r, "restApiId")
	if _, ok := apigwRestApis.Get(apiId); !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid Rest API identifier specified")
		return
	}
	embed := apigwEmbedsMethods(r)
	out := []APIGWResource{}
	for _, k := range apigwResources.ListPrefix(apiId + "/") {
		out = append(out, apigwResourceView(k.Item, embed))
	}
	apigwWritePage(w, r, out, func(res APIGWResource) string { return res.Path })
}

func handleAPIGWGetResource(w http.ResponseWriter, r *http.Request) {
	res, ok := apigwResources.Get(sim.PathParam(r, "restApiId") + "/" + sim.PathParam(r, "resourceId"))
	if !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid Resource identifier specified")
		return
	}
	sim.WriteJSON(w, http.StatusOK, apigwResourceView(res, apigwEmbedsMethods(r)))
}

// apigwDropMethod removes a method with its integration and both kinds of
// response.
func apigwDropMethod(apiId, resourceId, httpMethod string) {
	key := apigwMethodKey(apiId, resourceId, httpMethod)
	apigwMethods.Delete(key)
	apigwDropIntegration(key)
	for _, k := range apigwMethodResponses.ListPrefix(key + "/") {
		apigwMethodResponses.Delete(k.ID)
	}
}

func apigwDropIntegration(methodKey string) {
	apigwIntegrations.Delete(methodKey)
	for _, k := range apigwIntegrationResponses.ListPrefix(methodKey + "/") {
		apigwIntegrationResponses.Delete(k.ID)
	}
}

// apigwDropResource removes a resource, every resource beneath it and all of
// their methods.
func apigwDropResource(apiId, resourceId string) {
	for _, k := range apigwResources.ListPrefix(apiId + "/") {
		if k.Item.ParentId == resourceId {
			apigwDropResource(apiId, k.Item.Id)
		}
	}
	for _, k := range apigwMethods.ListPrefix(apiId + "/" + resourceId + "/") {
		apigwDropMethod(apiId, resourceId, k.Item.HttpMethod)
	}
	apigwResources.Delete(apiId + "/" + resourceId)
}

func handleAPIGWDeleteResource(w http.ResponseWriter, r *http.Request) {
	apiId := sim.PathParam(r, "restApiId")
	resourceId := sim.PathParam(r, "resourceId")
	api, ok := apigwRestApis.Get(apiId)
	if _, found := apigwResources.Get(apiId + "/" + resourceId); !ok || !found {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid Resource identifier specified")
		return
	}
	if resourceId == api.RootResourceId {
		AWSError(w, "BadRequestException", "Cannot delete the root resource of an API", http.StatusBadRequest)
		return
	}
	apigwDropResource(apiId, resourceId)
	w.WriteHeader(http.StatusAccepted)
}

func handleAPIGWPutMethod(w http.ResponseWriter, r *http.Request) {
	apiId := sim.PathParam(r, "restApiId")
	resourceId := sim.PathParam(r, "resourceId")
	httpMethod := sim.PathParam(r, "httpMethod")
	var m APIGWMethod
	if err := sim.ReadJSON(r, &m); err != nil {
		AWSError(w, "BadRequestException", err.Error(), http.StatusBadRequest)
		return
	}
	if _, ok := apigwResources.Get(apiId + "/" + resourceId); !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid Resource identifier specified")
		return
	}
	key := apigwMethodKey(apiId, resourceId, httpMethod)
	if _, exists := apigwMethods.Get(key); exists {
		AWSError(w, "ConflictException", "Method already exists for this resource", http.StatusConflict)
		return
	}
	m.HttpMethod, m.ResourceId, m.RestApiId = httpMethod, resourceId, apiId
	m.MethodResponses, m.MethodIntegration = nil, nil
	if msg := apigwCheckMethod(&m); msg != "" {
		AWSError(w, "BadRequestException", msg, http.StatusBadRequest)
		return
	}
	apigwMethods.Put(key, m)
	sim.WriteJSON(w, http.StatusCreated, m)
}

func handleAPIGWGetMethod(w http.ResponseWriter, r *http.Request) {
	m, ok := apigwMethods.Get(apigwMethodKey(sim.PathParam(r, "restApiId"), sim.PathParam(r, "resourceId"), sim.PathParam(r, "httpMethod")))
	if !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid Method identifier specified")
		return
	}
	sim.WriteJSON(w, http.StatusOK, apigwMethodView(m))
}

func handleAPIGWDeleteMethod(w http.ResponseWriter, r *http.Request) {
	apiId := sim.PathParam(r, "restApiId")
	resourceId := sim.PathParam(r, "resourceId")
	httpMethod := sim.PathParam(r, "httpMethod")
	if _, ok := apigwMethods.Get(apigwMethodKey(apiId, resourceId, httpMethod)); !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid Method identifier specified")
		return
	}
	apigwDropMethod(apiId, resourceId, httpMethod)
	w.WriteHeader(http.StatusNoContent)
}

func handleAPIGWPutIntegration(w http.ResponseWriter, r *http.Request) {
	apiId := sim.PathParam(r, "restApiId")
	resourceId := sim.PathParam(r, "resourceId")
	httpMethod := sim.PathParam(r, "httpMethod")
	var in APIGWIntegration
	if err := sim.ReadJSON(r, &in); err != nil {
		AWSError(w, "BadRequestException", err.Error(), http.StatusBadRequest)
		return
	}
	key := apigwMethodKey(apiId, resourceId, httpMethod)
	if _, ok := apigwMethods.Get(key); !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid Method identifier specified")
		return
	}
	in.HttpMethod, in.ResourceId, in.RestApiId = httpMethod, resourceId, apiId
	in.IntegrationResponses = nil
	if msg := apigwCheckIntegration(&in); msg != "" {
		AWSError(w, "BadRequestException", msg, http.StatusBadRequest)
		return
	}
	// PutIntegration replaces the integration and drops its integration
	// responses with it.
	apigwDropIntegration(key)
	apigwIntegrations.Put(key, in)
	sim.WriteJSON(w, http.StatusCreated, in)
}

func handleAPIGWGetIntegration(w http.ResponseWriter, r *http.Request) {
	in, ok := apigwIntegrations.Get(apigwMethodKey(sim.PathParam(r, "restApiId"), sim.PathParam(r, "resourceId"), sim.PathParam(r, "httpMethod")))
	if !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid Integration identifier specified")
		return
	}
	sim.WriteJSON(w, http.StatusOK, apigwIntegrationView(in))
}

func handleAPIGWDeleteIntegration(w http.ResponseWriter, r *http.Request) {
	key := apigwMethodKey(sim.PathParam(r, "restApiId"), sim.PathParam(r, "resourceId"), sim.PathParam(r, "httpMethod"))
	if _, ok := apigwIntegrations.Get(key); !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid Integration identifier specified")
		return
	}
	apigwDropIntegration(key)
	w.WriteHeader(http.StatusNoContent)
}

func apigwUnsupportedPatch(op apigwPatchOp) string {
	return fmt.Sprintf("Invalid patch path '%s' specified for op '%s'", op.Path, op.Op)
}

// apigwPatchMapEntry applies an add, replace or remove of one entry of a map
// member addressed as /<member>/<key>.
func apigwPatchMapEntry[V any](m *map[string]V, key string, op apigwPatchOp, parse func(string) (V, error)) string {
	if key == "" {
		return apigwUnsupportedPatch(op)
	}
	switch op.Op {
	case "add", "replace":
		v, err := parse(op.Value)
		if err != nil {
			return fmt.Sprintf("Invalid value '%s' for %s", op.Value, op.Path)
		}
		if *m == nil {
			*m = map[string]V{}
		}
		(*m)[key] = v
	case "remove":
		delete(*m, key)
		if len(*m) == 0 {
			*m = nil
		}
	default:
		return apigwUnsupportedPatch(op)
	}
	return ""
}

func apigwParseString(s string) (string, error) { return s, nil }

// apigwPatchListEntry adds or removes one value of a list member, named by the
// path's last segment or by the operation's value.
func apigwPatchListEntry(list *[]string, item string, op apigwPatchOp) string {
	if item == "" {
		item = op.Value
	}
	switch op.Op {
	case "add":
		if !slices.Contains(*list, item) {
			*list = append(*list, item)
		}
	case "remove":
		*list = slices.DeleteFunc(*list, func(v string) bool { return v == item })
	default:
		return apigwUnsupportedPatch(op)
	}
	return ""
}

// apigwPatchMember splits a patch path into its member and the decoded
// remainder: "/requestParameters/method.request.path.id" gives
// "requestParameters" and "method.request.path.id".
func apigwPatchMember(path string) (member, rest string) {
	member, rest, _ = strings.Cut(strings.TrimPrefix(path, "/"), "/")
	return member, apigwPatchSegment(rest)
}

// apigwPatchScalar replaces one string member, refusing any other op.
func apigwPatchScalar(field *string, op apigwPatchOp) string {
	if op.Op != "replace" {
		return apigwUnsupportedPatch(op)
	}
	*field = op.Value
	return ""
}

func apigwPatchMethod(m *APIGWMethod, op apigwPatchOp) string {
	member, rest := apigwPatchMember(op.Path)
	switch member {
	case "authorizationScopes":
		return apigwPatchListEntry(&m.AuthorizationScopes, rest, op)
	case "requestParameters":
		return apigwPatchMapEntry(&m.RequestParameters, rest, op, strconv.ParseBool)
	case "requestModels":
		return apigwPatchMapEntry(&m.RequestModels, rest, op, apigwParseString)
	case "apiKeyRequired":
		v, err := strconv.ParseBool(op.Value)
		if op.Op != "replace" || err != nil {
			return apigwUnsupportedPatch(op)
		}
		m.ApiKeyRequired = v
		return ""
	}
	field, ok := map[string]*string{
		"authorizationType":  &m.AuthorizationType,
		"authorizerId":       &m.AuthorizerId,
		"operationName":      &m.OperationName,
		"requestValidatorId": &m.RequestValidatorId,
	}[member]
	if !ok || rest != "" {
		return apigwUnsupportedPatch(op)
	}
	return apigwPatchScalar(field, op)
}

func apigwPatchIntegration(in *APIGWIntegration, op apigwPatchOp) string {
	member, rest := apigwPatchMember(op.Path)
	switch member {
	case "cacheKeyParameters":
		if op.Op == "replace" {
			in.CacheKeyParameters = strings.Split(op.Value, ",")
			return ""
		}
		return apigwPatchListEntry(&in.CacheKeyParameters, rest, op)
	case "requestParameters":
		return apigwPatchMapEntry(&in.RequestParameters, rest, op, apigwParseString)
	case "requestTemplates":
		return apigwPatchMapEntry(&in.RequestTemplates, rest, op, apigwParseString)
	case "timeoutInMillis":
		n, err := strconv.Atoi(op.Value)
		if op.Op != "replace" || err != nil {
			return apigwUnsupportedPatch(op)
		}
		in.TimeoutInMillis = n
		return ""
	case "tlsConfig":
		v, err := strconv.ParseBool(op.Value)
		if rest != "insecureSkipVerification" || op.Op != "replace" || err != nil {
			return apigwUnsupportedPatch(op)
		}
		in.TlsConfig = &APIGWTlsConfig{InsecureSkipVerification: v}
		return ""
	case "httpMethod", "uri":
		if in.Type == "MOCK" {
			return apigwUnsupportedPatch(op)
		}
	}
	field, ok := map[string]*string{
		"cacheNamespace":       &in.CacheNamespace,
		"connectionId":         &in.ConnectionId,
		"connectionType":       &in.ConnectionType,
		"contentHandling":      &in.ContentHandling,
		"httpMethod":           &in.IntegrationHttpMethod,
		"integrationTarget":    &in.IntegrationTarget,
		"passthroughBehavior":  &in.PassthroughBehavior,
		"responseTransferMode": &in.ResponseTransferMode,
		"uri":                  &in.Uri,
	}[member]
	if !ok || rest != "" {
		return apigwUnsupportedPatch(op)
	}
	return apigwPatchScalar(field, op)
}

func apigwPatchMethodResponse(mr *APIGWMethodResponse, op apigwPatchOp) string {
	switch member, rest := apigwPatchMember(op.Path); member {
	case "responseModels":
		return apigwPatchMapEntry(&mr.ResponseModels, rest, op, apigwParseString)
	case "responseParameters":
		return apigwPatchMapEntry(&mr.ResponseParameters, rest, op, strconv.ParseBool)
	}
	return apigwUnsupportedPatch(op)
}

func apigwPatchIntegrationResponse(ir *APIGWIntegrationResponse, op apigwPatchOp) string {
	member, rest := apigwPatchMember(op.Path)
	switch member {
	case "responseParameters":
		return apigwPatchMapEntry(&ir.ResponseParameters, rest, op, apigwParseString)
	case "responseTemplates":
		return apigwPatchMapEntry(&ir.ResponseTemplates, rest, op, apigwParseString)
	case "contentHandling":
		if rest == "" && (op.Value == "" || slices.Contains(apigwContentHandlings, op.Value)) {
			return apigwPatchScalar(&ir.ContentHandling, op)
		}
	case "selectionPattern":
		if rest == "" {
			return apigwPatchScalar(&ir.SelectionPattern, op)
		}
	}
	return apigwUnsupportedPatch(op)
}

func apigwPatchAuthorizer(a *APIGWAuthorizer, op apigwPatchOp) string {
	member, rest := apigwPatchMember(op.Path)
	switch member {
	case "providerARNs":
		if op.Op == "replace" {
			return apigwUnsupportedPatch(op)
		}
		return apigwPatchListEntry(&a.ProviderARNs, rest, op)
	case "identitySource":
		if op.Op == "remove" {
			a.IdentitySource = ""
			return ""
		}
		if op.Op != "add" && op.Op != "replace" {
			return apigwUnsupportedPatch(op)
		}
		a.IdentitySource = op.Value
		return ""
	case "authorizerResultTtlInSeconds":
		n, err := strconv.Atoi(op.Value)
		if op.Op != "replace" || err != nil {
			return apigwUnsupportedPatch(op)
		}
		a.AuthorizerResultTtlInSeconds = &n
		return ""
	}
	field, ok := map[string]*string{
		"authorizerUri":                &a.AuthorizerUri,
		"authorizerCredentials":        &a.AuthorizerCredentials,
		"authType":                     &a.AuthType,
		"identityValidationExpression": &a.IdentityValidationExpression,
		"name":                         &a.Name,
		"type":                         &a.Type,
	}[member]
	if !ok || rest != "" {
		return apigwUnsupportedPatch(op)
	}
	return apigwPatchScalar(field, op)
}

// apigwCheckAuthorizer returns why API Gateway refuses the authorizer, or "".
func apigwCheckAuthorizer(a *APIGWAuthorizer) string {
	if !slices.Contains(apigwAuthorizerTypes, a.Type) {
		return fmt.Sprintf("Invalid authorizer type specified: %s", a.Type)
	}
	if a.Name == "" {
		return "Authorizer name must be non-empty"
	}
	if a.Type == "COGNITO_USER_POOLS" {
		if len(a.ProviderARNs) == 0 {
			return "ProviderARNs need to be specified for COGNITO_USER_POOLS authorizer"
		}
	} else if a.AuthorizerUri == "" {
		return "Authorizer URI must be specified for " + a.Type + " authorizer"
	}
	if a.Type == "TOKEN" && a.IdentitySource == "" {
		return "Identity source must be specified for TOKEN authorizer"
	}
	if ttl := a.AuthorizerResultTtlInSeconds; ttl != nil && (*ttl < 0 || *ttl > 3600) {
		return "Authorizer result TTL must be between 0 and 3600 seconds"
	}
	return ""
}

// apigwPatchHandler loads one stored item, applies the request's patch
// operations to it, checks the result and stores it.
func apigwPatchHandler[T any](store sim.Store[T], key func(*http.Request) string, missing string, status int,
	patch func(*T, apigwPatchOp) string, check func(*T) string, view func(T) any) http.HandlerFunc {
	return apigwPatchRefusingHandler(store, key, missing, status, func(item *T, op apigwPatchOp) *apigwRefusal {
		if msg := patch(item, op); msg != "" {
			return &apigwRefusal{Code: "BadRequestException", Status: http.StatusBadRequest, Message: msg}
		}
		return nil
	}, check, view)
}

// apigwRefusal is a patch operation's refusal when it is not a
// BadRequestException.
type apigwRefusal struct {
	Code    string
	Status  int
	Message string
}

func apigwPatchRefusingHandler[T any](store sim.Store[T], key func(*http.Request) string, missing string, status int,
	patch func(*T, apigwPatchOp) *apigwRefusal, check func(*T) string, view func(T) any) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		k := key(r)
		item, ok := store.Get(k)
		if !ok {
			AWSError(w, "NotFoundException", missing, http.StatusNotFound)
			return
		}
		ops, ok := apigwReadPatches(w, r)
		if !ok {
			return
		}
		for _, op := range ops {
			if refusal := patch(&item, op); refusal != nil {
				AWSError(w, refusal.Code, refusal.Message, refusal.Status)
				return
			}
		}
		if msg := check(&item); msg != "" {
			AWSError(w, "BadRequestException", msg, http.StatusBadRequest)
			return
		}
		store.Put(k, item)
		sim.WriteJSON(w, status, view(item))
	}
}

func apigwRequestMethodKey(r *http.Request) string {
	return apigwMethodKey(sim.PathParam(r, "restApiId"), sim.PathParam(r, "resourceId"), sim.PathParam(r, "httpMethod"))
}

func apigwNoCheck[T any](*T) string { return "" }

func handleAPIGWUpdateMethod(w http.ResponseWriter, r *http.Request) {
	apigwPatchHandler(apigwMethods, apigwRequestMethodKey, "Invalid Method identifier specified", http.StatusOK,
		apigwPatchMethod, apigwCheckMethod, func(m APIGWMethod) any { return apigwMethodView(m) })(w, r)
}

func handleAPIGWUpdateIntegration(w http.ResponseWriter, r *http.Request) {
	apigwPatchHandler(apigwIntegrations, apigwRequestMethodKey, "Invalid Integration identifier specified", http.StatusOK,
		apigwPatchIntegration, apigwCheckIntegration, func(in APIGWIntegration) any { return apigwIntegrationView(in) })(w, r)
}

func handleAPIGWUpdateMethodResponse(w http.ResponseWriter, r *http.Request) {
	check := func(mr *APIGWMethodResponse) string {
		return apigwCheckModelRefs(sim.PathParam(r, "restApiId"), mr.ResponseModels)
	}
	apigwPatchHandler(apigwMethodResponses, apigwStatusResponseKey, "Invalid Response status code specified", http.StatusCreated,
		apigwPatchMethodResponse, check, func(mr APIGWMethodResponse) any { return mr })(w, r)
}

func handleAPIGWUpdateIntegrationResponse(w http.ResponseWriter, r *http.Request) {
	apigwPatchHandler(apigwIntegrationResponses, apigwStatusResponseKey, "Invalid Response status code specified", http.StatusOK,
		apigwPatchIntegrationResponse, apigwNoCheck[APIGWIntegrationResponse], func(ir APIGWIntegrationResponse) any { return ir })(w, r)
}

func handleAPIGWUpdateAuthorizer(w http.ResponseWriter, r *http.Request) {
	key := func(r *http.Request) string {
		return sim.PathParam(r, "restApiId") + "/" + sim.PathParam(r, "authorizerId")
	}
	apigwPatchHandler(apigwAuthorizers, key, "Invalid Authorizer identifier specified", http.StatusOK,
		apigwPatchAuthorizer, apigwCheckAuthorizer, func(a APIGWAuthorizer) any { return a })(w, r)
}
