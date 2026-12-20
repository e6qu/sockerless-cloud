package main

import (
	"errors"
	"net/http"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
)

var errAPIGWv2EmptyBody = errors.New("the OpenAPI definition body is required")

func apigwv2Now() string { return time.Now().UTC().Format(time.RFC3339) }

// restJson1 serializes members in lowerCamelCase; list wrappers use `items`.

// Keyed by `<apiId>/<integrationId>/<responseId>`.
type APIGWv2IntegrationResponse struct {
	IntegrationResponseId       string            `json:"integrationResponseId"`
	ApiId                       string            `json:"-"`
	IntegrationId               string            `json:"-"`
	IntegrationResponseKey      string            `json:"integrationResponseKey"`
	ContentHandlingStrategy     string            `json:"contentHandlingStrategy,omitempty"`
	ResponseParameters          map[string]string `json:"responseParameters,omitempty"`
	ResponseTemplates           map[string]string `json:"responseTemplates,omitempty"`
	TemplateSelectionExpression string            `json:"templateSelectionExpression,omitempty"`
}

// Keyed by `<apiId>/<routeId>/<responseId>`.
type APIGWv2RouteResponse struct {
	RouteResponseId          string                            `json:"routeResponseId"`
	ApiId                    string                            `json:"-"`
	RouteId                  string                            `json:"-"`
	RouteResponseKey         string                            `json:"routeResponseKey"`
	ModelSelectionExpression string                            `json:"modelSelectionExpression,omitempty"`
	ResponseModels           map[string]string                 `json:"responseModels,omitempty"`
	ResponseParameters       map[string]APIGWv2ParamConstraint `json:"responseParameters,omitempty"`
}

type APIGWv2ParamConstraint struct {
	Required bool `json:"required"`
}

var (
	apigwv2IntegrationResponses sim.Store[APIGWv2IntegrationResponse]
	apigwv2RouteResponses       sim.Store[APIGWv2RouteResponse]
)

