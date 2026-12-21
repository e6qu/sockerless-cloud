package main

import (
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/e6qu/sockerless-cloud/sim"
)

// The resources an HTTP API is built from — the API, its routes,
// integrations, stages and deployments — and the deployment snapshot the
// execute-api data plane serves a stage from.

func apigwv2StoreKey(apiId, resource string) string { return apiId + "/" + resource }

func apigwv2BadRequest(w http.ResponseWriter, format string, args ...any) {
	AWSErrorf(w, "BadRequestException", http.StatusBadRequest, format, args...)
}

func apigwv2APINotFound(w http.ResponseWriter, apiID string) {
	AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid API identifier specified %s", apiID)
}

// apigwv2HTTPRouteSelection is the only route selection expression an HTTP
// API takes. The API Reference spells it with braces, and the Terraform
// provider sends it without, as its default; a selection expression reads the
// same either way.
const apigwv2HTTPRouteSelection = "$request.method $request.path"

func apigwv2IsHTTPRouteSelection(expression string) bool {
	return expression == apigwv2HTTPRouteSelection || expression == "${request.method} ${request.path}"
}

// apigwv2DeployedApi is what a deployment froze: the API's own settings and
// the routes, integrations and authorizers a stage serves until it moves to
// another deployment.
type apigwv2DeployedApi struct {
	Api          APIGWv2Api                    `json:"api"`
	Routes       []APIGWv2Route                `json:"routes"`
	Integrations map[string]APIGWv2Integration `json:"integrations"`
	Authorizers  map[string]APIGWv2Authorizer  `json:"authorizers"`
	// A WebSocket API's route and integration responses, keyed by route and
	// integration ID.
	RouteResponses       map[string][]APIGWv2RouteResponse       `json:"routeResponses,omitempty"`
	IntegrationResponses map[string][]APIGWv2IntegrationResponse `json:"integrationResponses,omitempty"`
	Models               []APIGWv2Model                          `json:"models,omitempty"`
}

func apigwv2Snapshot(api APIGWv2Api) apigwv2DeployedApi {
	snap := apigwv2DeployedApi{Api: api, Integrations: map[string]APIGWv2Integration{}, Authorizers: map[string]APIGWv2Authorizer{}}
	for _, rt := range apigwv2Routes.List() {
		if rt.ApiId == api.ApiId {
			snap.Routes = append(snap.Routes, rt)
		}
	}
	for _, in := range apigwv2Integrations.List() {
		if in.ApiId == api.ApiId {
			snap.Integrations[in.IntegrationId] = in
		}
	}
	for _, a := range apigwv2Authorizers.List() {
		if a.ApiId == api.ApiId {
			snap.Authorizers[a.AuthorizerId] = a
		}
	}
	if api.ProtocolType == "WEBSOCKET" {
		snap.RouteResponses, snap.IntegrationResponses = map[string][]APIGWv2RouteResponse{}, map[string][]APIGWv2IntegrationResponse{}
		for _, rr := range apigwv2RouteResponses.List() {
			if rr.ApiId == api.ApiId {
				snap.RouteResponses[rr.RouteId] = append(snap.RouteResponses[rr.RouteId], rr)
			}
		}
		for _, ir := range apigwv2IntegrationResponses.List() {
			if ir.ApiId == api.ApiId {
				snap.IntegrationResponses[ir.IntegrationId] = append(snap.IntegrationResponses[ir.IntegrationId], ir)
			}
		}
		snap.Models = apigwv2APIModels(api.ApiId)
	}
	return snap
}

// apigwv2Deploy freezes the API's current definition into a new deployment.
func apigwv2Deploy(api APIGWv2Api, description string, auto bool) APIGWv2Deployment {
	d := APIGWv2Deployment{
		ApiId:            api.ApiId,
		AutoDeployed:     auto,
		CreatedDate:      apigwv2Now(),
		DeploymentId:     apigwRandomLower(6),
		DeploymentStatus: "DEPLOYED",
		Description:      description,
	}
	apigwv2DeployedApis.Put(apigwv2StoreKey(api.ApiId, d.DeploymentId), apigwv2Snapshot(api))
	apigwv2Deployments.Put(apigwv2StoreKey(api.ApiId, d.DeploymentId), d)
	return d
}

const apigwv2AutoDeployDescription = "Automatic deployment triggered by changes to the Api configuration"

// apigwv2AutoDeployStage releases the API's current definition to a stage
// that deploys automatically.
func apigwv2AutoDeployStage(api APIGWv2Api, stage *APIGWv2Stage) {
	d := apigwv2Deploy(api, apigwv2AutoDeployDescription, true)
	stage.DeploymentId = d.DeploymentId
	stage.LastDeploymentStatusMessage = fmt.Sprintf("Successfully deployed stage with deployment ID '%s'", d.DeploymentId)
	stage.LastUpdatedDate = d.CreatedDate
}

// apigwv2Changed releases a change to the API's definition to every stage
// with automatic deployment on.
func apigwv2Changed(apiID string) {
	api, ok := apigwv2Apis.Get(apiID)
	if !ok {
		return
	}
	for _, s := range apigwv2Stages.List() {
		if s.ApiId != apiID || !s.AutoDeploy {
			continue
		}
		apigwv2AutoDeployStage(api, &s)
		apigwv2Stages.Put(apigwv2StoreKey(apiID, s.StageName), s)
	}
}

type apigwv2ApiInput struct {
	ApiKeySelectionExpression *string           `json:"apiKeySelectionExpression"`
	CorsConfiguration         *APIGWv2Cors      `json:"corsConfiguration"`
	CredentialsArn            *string           `json:"credentialsArn"`
	Description               *string           `json:"description"`
	DisableSchemaValidation   *bool             `json:"disableSchemaValidation"`
	DisableExecuteApiEndpoint *bool             `json:"disableExecuteApiEndpoint"`
	IpAddressType             *string           `json:"ipAddressType"`
	Name                      *string           `json:"name"`
	ProtocolType              *string           `json:"protocolType"`
	RouteKey                  *string           `json:"routeKey"`
	RouteSelectionExpression  *string           `json:"routeSelectionExpression"`
	Tags                      map[string]string `json:"tags"`
	Target                    *string           `json:"target"`
	Version                   *string           `json:"version"`
}

func apigwv2ValidateCors(c *APIGWv2Cors) string {
	if c == nil {
		return ""
	}
	if c.MaxAge != nil && (*c.MaxAge < -1 || *c.MaxAge > 86400) {
		return "maxAge must be between -1 and 86400"
	}
	for _, origin := range c.AllowOrigins {
		if origin == "*" && c.AllowCredentials {
			return "allowCredentials is not supported when allowOrigins is *"
		}
	}
	return ""
}