func registerAPIGatewayV2Extras(srv *sim.Server) {
	apigwv2IntegrationResponses = sim.MakeStore[APIGWv2IntegrationResponse](srv.DB(), "apigwv2_integration_responses")
	apigwv2RouteResponses = sim.MakeStore[APIGWv2RouteResponse](srv.DB(), "apigwv2_route_responses")

	mux := srv
	apiResource := cloudTrailRESTResource("AWS::ApiGatewayV2::Api", "apiId")

	mux.HandleFunc("POST /v2/apis/{apiId}/integrations/{integrationId}/integrationresponses", cloudTrailRecordedREST("CreateIntegrationResponse", "apigateway.amazonaws.com", apiResource, handleAPIGWv2CreateIntegrationResponse))
	mux.HandleFunc("GET /v2/apis/{apiId}/integrations/{integrationId}/integrationresponses", cloudTrailRecordedREST("GetIntegrationResponses", "apigateway.amazonaws.com", apiResource, handleAPIGWv2ListIntegrationResponses))
	mux.HandleFunc("GET /v2/apis/{apiId}/integrations/{integrationId}/integrationresponses/{integrationResponseId}", cloudTrailRecordedREST("GetIntegrationResponse", "apigateway.amazonaws.com", apiResource, handleAPIGWv2GetIntegrationResponse))
	mux.HandleFunc("PATCH /v2/apis/{apiId}/integrations/{integrationId}/integrationresponses/{integrationResponseId}", cloudTrailRecordedREST("UpdateIntegrationResponse", "apigateway.amazonaws.com", apiResource, handleAPIGWv2UpdateIntegrationResponse))
	mux.HandleFunc("DELETE /v2/apis/{apiId}/integrations/{integrationId}/integrationresponses/{integrationResponseId}", cloudTrailRecordedREST("DeleteIntegrationResponse", "apigateway.amazonaws.com", apiResource, handleAPIGWv2DeleteIntegrationResponse))

	mux.HandleFunc("POST /v2/apis/{apiId}/routes/{routeId}/routeresponses", cloudTrailRecordedREST("CreateRouteResponse", "apigateway.amazonaws.com", apiResource, handleAPIGWv2CreateRouteResponse))
	mux.HandleFunc("GET /v2/apis/{apiId}/routes/{routeId}/routeresponses", cloudTrailRecordedREST("GetRouteResponses", "apigateway.amazonaws.com", apiResource, handleAPIGWv2ListRouteResponses))
	mux.HandleFunc("GET /v2/apis/{apiId}/routes/{routeId}/routeresponses/{routeResponseId}", cloudTrailRecordedREST("GetRouteResponse", "apigateway.amazonaws.com", apiResource, handleAPIGWv2GetRouteResponse))
	mux.HandleFunc("PATCH /v2/apis/{apiId}/routes/{routeId}/routeresponses/{routeResponseId}", cloudTrailRecordedREST("UpdateRouteResponse", "apigateway.amazonaws.com", apiResource, handleAPIGWv2UpdateRouteResponse))
	mux.HandleFunc("DELETE /v2/apis/{apiId}/routes/{routeId}/routeresponses/{routeResponseId}", cloudTrailRecordedREST("DeleteRouteResponse", "apigateway.amazonaws.com", apiResource, handleAPIGWv2DeleteRouteResponse))

	mux.HandleFunc("GET /v2/apis/{apiId}/models/{modelId}/template", cloudTrailRecordedREST("GetModelTemplate", "apigateway.amazonaws.com", apiResource, handleAPIGWv2GetModelTemplate))

	mux.HandleFunc("PUT /v2/apis", cloudTrailRecordedREST("ImportApi", "apigateway.amazonaws.com", nil, handleAPIGWv2ImportApi))
	mux.HandleFunc("PUT /v2/apis/{apiId}", cloudTrailRecordedREST("ReimportApi", "apigateway.amazonaws.com", apiResource, handleAPIGWv2ReimportApi))
	mux.HandleFunc("GET /v2/apis/{apiId}/exports/{specification}", cloudTrailRecordedREST("ExportApi", "apigateway.amazonaws.com", apiResource, handleAPIGWv2ExportApi))

	mux.HandleFunc("GET /v2/tags/{resourceArn}", cloudTrailRecordedREST("GetTags", "apigateway.amazonaws.com", nil, handleAPIGWv2GetTags))

	mux.HandleFunc("DELETE /v2/apis/{apiId}/stages/{stageName}/accesslogsettings", cloudTrailRecordedREST("DeleteAccessLogSettings", "apigateway.amazonaws.com", apiResource, handleAPIGWv2DeleteAccessLogSettings))
	mux.HandleFunc("DELETE /v2/apis/{apiId}/cors", cloudTrailRecordedREST("DeleteCorsConfiguration", "apigateway.amazonaws.com", apiResource, handleAPIGWv2DeleteCorsConfiguration))
	mux.HandleFunc("DELETE /v2/apis/{apiId}/routes/{routeId}/requestparameters/{requestParameterKey}", cloudTrailRecordedREST("DeleteRouteRequestParameter", "apigateway.amazonaws.com", apiResource, handleAPIGWv2DeleteRouteRequestParameter))
	mux.HandleFunc("DELETE /v2/apis/{apiId}/stages/{stageName}/routesettings/{routeKey}", cloudTrailRecordedREST("DeleteRouteSettings", "apigateway.amazonaws.com", apiResource, handleAPIGWv2DeleteRouteSettings))
}

func apigwv2IntegrationResponseKey(apiId, integrationId, responseId string) string {
	return apiId + "/" + integrationId + "/" + responseId
}

func apigwv2RouteResponseKey(apiId, routeId, responseId string) string {
	return apiId + "/" + routeId + "/" + responseId
}

func handleAPIGWv2CreateIntegrationResponse(w http.ResponseWriter, r *http.Request) {
	apiId := sim.PathParam(r, "apiId")
	integrationId := sim.PathParam(r, "integrationId")
	if _, ok := apigwv2Integrations.Get(apigwv2StoreKey(apiId, integrationId)); !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound,
			"Invalid Integration identifier specified %s", integrationId)
		return
	}
	var req struct {
		IntegrationResponseKey      string            `json:"IntegrationResponseKey"`
		ContentHandlingStrategy     string            `json:"ContentHandlingStrategy"`
		ResponseParameters          map[string]string `json:"ResponseParameters"`
		ResponseTemplates           map[string]string `json:"ResponseTemplates"`
		TemplateSelectionExpression string            `json:"TemplateSelectionExpression"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "BadRequestException", err.Error(), http.StatusBadRequest)
		return
	}
	if req.IntegrationResponseKey == "" {
		AWSError(w, "BadRequestException", "IntegrationResponseKey is required", http.StatusBadRequest)
		return
	}
	ir := APIGWv2IntegrationResponse{
		IntegrationResponseId:       apigwRandomLower(10),
		ApiId:                       apiId,
		IntegrationId:               integrationId,
		IntegrationResponseKey:      req.IntegrationResponseKey,
		ContentHandlingStrategy:     req.ContentHandlingStrategy,
		ResponseParameters:          req.ResponseParameters,
		ResponseTemplates:           req.ResponseTemplates,
		TemplateSelectionExpression: req.TemplateSelectionExpression,
	}
	apigwv2IntegrationResponses.Put(apigwv2IntegrationResponseKey(apiId, integrationId, ir.IntegrationResponseId), ir)
	apigwv2Changed(apiId)
	sim.WriteJSON(w, http.StatusCreated, ir)
}

func handleAPIGWv2ListIntegrationResponses(w http.ResponseWriter, r *http.Request) {
	apigwv2ListChildren(w, r, apigwv2Integrations, "integrationId", "Integration", apigwv2IntegrationResponses, func(c APIGWv2IntegrationResponse) (string, string) { return c.ApiId, c.IntegrationId })
}

func handleAPIGWv2GetIntegrationResponse(w http.ResponseWriter, r *http.Request) {
	apiId := sim.PathParam(r, "apiId")
	integrationId := sim.PathParam(r, "integrationId")
	responseId := sim.PathParam(r, "integrationResponseId")
	ir, ok := apigwv2IntegrationResponses.Get(apigwv2IntegrationResponseKey(apiId, integrationId, responseId))
	if !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound,
			"Invalid IntegrationResponse identifier specified %s", responseId)
		return
	}
	sim.WriteJSON(w, http.StatusOK, ir)
}

func handleAPIGWv2UpdateIntegrationResponse(w http.ResponseWriter, r *http.Request) {
	apiId := sim.PathParam(r, "apiId")
	integrationId := sim.PathParam(r, "integrationId")
	responseId := sim.PathParam(r, "integrationResponseId")
	key := apigwv2IntegrationResponseKey(apiId, integrationId, responseId)
	ir, ok := apigwv2IntegrationResponses.Get(key)
	if !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound,
			"Invalid IntegrationResponse identifier specified %s", responseId)
		return
	}
	// Pointer fields tell absent from empty.
	var req struct {
		IntegrationResponseKey      *string           `json:"IntegrationResponseKey"`
		ContentHandlingStrategy     *string           `json:"ContentHandlingStrategy"`
		ResponseParameters          map[string]string `json:"ResponseParameters"`
		ResponseTemplates           map[string]string `json:"ResponseTemplates"`
		TemplateSelectionExpression *string           `json:"TemplateSelectionExpression"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "BadRequestException", err.Error(), http.StatusBadRequest)
		return
	}
	if req.IntegrationResponseKey != nil {
		ir.IntegrationResponseKey = *req.IntegrationResponseKey
	}
	if req.ContentHandlingStrategy != nil {
		ir.ContentHandlingStrategy = *req.ContentHandlingStrategy
	}
	if req.ResponseParameters != nil {
		ir.ResponseParameters = req.ResponseParameters
	}
	if req.ResponseTemplates != nil {
		ir.ResponseTemplates = req.ResponseTemplates
	}
	if req.TemplateSelectionExpression != nil {
		ir.TemplateSelectionExpression = *req.TemplateSelectionExpression
	}
	apigwv2IntegrationResponses.Put(key, ir)
	apigwv2Changed(apiId)
	sim.WriteJSON(w, http.StatusOK, ir)
}

func handleAPIGWv2DeleteIntegrationResponse(w http.ResponseWriter, r *http.Request) {
	apiId := sim.PathParam(r, "apiId")
	integrationId := sim.PathParam(r, "integrationId")
	responseId := sim.PathParam(r, "integrationResponseId")
	if !apigwv2IntegrationResponses.Delete(apigwv2IntegrationResponseKey(apiId, integrationId, responseId)) {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound,
			"Invalid IntegrationResponse identifier specified %s", responseId)
		return
	}
	apigwv2Changed(apiId)
	w.WriteHeader(http.StatusNoContent)
}