func (in apigwv2ApiInput) apply(api *APIGWv2Api) {
	if in.ApiKeySelectionExpression != nil {
		api.ApiKeySelectionExpression = *in.ApiKeySelectionExpression
	}
	if in.CorsConfiguration != nil {
		api.CorsConfiguration = in.CorsConfiguration
	}
	if in.Description != nil {
		api.Description = *in.Description
	}
	if in.DisableSchemaValidation != nil {
		api.DisableSchemaValidation = *in.DisableSchemaValidation
	}
	if in.DisableExecuteApiEndpoint != nil {
		api.DisableExecuteApiEndpoint = *in.DisableExecuteApiEndpoint
	}
	if in.IpAddressType != nil {
		api.IpAddressType = *in.IpAddressType
	}
	if in.Name != nil {
		api.Name = *in.Name
	}
	if in.RouteSelectionExpression != nil {
		api.RouteSelectionExpression = *in.RouteSelectionExpression
	}
	if in.Version != nil {
		api.Version = *in.Version
	}
}

func handleAPIGWv2CreateApi(w http.ResponseWriter, r *http.Request) {
	var req apigwv2ApiInput
	if err := sim.ReadJSON(r, &req); err != nil {
		apigwv2BadRequest(w, "Invalid request body")
		return
	}
	if req.Name == nil || *req.Name == "" {
		apigwv2BadRequest(w, "Name is required")
		return
	}
	protocol := ""
	if req.ProtocolType != nil {
		protocol = *req.ProtocolType
	}
	if protocol != "HTTP" && protocol != "WEBSOCKET" {
		apigwv2BadRequest(w, "Invalid protocol type specified %s", protocol)
		return
	}
	if msg := apigwv2ValidateCors(req.CorsConfiguration); msg != "" {
		apigwv2BadRequest(w, "%s", msg)
		return
	}
	apiID := apigwRandomLower(10)
	api := APIGWv2Api{
		ApiId:                     apiID,
		ApiKeySelectionExpression: "$request.header.x-api-key",
		ApiEndpoint:               fmt.Sprintf("https://%s.execute-api.%s.amazonaws.com", apiID, awsRegion()),
		CreatedDate:               apigwv2Now(),
		ProtocolType:              protocol,
		Tags:                      req.Tags,
	}
	if protocol == "WEBSOCKET" {
		api.ApiEndpoint = fmt.Sprintf("wss://%s.execute-api.%s.amazonaws.com", apiID, awsRegion())
	}
	req.apply(&api)
	switch {
	case protocol == "HTTP" && api.RouteSelectionExpression == "":
		api.RouteSelectionExpression = apigwv2HTTPRouteSelection
	case protocol == "HTTP" && !apigwv2IsHTTPRouteSelection(api.RouteSelectionExpression):
		apigwv2BadRequest(w, "The route selection expression of an HTTP API must be %s", apigwv2HTTPRouteSelection)
		return
	case protocol == "WEBSOCKET" && api.RouteSelectionExpression == "":
		apigwv2BadRequest(w, "RouteSelectionExpression is required for a WebSocket API")
		return
	case protocol == "WEBSOCKET" && api.CorsConfiguration != nil:
		apigwv2BadRequest(w, "CORS configuration is supported only for HTTP APIs")
		return
	}
	quick := req.Target != nil || req.RouteKey != nil || req.CredentialsArn != nil
	if quick && protocol != "HTTP" {
		apigwv2BadRequest(w, "Quick create is supported only for HTTP APIs")
		return
	}
	if quick && req.Target == nil {
		apigwv2BadRequest(w, "Target is required for quick create")
		return
	}
	apigwv2Apis.Put(apiID, api)
	if quick {
		if msg := apigwv2QuickCreate(api, req); msg != "" {
			apigwv2Apis.Delete(apiID)
			apigwv2BadRequest(w, "%s", msg)
			return
		}
	}
	sim.WriteJSON(w, http.StatusCreated, api)
}

// apigwv2QuickCreate builds what quick create produces: an integration with
// the target, a catch-all route to it and a $default stage that deploys
// every change, all managed by API Gateway.
func apigwv2QuickCreate(api APIGWv2Api, req apigwv2ApiInput) string {
	in := APIGWv2Integration{
		ApiId:                api.ApiId,
		ApiGatewayManaged:    true,
		ConnectionType:       "INTERNET",
		IntegrationId:        apigwRandomLower(7),
		IntegrationMethod:    "ANY",
		IntegrationType:      "HTTP_PROXY",
		IntegrationUri:       *req.Target,
		PayloadFormatVersion: "1.0",
		TimeoutInMillis:      apigwv2HTTPDefaultTimeout,
	}
	if strings.HasPrefix(in.IntegrationUri, "arn:") {
		in.IntegrationType, in.IntegrationMethod, in.PayloadFormatVersion = "AWS_PROXY", "POST", "2.0"
	}
	if req.CredentialsArn != nil {
		in.CredentialsArn = *req.CredentialsArn
	}
	routeKey := "$default"
	if req.RouteKey != nil {
		routeKey = *req.RouteKey
	}
	if msg := apigwv2ValidateRouteKey("HTTP", routeKey); msg != "" {
		return msg
	}
	apigwv2Integrations.Put(apigwv2StoreKey(api.ApiId, in.IntegrationId), in)
	route := APIGWv2Route{
		ApiId:             api.ApiId,
		ApiGatewayManaged: true,
		AuthorizationType: "NONE",
		RouteId:           apigwRandomLower(7),
		RouteKey:          routeKey,
		Target:            "integrations/" + in.IntegrationId,
	}
	apigwv2Routes.Put(apigwv2StoreKey(api.ApiId, route.RouteId), route)
	now := apigwv2Now()
	stage := APIGWv2Stage{
		ApiId:                api.ApiId,
		ApiGatewayManaged:    true,
		AutoDeploy:           true,
		CreatedDate:          now,
		DefaultRouteSettings: &APIGWv2RouteSettings{},
		LastUpdatedDate:      now,
		StageName:            "$default",
	}
	apigwv2AutoDeployStage(api, &stage)
	apigwv2Stages.Put(apigwv2StoreKey(api.ApiId, stage.StageName), stage)
	return ""
}

func handleAPIGWv2UpdateApi(w http.ResponseWriter, r *http.Request) {
	apiID := sim.PathParam(r, "apiId")
	api, ok := apigwv2Apis.Get(apiID)
	if !ok {
		apigwv2APINotFound(w, apiID)
		return
	}
	if api.ApiGatewayManaged {
		apigwv2BadRequest(w, "Cannot update an API managed by API Gateway")
		return
	}
	var req apigwv2ApiInput
	if err := sim.ReadJSON(r, &req); err != nil {
		apigwv2BadRequest(w, "Invalid request body")
		return
	}
	if msg := apigwv2ValidateCors(req.CorsConfiguration); msg != "" {
		apigwv2BadRequest(w, "%s", msg)
		return
	}
	if req.CorsConfiguration != nil && api.ProtocolType != "HTTP" {
		apigwv2BadRequest(w, "CORS configuration is supported only for HTTP APIs")
		return
	}
	req.apply(&api)
	if api.ProtocolType == "HTTP" && !apigwv2IsHTTPRouteSelection(api.RouteSelectionExpression) {
		apigwv2BadRequest(w, "The route selection expression of an HTTP API must be %s", apigwv2HTTPRouteSelection)
		return
	}
	if req.Target != nil || req.RouteKey != nil || req.CredentialsArn != nil {
		if msg := apigwv2QuickUpdate(api, req); msg != "" {
			apigwv2BadRequest(w, "%s", msg)
			return
		}
	}
	apigwv2Apis.Put(apiID, api)
	apigwv2Changed(apiID)
	sim.WriteJSON(w, http.StatusOK, api)
}

// apigwv2QuickUpdate changes the quick create integration and route, which
// an update that names a target, route key or credentials replaces.
func apigwv2QuickUpdate(api APIGWv2Api, req apigwv2ApiInput) string {
	if api.ProtocolType != "HTTP" {
		return "Quick create is supported only for HTTP APIs"
	}
	var route *APIGWv2Route
	for _, rt := range apigwv2Routes.List() {
		if rt.ApiId == api.ApiId && rt.ApiGatewayManaged {
			route = &rt
			break
		}
	}
	if route == nil {
		return "The API was not created with quick create"
	}
	integrationID := strings.TrimPrefix(route.Target, "integrations/")
	in, ok := apigwv2Integrations.Get(apigwv2StoreKey(api.ApiId, integrationID))
	if !ok {
		return "The API's quick create integration no longer exists"
	}
	if req.RouteKey != nil {
		if msg := apigwv2ValidateRouteKey("HTTP", *req.RouteKey); msg != "" {
			return msg
		}
		route.RouteKey = *req.RouteKey
	}
	if req.Target != nil {
		in.IntegrationUri = *req.Target
		in.IntegrationType, in.IntegrationMethod, in.PayloadFormatVersion = "HTTP_PROXY", "ANY", "1.0"
		if strings.HasPrefix(in.IntegrationUri, "arn:") {
			in.IntegrationType, in.IntegrationMethod, in.PayloadFormatVersion = "AWS_PROXY", "POST", "2.0"
		}
	}
	if req.CredentialsArn != nil {
		in.CredentialsArn = *req.CredentialsArn
	}
	apigwv2Routes.Put(apigwv2StoreKey(api.ApiId, route.RouteId), *route)
	apigwv2Integrations.Put(apigwv2StoreKey(api.ApiId, in.IntegrationId), in)
	return ""
}

func handleAPIGWv2ListApis(w http.ResponseWriter, r *http.Request) {
	all := apigwv2Apis.List()
	if all == nil {
		all = []APIGWv2Api{}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].ApiId < all[j].ApiId })
	sim.WriteJSON(w, http.StatusOK, map[string]any{"items": all})
}

func handleAPIGWv2GetApi(w http.ResponseWriter, r *http.Request) {
	apiID := sim.PathParam(r, "apiId")
	api, ok := apigwv2Apis.Get(apiID)
	if !ok {
		apigwv2APINotFound(w, apiID)
		return
	}
	sim.WriteJSON(w, http.StatusOK, api)
}