func handleAPIGWv2CreateRouteResponse(w http.ResponseWriter, r *http.Request) {
	apiId := sim.PathParam(r, "apiId")
	routeId := sim.PathParam(r, "routeId")
	if _, ok := apigwv2Routes.Get(apigwv2StoreKey(apiId, routeId)); !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound,
			"Invalid Route identifier specified %s", routeId)
		return
	}
	var req struct {
		RouteResponseKey         string                            `json:"RouteResponseKey"`
		ModelSelectionExpression string                            `json:"ModelSelectionExpression"`
		ResponseModels           map[string]string                 `json:"ResponseModels"`
		ResponseParameters       map[string]APIGWv2ParamConstraint `json:"ResponseParameters"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "BadRequestException", err.Error(), http.StatusBadRequest)
		return
	}
	if req.RouteResponseKey == "" {
		AWSError(w, "BadRequestException", "RouteResponseKey is required", http.StatusBadRequest)
		return
	}
	rr := APIGWv2RouteResponse{
		RouteResponseId:          apigwRandomLower(10),
		ApiId:                    apiId,
		RouteId:                  routeId,
		RouteResponseKey:         req.RouteResponseKey,
		ModelSelectionExpression: req.ModelSelectionExpression,
		ResponseModels:           req.ResponseModels,
		ResponseParameters:       req.ResponseParameters,
	}
	apigwv2RouteResponses.Put(apigwv2RouteResponseKey(apiId, routeId, rr.RouteResponseId), rr)
	apigwv2Changed(apiId)
	sim.WriteJSON(w, http.StatusCreated, rr)
}

func handleAPIGWv2ListRouteResponses(w http.ResponseWriter, r *http.Request) {
	apigwv2ListChildren(w, r, apigwv2Routes, "routeId", "Route", apigwv2RouteResponses, func(c APIGWv2RouteResponse) (string, string) { return c.ApiId, c.RouteId })
}

func handleAPIGWv2GetRouteResponse(w http.ResponseWriter, r *http.Request) {
	apiId := sim.PathParam(r, "apiId")
	routeId := sim.PathParam(r, "routeId")
	responseId := sim.PathParam(r, "routeResponseId")
	rr, ok := apigwv2RouteResponses.Get(apigwv2RouteResponseKey(apiId, routeId, responseId))
	if !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound,
			"Invalid RouteResponse identifier specified %s", responseId)
		return
	}
	sim.WriteJSON(w, http.StatusOK, rr)
}

func handleAPIGWv2UpdateRouteResponse(w http.ResponseWriter, r *http.Request) {
	apiId := sim.PathParam(r, "apiId")
	routeId := sim.PathParam(r, "routeId")
	responseId := sim.PathParam(r, "routeResponseId")
	key := apigwv2RouteResponseKey(apiId, routeId, responseId)
	rr, ok := apigwv2RouteResponses.Get(key)
	if !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound,
			"Invalid RouteResponse identifier specified %s", responseId)
		return
	}
	var req struct {
		RouteResponseKey         *string                           `json:"RouteResponseKey"`
		ModelSelectionExpression *string                           `json:"ModelSelectionExpression"`
		ResponseModels           map[string]string                 `json:"ResponseModels"`
		ResponseParameters       map[string]APIGWv2ParamConstraint `json:"ResponseParameters"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "BadRequestException", err.Error(), http.StatusBadRequest)
		return
	}
	if req.RouteResponseKey != nil {
		rr.RouteResponseKey = *req.RouteResponseKey
	}
	if req.ModelSelectionExpression != nil {
		rr.ModelSelectionExpression = *req.ModelSelectionExpression
	}
	if req.ResponseModels != nil {
		rr.ResponseModels = req.ResponseModels
	}
	if req.ResponseParameters != nil {
		rr.ResponseParameters = req.ResponseParameters
	}
	apigwv2RouteResponses.Put(key, rr)
	apigwv2Changed(apiId)
	sim.WriteJSON(w, http.StatusOK, rr)
}

func handleAPIGWv2DeleteRouteResponse(w http.ResponseWriter, r *http.Request) {
	apiId := sim.PathParam(r, "apiId")
	routeId := sim.PathParam(r, "routeId")
	responseId := sim.PathParam(r, "routeResponseId")
	if !apigwv2RouteResponses.Delete(apigwv2RouteResponseKey(apiId, routeId, responseId)) {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound,
			"Invalid RouteResponse identifier specified %s", responseId)
		return
	}
	apigwv2Changed(apiId)
	w.WriteHeader(http.StatusNoContent)
}

func handleAPIGWv2GetModelTemplate(w http.ResponseWriter, r *http.Request) {
	apiId := sim.PathParam(r, "apiId")
	modelId := sim.PathParam(r, "modelId")
	m, ok := apigwv2Models.Get(apigwv2StoreKey(apiId, modelId))
	if !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound,
			"Invalid Model identifier specified %s", modelId)
		return
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{"value": m.Schema})
}

// apigwv2ListChildren lists an API's children of the parent the path names, refusing a parent the API lacks.
func apigwv2ListChildren[P, C any](w http.ResponseWriter, r *http.Request, parents sim.Store[P], parentParam, parentKind string, children sim.Store[C], parentOf func(C) (apiID, parentID string)) {
	apiId := sim.PathParam(r, "apiId")
	parentID := sim.PathParam(r, parentParam)
	if _, ok := parents.Get(apigwv2StoreKey(apiId, parentID)); !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound,
			"Invalid %s identifier specified %s", parentKind, parentID)
		return
	}
	out := []C{}
	for _, c := range children.List() {
		if a, p := parentOf(c); a == apiId && p == parentID {
			out = append(out, c)
		}
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{"items": out})
}