func handleAPIGWv2DeleteApi(w http.ResponseWriter, r *http.Request) {
	apiID := sim.PathParam(r, "apiId")
	api, ok := apigwv2Apis.Get(apiID)
	if !ok {
		apigwv2APINotFound(w, apiID)
		return
	}
	if api.ApiGatewayManaged {
		apigwv2BadRequest(w, "Cannot delete an API managed by API Gateway")
		return
	}
	apigwv2Apis.Delete(apiID)
	for _, rt := range apigwv2Routes.List() {
		if rt.ApiId == apiID {
			apigwv2Routes.Delete(apigwv2StoreKey(apiID, rt.RouteId))
		}
	}
	for _, in := range apigwv2Integrations.List() {
		if in.ApiId == apiID {
			apigwv2Integrations.Delete(apigwv2StoreKey(apiID, in.IntegrationId))
		}
	}
	for _, s := range apigwv2Stages.List() {
		if s.ApiId == apiID {
			apigwv2Stages.Delete(apigwv2StoreKey(apiID, s.StageName))
		}
	}
	for _, d := range apigwv2Deployments.List() {
		if d.ApiId == apiID {
			apigwv2Deployments.Delete(apigwv2StoreKey(apiID, d.DeploymentId))
			apigwv2DeployedApis.Delete(apigwv2StoreKey(apiID, d.DeploymentId))
		}
	}
	for _, a := range apigwv2Authorizers.List() {
		if a.ApiId == apiID {
			apigwv2Authorizers.Delete(apigwv2StoreKey(apiID, a.AuthorizerId))
		}
	}
	for _, m := range apigwv2Models.List() {
		if m.ApiId == apiID {
			apigwv2Models.Delete(apigwv2StoreKey(apiID, m.ModelId))
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

var apigwv2RouteMethods = map[string]bool{
	"ANY": true, "DELETE": true, "GET": true, "HEAD": true, "OPTIONS": true, "PATCH": true, "POST": true, "PUT": true,
}

// apigwv2ValidateRouteKey checks an HTTP API route key: $default, or a
// method and a path whose greedy variable, if any, is its last segment.
func apigwv2ValidateRouteKey(protocol, key string) string {
	if key == "" {
		return "RouteKey is required"
	}
	if protocol != "HTTP" || key == "$default" {
		return ""
	}
	method, path, ok := strings.Cut(key, " ")
	if !ok || !apigwv2RouteMethods[method] || !strings.HasPrefix(path, "/") || strings.Contains(path, " ") {
		return fmt.Sprintf("Invalid route key %s", key)
	}
	parts := strings.Split(strings.Trim(path, "/"), "/")
	for i, part := range parts {
		if strings.HasPrefix(part, "{") != strings.HasSuffix(part, "}") {
			return fmt.Sprintf("Invalid route key %s", key)
		}
		if strings.HasSuffix(part, "+}") && i != len(parts)-1 {
			return fmt.Sprintf("Invalid route key %s: a greedy path variable must be the last segment", key)
		}
	}
	return ""
}

type apigwv2RouteInput struct {
	ApiKeyRequired                   *bool                             `json:"apiKeyRequired"`
	AuthorizationScopes              []string                          `json:"authorizationScopes"`
	AuthorizationType                *string                           `json:"authorizationType"`
	AuthorizerId                     *string                           `json:"authorizerId"`
	ModelSelectionExpression         *string                           `json:"modelSelectionExpression"`
	OperationName                    *string                           `json:"operationName"`
	RequestModels                    map[string]string                 `json:"requestModels"`
	RequestParameters                map[string]APIGWv2ParamConstraint `json:"requestParameters"`
	RouteKey                         *string                           `json:"routeKey"`
	RouteResponseSelectionExpression *string                           `json:"routeResponseSelectionExpression"`
	Target                           *string                           `json:"target"`
}

func (in apigwv2RouteInput) apply(rt *APIGWv2Route) {
	if in.ApiKeyRequired != nil {
		rt.ApiKeyRequired = *in.ApiKeyRequired
	}
	if in.AuthorizationScopes != nil {
		rt.AuthorizationScopes = in.AuthorizationScopes
	}
	if in.AuthorizationType != nil {
		rt.AuthorizationType = *in.AuthorizationType
	}
	if in.AuthorizerId != nil {
		rt.AuthorizerId = *in.AuthorizerId
	}
	if in.ModelSelectionExpression != nil {
		rt.ModelSelectionExpression = *in.ModelSelectionExpression
	}
	if in.OperationName != nil {
		rt.OperationName = *in.OperationName
	}
	if in.RequestModels != nil {
		rt.RequestModels = in.RequestModels
	}
	if in.RequestParameters != nil {
		if rt.RequestParameters == nil {
			rt.RequestParameters = map[string]APIGWv2ParamConstraint{}
		}
		for k, v := range in.RequestParameters {
			rt.RequestParameters[k] = v
		}
	}
	if in.RouteKey != nil {
		rt.RouteKey = *in.RouteKey
	}
	if in.RouteResponseSelectionExpression != nil {
		rt.RouteResponseSelectionExpression = *in.RouteResponseSelectionExpression
	}
	if in.Target != nil {
		rt.Target = *in.Target
	}
}

// apigwv2ValidateRoute checks a route against its API: a unique route key,
// an authorization type the protocol takes with an authorizer of the
// matching kind, and a target that names one of the API's integrations.
func apigwv2ValidateRoute(api APIGWv2Api, rt APIGWv2Route) string {
	if msg := apigwv2ValidateRouteKey(api.ProtocolType, rt.RouteKey); msg != "" {
		return msg
	}
	for _, other := range apigwv2Routes.List() {
		if other.ApiId == api.ApiId && other.RouteId != rt.RouteId && other.RouteKey == rt.RouteKey {
			return "conflict"
		}
	}
	types := map[string]string{"NONE": "", "AWS_IAM": "", "CUSTOM": "REQUEST"}
	if api.ProtocolType == "HTTP" {
		types["JWT"] = "JWT"
	}
	wantAuthorizer, ok := types[rt.AuthorizationType]
	if !ok {
		return fmt.Sprintf("Invalid authorization type %s", rt.AuthorizationType)
	}
	if wantAuthorizer != "" {
		a, ok := apigwv2Authorizers.Get(apigwv2StoreKey(api.ApiId, rt.AuthorizerId))
		if rt.AuthorizerId == "" || !ok {
			return fmt.Sprintf("Invalid authorizer identifier specified %s", rt.AuthorizerId)
		}
		if a.AuthorizerType != wantAuthorizer {
			return fmt.Sprintf("Authorizer %s is of type %s, which authorization type %s cannot use", a.AuthorizerId, a.AuthorizerType, rt.AuthorizationType)
		}
	}
	if len(rt.AuthorizationScopes) > 0 && rt.AuthorizationType != "JWT" && api.ProtocolType == "HTTP" {
		return "Authorization scopes are supported only for JWT authorization"
	}
	if rt.Target != "" {
		id, ok := strings.CutPrefix(rt.Target, "integrations/")
		if !ok {
			return fmt.Sprintf("Invalid target %s: a target has the form integrations/{integrationId}", rt.Target)
		}
		if _, ok := apigwv2Integrations.Get(apigwv2StoreKey(api.ApiId, id)); !ok {
			return fmt.Sprintf("Invalid integration identifier specified %s", id)
		}
	}
	return ""
}

func apigwv2WriteRouteProblem(w http.ResponseWriter, rt APIGWv2Route, msg string) {
	if msg == "conflict" {
		AWSErrorf(w, "ConflictException", http.StatusConflict, "Route with key %s already exists for this API", rt.RouteKey)
		return
	}
	apigwv2BadRequest(w, "%s", msg)
}

func handleAPIGWv2CreateRoute(w http.ResponseWriter, r *http.Request) {
	apiID := sim.PathParam(r, "apiId")
	api, ok := apigwv2Apis.Get(apiID)
	if !ok {
		apigwv2APINotFound(w, apiID)
		return
	}
	var req apigwv2RouteInput
	if err := sim.ReadJSON(r, &req); err != nil {
		apigwv2BadRequest(w, "%s", err.Error())
		return
	}
	route := APIGWv2Route{ApiId: apiID, AuthorizationType: "NONE", RouteId: apigwRandomLower(7)}
	req.apply(&route)
	if msg := apigwv2ValidateRoute(api, route); msg != "" {
		apigwv2WriteRouteProblem(w, route, msg)
		return
	}
	apigwv2Routes.Put(apigwv2StoreKey(apiID, route.RouteId), route)
	apigwv2Changed(apiID)
	sim.WriteJSON(w, http.StatusCreated, route)
}

// apigwv2ListOfApi answers a List call for one API's routes, integrations,
// stages or deployments, in a stable order.
func apigwv2ListOfApi[T any](w http.ResponseWriter, r *http.Request, store sim.Store[T], apiOf, order func(T) string) {
	apiID := sim.PathParam(r, "apiId")
	if _, ok := apigwv2Apis.Get(apiID); !ok {
		apigwv2APINotFound(w, apiID)
		return
	}
	out := []T{}
	for _, v := range store.List() {
		if apiOf(v) == apiID {
			out = append(out, v)
		}
	}
	sort.Slice(out, func(i, j int) bool { return order(out[i]) < order(out[j]) })
	sim.WriteJSON(w, http.StatusOK, map[string]any{"items": out})
}

func handleAPIGWv2ListRoutes(w http.ResponseWriter, r *http.Request) {
	apigwv2ListOfApi(w, r, apigwv2Routes, func(v APIGWv2Route) string { return v.ApiId }, func(v APIGWv2Route) string { return v.RouteId })
}

func apigwv2RouteNotFound(w http.ResponseWriter, routeID string) {
	AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid Route identifier specified %s", routeID)
}

func handleAPIGWv2GetRoute(w http.ResponseWriter, r *http.Request) {
	routeID := sim.PathParam(r, "routeId")
	route, ok := apigwv2Routes.Get(apigwv2StoreKey(sim.PathParam(r, "apiId"), routeID))
	if !ok {
		apigwv2RouteNotFound(w, routeID)
		return
	}
	sim.WriteJSON(w, http.StatusOK, route)
}

func handleAPIGWv2UpdateRoute(w http.ResponseWriter, r *http.Request) {
	apiID := sim.PathParam(r, "apiId")
	routeID := sim.PathParam(r, "routeId")
	api, _ := apigwv2Apis.Get(apiID)
	route, ok := apigwv2Routes.Get(apigwv2StoreKey(apiID, routeID))
	if !ok {
		apigwv2RouteNotFound(w, routeID)
		return
	}
	var req apigwv2RouteInput
	if err := sim.ReadJSON(r, &req); err != nil {
		apigwv2BadRequest(w, "%s", err.Error())
		return
	}
	if route.ApiGatewayManaged && req.RouteKey != nil && *req.RouteKey != route.RouteKey {
		apigwv2BadRequest(w, "Cannot modify the route key of a route managed by API Gateway")
		return
	}
	req.apply(&route)
	if msg := apigwv2ValidateRoute(api, route); msg != "" {
		apigwv2WriteRouteProblem(w, route, msg)
		return
	}
	apigwv2Routes.Put(apigwv2StoreKey(apiID, routeID), route)
	apigwv2Changed(apiID)
	sim.WriteJSON(w, http.StatusOK, route)
}

func handleAPIGWv2DeleteRoute(w http.ResponseWriter, r *http.Request) {
	apiID := sim.PathParam(r, "apiId")
	routeID := sim.PathParam(r, "routeId")
	if !apigwv2Routes.Delete(apigwv2StoreKey(apiID, routeID)) {
		apigwv2RouteNotFound(w, routeID)
		return
	}
	apigwv2Changed(apiID)
	w.WriteHeader(http.StatusNoContent)
}

func handleAPIGWv2DeleteRouteRequestParameter(w http.ResponseWriter, r *http.Request) {
	apiID := sim.PathParam(r, "apiId")
	routeID := sim.PathParam(r, "routeId")
	key := sim.PathParam(r, "requestParameterKey")
	found := false
	if !apigwv2Routes.Update(apigwv2StoreKey(apiID, routeID), func(rt *APIGWv2Route) {
		_, found = rt.RequestParameters[key]
		delete(rt.RequestParameters, key)
	}) {
		apigwv2RouteNotFound(w, routeID)
		return
	}
	if !found {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid request parameter key specified %s", key)
		return
	}
	apigwv2Changed(apiID)
	w.WriteHeader(http.StatusNoContent)
}

// apigwv2HTTPDefaultTimeout is an HTTP API integration's timeout when it
// names none, 30 seconds; a WebSocket API's is 29.
const (
	apigwv2HTTPDefaultTimeout      = 30000
	apigwv2WebSocketDefaultTimeout = 29000
)

type apigwv2IntegrationInput struct {
	ConnectionId                *string                      `json:"connectionId"`
	ConnectionType              *string                      `json:"connectionType"`
	ContentHandlingStrategy     *string                      `json:"contentHandlingStrategy"`
	CredentialsArn              *string                      `json:"credentialsArn"`
	Description                 *string                      `json:"description"`
	IntegrationMethod           *string                      `json:"integrationMethod"`
	IntegrationSubtype          *string                      `json:"integrationSubtype"`
	IntegrationType             *string                      `json:"integrationType"`
	IntegrationUri              *string                      `json:"integrationUri"`
	PassthroughBehavior         *string                      `json:"passthroughBehavior"`
	PayloadFormatVersion        *string                      `json:"payloadFormatVersion"`
	RequestParameters           map[string]string            `json:"requestParameters"`
	RequestTemplates            map[string]string            `json:"requestTemplates"`
	ResponseParameters          map[string]map[string]string `json:"responseParameters"`
	TemplateSelectionExpression *string                      `json:"templateSelectionExpression"`
	TimeoutInMillis             *int                         `json:"timeoutInMillis"`
	TlsConfig                   *APIGWv2TLSConfig            `json:"tlsConfig"`
}

// apply sets what the input names. On an update, a request parameter mapped
// to the empty string and a status code mapped to no response parameters
// remove what they name.
func (in apigwv2IntegrationInput) apply(it *APIGWv2Integration, update bool) {
	set := func(dst *string, src *string) {
		if src != nil {
			*dst = *src
		}
	}
	set(&it.ConnectionId, in.ConnectionId)
	set(&it.ConnectionType, in.ConnectionType)
	set(&it.ContentHandlingStrategy, in.ContentHandlingStrategy)
	set(&it.CredentialsArn, in.CredentialsArn)
	set(&it.Description, in.Description)
	set(&it.IntegrationMethod, in.IntegrationMethod)
	set(&it.IntegrationSubtype, in.IntegrationSubtype)
	set(&it.IntegrationType, in.IntegrationType)
	set(&it.IntegrationUri, in.IntegrationUri)
	set(&it.PassthroughBehavior, in.PassthroughBehavior)
	set(&it.PayloadFormatVersion, in.PayloadFormatVersion)
	set(&it.TemplateSelectionExpression, in.TemplateSelectionExpression)
	if in.TimeoutInMillis != nil {
		it.TimeoutInMillis = *in.TimeoutInMillis
	}
	if in.TlsConfig != nil {
		it.TlsConfig = in.TlsConfig
	}
	if in.RequestTemplates != nil {
		it.RequestTemplates = in.RequestTemplates
	}
	if in.RequestParameters != nil {
		if it.RequestParameters == nil || !update {
			it.RequestParameters = map[string]string{}
		}
		for k, v := range in.RequestParameters {
			if update && v == "" {
				delete(it.RequestParameters, k)
				continue
			}
			it.RequestParameters[k] = v
		}
	}
	if in.ResponseParameters != nil {
		if it.ResponseParameters == nil || !update {
			it.ResponseParameters = map[string]map[string]string{}
		}
		for status, params := range in.ResponseParameters {
			if update && len(params) == 0 {
				delete(it.ResponseParameters, status)
				continue
			}
			it.ResponseParameters[status] = params
		}
	}
}

var (
	apigwv2RequestMappingKey  = regexp.MustCompile(`^(?:(append|overwrite|remove):(header|querystring)\.(.+)|overwrite:path)$`)
	apigwv2ResponseMappingKey = regexp.MustCompile(`^(?:(append|overwrite|remove):header\.(.+)|overwrite:statuscode)$`)
)

// apigwv2ReservedHeader reports a header no parameter mapping may change.
func apigwv2ReservedHeader(name string) bool {
	lower := strings.ToLower(name)
	for _, prefix := range []string{"access-control-", "apigw-", "x-amz-", "x-amzn-"} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	switch lower {
	case "authorization", "connection", "content-encoding", "content-length", "content-location", "forwarded",
		"keep-alive", "origin", "proxy-authenticate", "proxy-authorization", "te", "trailers",
		"transfer-encoding", "upgrade", "x-forwarded-for", "x-forwarded-host", "x-forwarded-proto", "via":
		return true
	}
	return false
}

// apigwv2ValidateIntegration checks an HTTP API integration: a proxy type,
// a payload format the type supports, a timeout in range, parameter
// mappings with supported keys, and, for an AWS service integration, a
// known subtype with its required parameters.
func apigwv2ValidateIntegration(api APIGWv2Api, it APIGWv2Integration) string {
	if it.IntegrationType == "" {
		return "IntegrationType is required"
	}
	if api.ProtocolType != "HTTP" {
		return ""
	}
	switch it.IntegrationType {
	case "AWS_PROXY", "HTTP_PROXY":
	default:
		return fmt.Sprintf("Integration type %s is not supported for HTTP APIs", it.IntegrationType)
	}
	if it.TimeoutInMillis < 50 || it.TimeoutInMillis > 30000 {
		return "TimeoutInMillis must be between 50 and 30000 for HTTP APIs"
	}
	switch {
	case it.IntegrationSubtype != "":
		spec, ok := apigwv2Subtypes[it.IntegrationSubtype]
		if !ok || it.IntegrationType != "AWS_PROXY" {
			return fmt.Sprintf("Invalid integration subtype %s", it.IntegrationSubtype)
		}
		if it.PayloadFormatVersion != "1.0" {
			return "AWS service integrations support only payload format version 1.0"
		}
		for name, param := range spec.params {
			if param.required && it.RequestParameters[name] == "" {
				return fmt.Sprintf("Parameter %s is required for integration subtype %s", name, it.IntegrationSubtype)
			}
		}
		for name := range it.RequestParameters {
			if _, ok := spec.params[name]; !ok {
				return fmt.Sprintf("Parameter %s is not supported for integration subtype %s", name, it.IntegrationSubtype)
			}
		}
		return apigwv2ValidateResponseParameters(it)
	case it.IntegrationType == "AWS_PROXY":
		if it.IntegrationUri == "" {
			return "IntegrationUri is required for an AWS_PROXY integration"
		}
		if it.PayloadFormatVersion != "1.0" && it.PayloadFormatVersion != "2.0" {
			return "PayloadFormatVersion must be 1.0 or 2.0 for a Lambda proxy integration"
		}
	default:
		if it.IntegrationUri == "" {
			return "IntegrationUri is required for an HTTP_PROXY integration"
		}
		if it.PayloadFormatVersion != "1.0" {
			return "HTTP_PROXY integrations support only payload format version 1.0"
		}
		if it.IntegrationMethod != "" && !apigwv2RouteMethods[it.IntegrationMethod] {
			return fmt.Sprintf("Invalid integration method %s", it.IntegrationMethod)
		}
	}
	for key := range it.RequestParameters {
		m := apigwv2RequestMappingKey.FindStringSubmatch(key)
		if m == nil {
			return fmt.Sprintf("Invalid mapping expression specified: %s", key)
		}
		if m[2] == "header" && apigwv2ReservedHeader(m[3]) {
			return fmt.Sprintf("Invalid mapping expression specified: %s: the header is reserved", key)
		}
	}
	return apigwv2ValidateResponseParameters(it)
}

func apigwv2ValidateResponseParameters(it APIGWv2Integration) string {
	for status, params := range it.ResponseParameters {
		code, err := strconv.Atoi(status)
		if err != nil || code < 200 || code > 599 {
			return fmt.Sprintf("Invalid response parameter selection key %s: it must be a status code between 200 and 599", status)
		}
		for key, value := range params {
			m := apigwv2ResponseMappingKey.FindStringSubmatch(key)
			if m == nil {
				return fmt.Sprintf("Invalid mapping expression specified: %s", key)
			}
			if m[2] != "" && apigwv2ReservedHeader(m[2]) {
				return fmt.Sprintf("Invalid mapping expression specified: %s: the header is reserved", key)
			}
			if key == "overwrite:statuscode" {
				if code, err := strconv.Atoi(value); err == nil && (code < 100 || code > 599) {
					return fmt.Sprintf("Invalid status code %s", value)
				}
			}
		}
	}
	return ""
}

func handleAPIGWv2CreateIntegration(w http.ResponseWriter, r *http.Request) {
	apiID := sim.PathParam(r, "apiId")
	api, ok := apigwv2Apis.Get(apiID)
	if !ok {
		apigwv2APINotFound(w, apiID)
		return
	}
	var req apigwv2IntegrationInput
	if err := sim.ReadJSON(r, &req); err != nil {
		apigwv2BadRequest(w, "%s", err.Error())
		return
	}
	in := APIGWv2Integration{ApiId: apiID, ConnectionType: "INTERNET", IntegrationId: apigwRandomLower(7), TimeoutInMillis: apigwv2WebSocketDefaultTimeout}
	if api.ProtocolType == "HTTP" {
		in.TimeoutInMillis = apigwv2HTTPDefaultTimeout
	}
	req.apply(&in, false)
	if api.ProtocolType == "HTTP" && in.IntegrationType == "HTTP_PROXY" && in.PayloadFormatVersion == "" {
		in.PayloadFormatVersion = "1.0"
	}
	if msg := apigwv2ValidateIntegration(api, in); msg != "" {
		apigwv2BadRequest(w, "%s", msg)
		return
	}
	apigwv2Integrations.Put(apigwv2StoreKey(apiID, in.IntegrationId), in)
	apigwv2Changed(apiID)
	sim.WriteJSON(w, http.StatusCreated, in)
}

func apigwv2IntegrationNotFound(w http.ResponseWriter, integrationID string) {
	AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid Integration identifier specified %s", integrationID)
}

func handleAPIGWv2UpdateIntegration(w http.ResponseWriter, r *http.Request) {
	apiID := sim.PathParam(r, "apiId")
	integrationID := sim.PathParam(r, "integrationId")
	api, _ := apigwv2Apis.Get(apiID)
	in, ok := apigwv2Integrations.Get(apigwv2StoreKey(apiID, integrationID))
	if !ok {
		apigwv2IntegrationNotFound(w, integrationID)
		return
	}
	var req apigwv2IntegrationInput
	if err := sim.ReadJSON(r, &req); err != nil {
		apigwv2BadRequest(w, "%s", err.Error())
		return
	}
	req.apply(&in, true)
	if msg := apigwv2ValidateIntegration(api, in); msg != "" {
		apigwv2BadRequest(w, "%s", msg)
		return
	}
	apigwv2Integrations.Put(apigwv2StoreKey(apiID, integrationID), in)
	apigwv2Changed(apiID)
	sim.WriteJSON(w, http.StatusOK, in)
}

func handleAPIGWv2ListIntegrations(w http.ResponseWriter, r *http.Request) {
	apigwv2ListOfApi(w, r, apigwv2Integrations, func(v APIGWv2Integration) string { return v.ApiId }, func(v APIGWv2Integration) string { return v.IntegrationId })
}

func handleAPIGWv2GetIntegration(w http.ResponseWriter, r *http.Request) {
	integrationID := sim.PathParam(r, "integrationId")
	in, ok := apigwv2Integrations.Get(apigwv2StoreKey(sim.PathParam(r, "apiId"), integrationID))
	if !ok {
		apigwv2IntegrationNotFound(w, integrationID)
		return
	}
	sim.WriteJSON(w, http.StatusOK, in)
}

func handleAPIGWv2DeleteIntegration(w http.ResponseWriter, r *http.Request) {
	apiID := sim.PathParam(r, "apiId")
	integrationID := sim.PathParam(r, "integrationId")
	key := apigwv2StoreKey(apiID, integrationID)
	in, ok := apigwv2Integrations.Get(key)
	if !ok {
		apigwv2IntegrationNotFound(w, integrationID)
		return
	}
	if in.ApiGatewayManaged {
		apigwv2BadRequest(w, "Cannot delete an integration managed by API Gateway")
		return
	}
	for _, rt := range apigwv2Routes.List() {
		if rt.ApiId == apiID && rt.Target == "integrations/"+integrationID {
			apigwv2BadRequest(w, "Integration %s is the target of route %s; change the route's target first", integrationID, rt.RouteId)
			return
		}
	}
	apigwv2Integrations.Delete(key)
	apigwv2Changed(apiID)
	w.WriteHeader(http.StatusNoContent)
}

var (
	apigwv2StageVariableName  = regexp.MustCompile(`^[A-Za-z0-9_]+$`)
	apigwv2StageVariableValue = regexp.MustCompile(`^[A-Za-z0-9\-._~:/?#&=,]+$`)
)

type apigwv2StageInput struct {
	AccessLogSettings    *APIGWv2AccessLogSettings       `json:"accessLogSettings"`
	AutoDeploy           *bool                           `json:"autoDeploy"`
	ClientCertificateId  *string                         `json:"clientCertificateId"`
	DefaultRouteSettings *APIGWv2RouteSettings           `json:"defaultRouteSettings"`
	DeploymentId         *string                         `json:"deploymentId"`
	Description          *string                         `json:"description"`
	RouteSettings        map[string]APIGWv2RouteSettings `json:"routeSettings"`
	StageName            *string                         `json:"stageName"`
	StageVariables       map[string]string               `json:"stageVariables"`
	Tags                 map[string]string               `json:"tags"`
}

// apply sets what the input names. On an update a stage variable set to
// the empty string is removed, and route settings merge by route key.
func (in apigwv2StageInput) apply(s *APIGWv2Stage, update bool) string {
	if in.AccessLogSettings != nil {
		if in.AccessLogSettings.Format != "" && !strings.Contains(in.AccessLogSettings.Format, "$context.requestId") {
			return "The access log format must include $context.requestId"
		}
		s.AccessLogSettings = in.AccessLogSettings
	}
	if in.AutoDeploy != nil {
		s.AutoDeploy = *in.AutoDeploy
	}
	if in.ClientCertificateId != nil {
		s.ClientCertificateId = *in.ClientCertificateId
	}
	if in.DefaultRouteSettings != nil {
		s.DefaultRouteSettings = in.DefaultRouteSettings
	}
	if in.DeploymentId != nil {
		s.DeploymentId = *in.DeploymentId
	}
	if in.Description != nil {
		s.Description = *in.Description
	}
	if in.RouteSettings != nil {
		if s.RouteSettings == nil || !update {
			s.RouteSettings = map[string]APIGWv2RouteSettings{}
		}
		for key, settings := range in.RouteSettings {
			s.RouteSettings[key] = settings
		}
	}
	if in.StageVariables != nil {
		if s.StageVariables == nil || !update {
			s.StageVariables = map[string]string{}
		}
		for name, value := range in.StageVariables {
			if !apigwv2StageVariableName.MatchString(name) {
				return fmt.Sprintf("Stage variable name %s may hold only alphanumeric and underscore characters", name)
			}
			if update && value == "" {
				delete(s.StageVariables, name)
				continue
			}
			if !apigwv2StageVariableValue.MatchString(value) {
				return fmt.Sprintf("Stage variable value %s must match [A-Za-z0-9-._~:/?#&=,]+", value)
			}
			s.StageVariables[name] = value
		}
	}
	return ""
}

func apigwv2StageNotFound(w http.ResponseWriter, stageName string) {
	AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid stage identifier specified %s", stageName)
}

func handleAPIGWv2CreateStage(w http.ResponseWriter, r *http.Request) {
	apiID := sim.PathParam(r, "apiId")
	api, ok := apigwv2Apis.Get(apiID)
	if !ok {
		apigwv2APINotFound(w, apiID)
		return
	}
	var req apigwv2StageInput
	if err := sim.ReadJSON(r, &req); err != nil {
		apigwv2BadRequest(w, "%s", err.Error())
		return
	}
	if req.StageName == nil || *req.StageName == "" {
		apigwv2BadRequest(w, "StageName is required")
		return
	}
	key := apigwv2StoreKey(apiID, *req.StageName)
	if _, exists := apigwv2Stages.Get(key); exists {
		AWSErrorf(w, "ConflictException", http.StatusConflict, "Stage %s already exists", *req.StageName)
		return
	}
	now := apigwv2Now()
	s := APIGWv2Stage{ApiId: apiID, CreatedDate: now, LastUpdatedDate: now, StageName: *req.StageName, Tags: req.Tags, DefaultRouteSettings: &APIGWv2RouteSettings{}}
	if msg := req.apply(&s, false); msg != "" {
		apigwv2BadRequest(w, "%s", msg)
		return
	}
	if req.AccessLogSettings != nil && req.AccessLogSettings.DestinationArn != "" && api.ProtocolType == "HTTP" && !apigwv2MayActivateLogging(r) {
		apigwv2BadRequest(w, "Insufficient permissions to enable logging")
		return
	}
	if s.DeploymentId != "" {
		if s.AutoDeploy {
			apigwv2BadRequest(w, "A stage with automatic deployment cannot name a deployment")
			return
		}
		if _, ok := apigwv2Deployments.Get(apigwv2StoreKey(apiID, s.DeploymentId)); !ok {
			apigwv2BadRequest(w, "Invalid deployment identifier specified %s", s.DeploymentId)
			return
		}
	}
	if s.AutoDeploy {
		apigwv2AutoDeployStage(api, &s)
	}
	apigwv2Stages.Put(key, s)
	sim.WriteJSON(w, http.StatusCreated, s)
}

// apigwv2LoggingActions are the log delivery permissions http-api-logging
// requires of the user who turns on an HTTP API stage's access logging.
var apigwv2LoggingActions = []string{
	"logs:CreateLogDelivery", "logs:PutResourcePolicy", "logs:UpdateLogDelivery", "logs:DeleteLogDelivery",
	"logs:CreateLogGroup", "logs:DescribeResourcePolicies", "logs:GetLogDelivery", "logs:ListLogDeliveries",
}

func apigwv2MayActivateLogging(r *http.Request) bool {
	for _, action := range apigwv2LoggingActions {
		if _, allowed, _ := iamAuthorizeDenial(r, action, "*", nil); !allowed {
			return false
		}
	}
	return true
}

func handleAPIGWv2UpdateStage(w http.ResponseWriter, r *http.Request) {
	apiID := sim.PathParam(r, "apiId")
	stageName := sim.PathParam(r, "stageName")
	api, _ := apigwv2Apis.Get(apiID)
	key := apigwv2StoreKey(apiID, stageName)
	s, ok := apigwv2Stages.Get(key)
	if !ok {
		apigwv2StageNotFound(w, stageName)
		return
	}
	if s.ApiGatewayManaged {
		apigwv2BadRequest(w, "Cannot modify a stage managed by API Gateway")
		return
	}
	var req apigwv2StageInput
	if err := sim.ReadJSON(r, &req); err != nil {
		apigwv2BadRequest(w, "%s", err.Error())
		return
	}
	wasAuto := s.AutoDeploy
	if req.DeploymentId != nil && (s.AutoDeploy || (req.AutoDeploy != nil && *req.AutoDeploy)) {
		apigwv2BadRequest(w, "The deployment of a stage with automatic deployment cannot be updated")
		return
	}
	if req.DeploymentId != nil {
		if _, ok := apigwv2Deployments.Get(apigwv2StoreKey(apiID, *req.DeploymentId)); !ok {
			apigwv2BadRequest(w, "Invalid deployment identifier specified %s", *req.DeploymentId)
			return
		}
	}
	if msg := req.apply(&s, true); msg != "" {
		apigwv2BadRequest(w, "%s", msg)
		return
	}
	if req.AccessLogSettings != nil && req.AccessLogSettings.DestinationArn != "" && api.ProtocolType == "HTTP" && !apigwv2MayActivateLogging(r) {
		apigwv2BadRequest(w, "Insufficient permissions to enable logging")
		return
	}
	s.LastUpdatedDate = apigwv2Now()
	if s.AutoDeploy && !wasAuto {
		apigwv2AutoDeployStage(api, &s)
	}
	apigwv2Stages.Put(key, s)
	sim.WriteJSON(w, http.StatusOK, s)
}

func handleAPIGWv2ListStages(w http.ResponseWriter, r *http.Request) {
	apigwv2ListOfApi(w, r, apigwv2Stages, func(v APIGWv2Stage) string { return v.ApiId }, func(v APIGWv2Stage) string { return v.StageName })
}

func handleAPIGWv2GetStage(w http.ResponseWriter, r *http.Request) {
	stageName := sim.PathParam(r, "stageName")
	s, ok := apigwv2Stages.Get(apigwv2StoreKey(sim.PathParam(r, "apiId"), stageName))
	if !ok {
		apigwv2StageNotFound(w, stageName)
		return
	}
	sim.WriteJSON(w, http.StatusOK, s)
}

func handleAPIGWv2DeleteStage(w http.ResponseWriter, r *http.Request) {
	stageName := sim.PathParam(r, "stageName")
	key := apigwv2StoreKey(sim.PathParam(r, "apiId"), stageName)
	s, ok := apigwv2Stages.Get(key)
	if !ok {
		apigwv2StageNotFound(w, stageName)
		return
	}
	if s.ApiGatewayManaged {
		apigwv2BadRequest(w, "Cannot delete a stage managed by API Gateway")
		return
	}
	apigwv2Stages.Delete(key)
	w.WriteHeader(http.StatusNoContent)
}

func apigwv2UpdateStageSetting(w http.ResponseWriter, r *http.Request, change func(*APIGWv2Stage) bool, missing string) {
	stageName := sim.PathParam(r, "stageName")
	found := false
	if !apigwv2Stages.Update(apigwv2StoreKey(sim.PathParam(r, "apiId"), stageName), func(s *APIGWv2Stage) {
		if found = change(s); found {
			s.LastUpdatedDate = apigwv2Now()
		}
	}) {
		apigwv2StageNotFound(w, stageName)
		return
	}
	if !found {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "%s", missing)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func handleAPIGWv2DeleteAccessLogSettings(w http.ResponseWriter, r *http.Request) {
	apigwv2UpdateStageSetting(w, r, func(s *APIGWv2Stage) bool {
		s.AccessLogSettings = nil
		return true
	}, "")
}

func handleAPIGWv2DeleteRouteSettings(w http.ResponseWriter, r *http.Request) {
	routeKey := sim.PathParam(r, "routeKey")
	apigwv2UpdateStageSetting(w, r, func(s *APIGWv2Stage) bool {
		_, ok := s.RouteSettings[routeKey]
		delete(s.RouteSettings, routeKey)
		return ok
	}, "Invalid route settings key specified "+routeKey)
}

func handleAPIGWv2DeleteCorsConfiguration(w http.ResponseWriter, r *http.Request) {
	apiID := sim.PathParam(r, "apiId")
	if !apigwv2Apis.Update(apiID, func(api *APIGWv2Api) { api.CorsConfiguration = nil }) {
		apigwv2APINotFound(w, apiID)
		return
	}
	apigwv2Changed(apiID)
	w.WriteHeader(http.StatusNoContent)
}

func handleAPIGWv2CreateDeployment(w http.ResponseWriter, r *http.Request) {
	apiID := sim.PathParam(r, "apiId")
	api, ok := apigwv2Apis.Get(apiID)
	if !ok {
		apigwv2APINotFound(w, apiID)
		return
	}
	var req struct {
		Description string `json:"description"`
		StageName   string `json:"stageName"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		apigwv2BadRequest(w, "%s", err.Error())
		return
	}
	var stage APIGWv2Stage
	if req.StageName != "" {
		if stage, ok = apigwv2Stages.Get(apigwv2StoreKey(apiID, req.StageName)); !ok {
			apigwv2BadRequest(w, "Invalid stage identifier specified %s", req.StageName)
			return
		}
		if stage.AutoDeploy {
			apigwv2BadRequest(w, "Stage %s deploys automatically; a deployment cannot name it", req.StageName)
			return
		}
	}
	d := apigwv2Deploy(api, req.Description, false)
	if req.StageName != "" {
		stage.DeploymentId = d.DeploymentId
		stage.LastUpdatedDate = d.CreatedDate
		apigwv2Stages.Put(apigwv2StoreKey(apiID, req.StageName), stage)
	}
	sim.WriteJSON(w, http.StatusCreated, d)
}

func handleAPIGWv2ListDeployments(w http.ResponseWriter, r *http.Request) {
	apigwv2ListOfApi(w, r, apigwv2Deployments, func(v APIGWv2Deployment) string { return v.ApiId }, func(v APIGWv2Deployment) string { return v.CreatedDate + v.DeploymentId })
}

func apigwv2DeploymentNotFound(w http.ResponseWriter, deploymentID string) {
	AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid Deployment identifier specified %s", deploymentID)
}

func handleAPIGWv2GetDeployment(w http.ResponseWriter, r *http.Request) {
	deploymentID := sim.PathParam(r, "deploymentId")
	d, ok := apigwv2Deployments.Get(apigwv2StoreKey(sim.PathParam(r, "apiId"), deploymentID))
	if !ok {
		apigwv2DeploymentNotFound(w, deploymentID)
		return
	}
	sim.WriteJSON(w, http.StatusOK, d)
}

func handleAPIGWv2DeleteDeployment(w http.ResponseWriter, r *http.Request) {
	apiID := sim.PathParam(r, "apiId")
	deploymentID := sim.PathParam(r, "deploymentId")
	key := apigwv2StoreKey(apiID, deploymentID)
	if _, ok := apigwv2Deployments.Get(key); !ok {
		apigwv2DeploymentNotFound(w, deploymentID)
		return
	}
	for _, s := range apigwv2Stages.List() {
		if s.ApiId == apiID && s.DeploymentId == deploymentID {
			apigwv2BadRequest(w, "Active stages pointing to this deployment must be moved or deleted")
			return
		}
	}
	apigwv2Deployments.Delete(key)
	apigwv2DeployedApis.Delete(key)
	w.WriteHeader(http.StatusNoContent)
}
