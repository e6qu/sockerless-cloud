package main

import (
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
)

// Amazon API Gateway REST APIs speak restJson1 under /restapis.

type APIGWRestApi struct {
	Id                        string                      `json:"id"`
	Name                      string                      `json:"name"`
	Description               string                      `json:"description,omitempty"`
	CreatedDate               int64                       `json:"createdDate"`
	Version                   string                      `json:"version,omitempty"`
	Warnings                  []string                    `json:"warnings,omitempty"`
	BinaryMediaTypes          []string                    `json:"binaryMediaTypes,omitempty"`
	MinimumCompressionSize    *int                        `json:"minimumCompressionSize,omitempty"`
	ApiKeySource              string                      `json:"apiKeySource,omitempty"`
	EndpointConfiguration     *APIGWEndpointConfiguration `json:"endpointConfiguration,omitempty"`
	Policy                    string                      `json:"policy,omitempty"`
	DisableExecuteApiEndpoint bool                        `json:"disableExecuteApiEndpoint"`
	SecurityPolicy            string                      `json:"securityPolicy,omitempty"`
	EndpointAccessMode        string                      `json:"endpointAccessMode,omitempty"`
	ApiStatusMessage          string                      `json:"apiStatusMessage,omitempty"`
	// A client waits for AVAILABLE before deploying and treats an absent status
	// as unknown. The simulator's API is usable once created, so it reports
	// AVAILABLE from creation on.
	ApiStatus      string            `json:"apiStatus,omitempty"`
	RootResourceId string            `json:"rootResourceId,omitempty"`
	Tags           map[string]string `json:"tags,omitempty"`
}

const apigwStatusAvailable = "AVAILABLE"

type APIGWResource struct {
	Id        string `json:"id"`
	RestApiId string `json:"-"`
	ParentId  string `json:"parentId,omitempty"`
	PathPart  string `json:"pathPart,omitempty"`
	Path      string `json:"path"`
	// GetResources and GetResource fill this on the way out; the store never
	// holds it.
	ResourceMethods map[string]any `json:"resourceMethods,omitempty"`
}

type APIGWMethod struct {
	HttpMethod          string                         `json:"httpMethod"`
	ResourceId          string                         `json:"-"`
	RestApiId           string                         `json:"-"`
	AuthorizationType   string                         `json:"authorizationType,omitempty"`
	AuthorizerId        string                         `json:"authorizerId,omitempty"`
	ApiKeyRequired      bool                           `json:"apiKeyRequired"`
	RequestValidatorId  string                         `json:"requestValidatorId,omitempty"`
	OperationName       string                         `json:"operationName,omitempty"`
	RequestParameters   map[string]bool                `json:"requestParameters,omitempty"`
	RequestModels       map[string]string              `json:"requestModels,omitempty"`
	AuthorizationScopes []string                       `json:"authorizationScopes,omitempty"`
	MethodResponses     map[string]APIGWMethodResponse `json:"methodResponses,omitempty"`
	MethodIntegration   *APIGWIntegration              `json:"methodIntegration,omitempty"`
}

type APIGWTlsConfig struct {
	InsecureSkipVerification bool `json:"insecureSkipVerification"`
}

type APIGWIntegration struct {
	HttpMethod            string                              `json:"-"`
	ResourceId            string                              `json:"-"`
	RestApiId             string                              `json:"-"`
	Type                  string                              `json:"type"`
	Uri                   string                              `json:"uri,omitempty"`
	IntegrationHttpMethod string                              `json:"httpMethod,omitempty"`
	ConnectionType        string                              `json:"connectionType,omitempty"`
	ConnectionId          string                              `json:"connectionId,omitempty"`
	Credentials           string                              `json:"credentials,omitempty"`
	RequestTemplates      map[string]string                   `json:"requestTemplates,omitempty"`
	RequestParameters     map[string]string                   `json:"requestParameters,omitempty"`
	CacheNamespace        string                              `json:"cacheNamespace,omitempty"`
	CacheKeyParameters    []string                            `json:"cacheKeyParameters"`
	TimeoutInMillis       int                                 `json:"timeoutInMillis,omitempty"`
	PassthroughBehavior   string                              `json:"passthroughBehavior,omitempty"`
	ContentHandling       string                              `json:"contentHandling,omitempty"`
	TlsConfig             *APIGWTlsConfig                     `json:"tlsConfig,omitempty"`
	ResponseTransferMode  string                              `json:"responseTransferMode,omitempty"`
	IntegrationTarget     string                              `json:"integrationTarget,omitempty"`
	IntegrationResponses  map[string]APIGWIntegrationResponse `json:"integrationResponses,omitempty"`
}

// Keyed by `<restApiId>/<resourceId>/<httpMethod>/<statusCode>`.
type APIGWMethodResponse struct {
	StatusCode         string            `json:"statusCode"`
	ResponseModels     map[string]string `json:"responseModels,omitempty"`
	ResponseParameters map[string]bool   `json:"responseParameters,omitempty"`
}

// Keyed like APIGWMethodResponse.
type APIGWIntegrationResponse struct {
	StatusCode         string            `json:"statusCode"`
	SelectionPattern   string            `json:"selectionPattern,omitempty"`
	ResponseTemplates  map[string]string `json:"responseTemplates,omitempty"`
	ResponseParameters map[string]string `json:"responseParameters,omitempty"`
	ContentHandling    string            `json:"contentHandling,omitempty"`
}

type APIGWDeployment struct {
	Id          string `json:"id"`
	RestApiId   string `json:"-"`
	Description string `json:"description,omitempty"`
	CreatedDate int64  `json:"createdDate"`
	// GetDeployment fills this under embed=apisummary; the store never holds it.
	ApiSummary map[string]map[string]APIGWMethodSnapshot `json:"apiSummary,omitempty"`
}

type APIGWApiKey struct {
	Id              string            `json:"id"`
	Value           string            `json:"value,omitempty"`
	Name            string            `json:"name,omitempty"`
	CustomerId      string            `json:"customerId,omitempty"`
	Description     string            `json:"description,omitempty"`
	Enabled         bool              `json:"enabled"`
	CreatedDate     int64             `json:"createdDate"`
	LastUpdatedDate int64             `json:"lastUpdatedDate"`
	StageKeys       []string          `json:"stageKeys,omitempty"`
	Tags            map[string]string `json:"tags,omitempty"`
}

type APIGWThrottleSettings struct {
	BurstLimit int     `json:"burstLimit,omitempty"`
	RateLimit  float64 `json:"rateLimit,omitempty"`
}

type APIGWQuotaSettings struct {
	Limit  int    `json:"limit,omitempty"`
	Offset int    `json:"offset,omitempty"`
	Period string `json:"period,omitempty"`
}

type APIGWApiStage struct {
	ApiId    string                           `json:"apiId,omitempty"`
	Stage    string                           `json:"stage,omitempty"`
	Throttle map[string]APIGWThrottleSettings `json:"throttle,omitempty"`
}

type APIGWUsagePlan struct {
	Id          string                 `json:"id"`
	Name        string                 `json:"name,omitempty"`
	Description string                 `json:"description,omitempty"`
	ApiStages   []APIGWApiStage        `json:"apiStages,omitempty"`
	Throttle    *APIGWThrottleSettings `json:"throttle,omitempty"`
	Quota       *APIGWQuotaSettings    `json:"quota,omitempty"`
	ProductCode string                 `json:"productCode,omitempty"`
	Tags        map[string]string      `json:"tags,omitempty"`
	// Created marks the quota's initial period, the one its offset reduces.
	Created int64 `json:"-"`
}

// Keyed by `<usagePlanId>/<keyId>`.
type APIGWUsagePlanKey struct {
	Id          string `json:"id"`
	Type        string `json:"type,omitempty"`
	Value       string `json:"value,omitempty"`
	Name        string `json:"name,omitempty"`
	UsagePlanId string `json:"-"`
}

// Keyed by `<restApiId>/<name>`.
type APIGWModel struct {
	Id          string `json:"id"`
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	Schema      string `json:"schema,omitempty"`
	ContentType string `json:"contentType,omitempty"`
	RestApiId   string `json:"-"`
}

// Keyed by `<restApiId>/<id>`.
type APIGWRequestValidator struct {
	Id                        string `json:"id"`
	Name                      string `json:"name,omitempty"`
	ValidateRequestBody       bool   `json:"validateRequestBody,omitempty"`
	ValidateRequestParameters bool   `json:"validateRequestParameters,omitempty"`
	RestApiId                 string `json:"-"`
}

// Keyed by `<restApiId>/<id>`.
type APIGWAuthorizer struct {
	Id                           string   `json:"id"`
	Name                         string   `json:"name,omitempty"`
	Type                         string   `json:"type,omitempty"`
	ProviderARNs                 []string `json:"providerARNs,omitempty"`
	AuthType                     string   `json:"authType,omitempty"`
	AuthorizerUri                string   `json:"authorizerUri,omitempty"`
	AuthorizerCredentials        string   `json:"authorizerCredentials,omitempty"`
	IdentitySource               string   `json:"identitySource,omitempty"`
	IdentityValidationExpression string   `json:"identityValidationExpression,omitempty"`
	AuthorizerResultTtlInSeconds *int     `json:"authorizerResultTtlInSeconds,omitempty"`
	RestApiId                    string   `json:"-"`
}

var (
	apigwRestApis             sim.Store[APIGWRestApi]
	apigwResources            sim.Store[APIGWResource]
	apigwMethods              sim.Store[APIGWMethod]
	apigwIntegrations         sim.Store[APIGWIntegration]
	apigwDeployments          sim.Store[APIGWDeployment]
	apigwStages               sim.Store[APIGWStage]
	apigwMethodResponses      sim.Store[APIGWMethodResponse]
	apigwIntegrationResponses sim.Store[APIGWIntegrationResponse]
	apigwApiKeys              sim.Store[APIGWApiKey]
	apigwUsagePlans           sim.Store[APIGWUsagePlan]
	apigwUsagePlanKeys        sim.Store[APIGWUsagePlanKey]
	apigwModels               sim.Store[APIGWModel]
	apigwRequestValidators    sim.Store[APIGWRequestValidator]
	apigwAuthorizers          sim.Store[APIGWAuthorizer]
)

func registerAPIGateway(srv *sim.Server) {
	apigwRestApis = sim.MakeStore[APIGWRestApi](srv.DB(), "apigw_restapis")
	apigwResources = sim.MakeStore[APIGWResource](srv.DB(), "apigw_resources")
	apigwMethods = sim.MakeStore[APIGWMethod](srv.DB(), "apigw_methods")
	apigwIntegrations = sim.MakeStore[APIGWIntegration](srv.DB(), "apigw_integrations")
	apigwDeployments = sim.MakeStore[APIGWDeployment](srv.DB(), "apigw_deployments")
	apigwDeployedApis = sim.MakeStore[apigwDeployedApi](srv.DB(), "apigw_deployed_apis")
	apigwStages = sim.MakeStore[APIGWStage](srv.DB(), "apigw_stages")
	apigwMethodResponses = sim.MakeStore[APIGWMethodResponse](srv.DB(), "apigw_method_responses")
	apigwIntegrationResponses = sim.MakeStore[APIGWIntegrationResponse](srv.DB(), "apigw_integration_responses")
	apigwApiKeys = sim.MakeStore[APIGWApiKey](srv.DB(), "apigw_apikeys")
	apigwUsagePlans = sim.MakeStore[APIGWUsagePlan](srv.DB(), "apigw_usageplans")
	apigwUsagePlanKeys = sim.MakeStore[APIGWUsagePlanKey](srv.DB(), "apigw_usageplan_keys")
	apigwModels = sim.MakeStore[APIGWModel](srv.DB(), "apigw_models")
	apigwRequestValidators = sim.MakeStore[APIGWRequestValidator](srv.DB(), "apigw_request_validators")
	apigwAuthorizers = sim.MakeStore[APIGWAuthorizer](srv.DB(), "apigw_authorizers")

	mux := srv
	apiResource := cloudTrailRESTResource("AWS::ApiGateway::RestApi", "restApiId")
	mux.HandleFunc("POST /restapis", cloudTrailRecordedREST("CreateRestApi", "apigateway.amazonaws.com", nil, apigwValidated("CreateRestApi", handleAPIGWCreateRestApi)))
	mux.HandleFunc("GET /restapis", cloudTrailRecordedREST("GetRestApis", "apigateway.amazonaws.com", nil, handleAPIGWListRestApis))
	mux.HandleFunc("GET /restapis/{restApiId}", cloudTrailRecordedREST("GetRestApi", "apigateway.amazonaws.com", apiResource, handleAPIGWGetRestApi))
	mux.HandleFunc("DELETE /restapis/{restApiId}", cloudTrailRecordedREST("DeleteRestApi", "apigateway.amazonaws.com", apiResource, handleAPIGWDeleteRestApi))
	mux.HandleFunc("POST /restapis/{restApiId}/resources/{parentId}", cloudTrailRecordedREST("CreateResource", "apigateway.amazonaws.com", apiResource, handleAPIGWCreateResource))
	mux.HandleFunc("GET /restapis/{restApiId}/resources", cloudTrailRecordedREST("GetResources", "apigateway.amazonaws.com", apiResource, handleAPIGWListResources))
	mux.HandleFunc("GET /restapis/{restApiId}/resources/{resourceId}", cloudTrailRecordedREST("GetResource", "apigateway.amazonaws.com", apiResource, handleAPIGWGetResource))
	mux.HandleFunc("DELETE /restapis/{restApiId}/resources/{resourceId}", cloudTrailRecordedREST("DeleteResource", "apigateway.amazonaws.com", apiResource, handleAPIGWDeleteResource))
	mux.HandleFunc("PUT /restapis/{restApiId}/resources/{resourceId}/methods/{httpMethod}", cloudTrailRecordedREST("PutMethod", "apigateway.amazonaws.com", apiResource, handleAPIGWPutMethod))
	mux.HandleFunc("GET /restapis/{restApiId}/resources/{resourceId}/methods/{httpMethod}", cloudTrailRecordedREST("GetMethod", "apigateway.amazonaws.com", apiResource, handleAPIGWGetMethod))
	mux.HandleFunc("DELETE /restapis/{restApiId}/resources/{resourceId}/methods/{httpMethod}", cloudTrailRecordedREST("DeleteMethod", "apigateway.amazonaws.com", apiResource, handleAPIGWDeleteMethod))
	mux.HandleFunc("PUT /restapis/{restApiId}/resources/{resourceId}/methods/{httpMethod}/integration", cloudTrailRecordedREST("PutIntegration", "apigateway.amazonaws.com", apiResource, apigwValidated("PutIntegration", handleAPIGWPutIntegration)))
	mux.HandleFunc("GET /restapis/{restApiId}/resources/{resourceId}/methods/{httpMethod}/integration", cloudTrailRecordedREST("GetIntegration", "apigateway.amazonaws.com", apiResource, handleAPIGWGetIntegration))
	mux.HandleFunc("DELETE /restapis/{restApiId}/resources/{resourceId}/methods/{httpMethod}/integration", cloudTrailRecordedREST("DeleteIntegration", "apigateway.amazonaws.com", apiResource, handleAPIGWDeleteIntegration))
	mux.HandleFunc("POST /restapis/{restApiId}/deployments", cloudTrailRecordedREST("CreateDeployment", "apigateway.amazonaws.com", apiResource, handleAPIGWCreateDeployment))
	mux.HandleFunc("GET /restapis/{restApiId}/deployments", cloudTrailRecordedREST("GetDeployments", "apigateway.amazonaws.com", apiResource, handleAPIGWListDeployments))
	mux.HandleFunc("GET /restapis/{restApiId}/deployments/{deploymentId}", cloudTrailRecordedREST("GetDeployment", "apigateway.amazonaws.com", apiResource, handleAPIGWGetDeployment))
	mux.HandleFunc("DELETE /restapis/{restApiId}/deployments/{deploymentId}", cloudTrailRecordedREST("DeleteDeployment", "apigateway.amazonaws.com", apiResource, handleAPIGWDeleteDeployment))
	mux.HandleFunc("POST /restapis/{restApiId}/stages", cloudTrailRecordedREST("CreateStage", "apigateway.amazonaws.com", apiResource, handleAPIGWCreateStage))
	mux.HandleFunc("GET /restapis/{restApiId}/stages", cloudTrailRecordedREST("GetStages", "apigateway.amazonaws.com", apiResource, handleAPIGWListStages))
	mux.HandleFunc("GET /restapis/{restApiId}/stages/{stageName}", cloudTrailRecordedREST("GetStage", "apigateway.amazonaws.com", apiResource, handleAPIGWGetStage))
	mux.HandleFunc("DELETE /restapis/{restApiId}/stages/{stageName}", cloudTrailRecordedREST("DeleteStage", "apigateway.amazonaws.com", apiResource, handleAPIGWDeleteStage))

	// terraform-provider-aws reads method and integration responses on every
	// plan.
	mux.HandleFunc("PUT /restapis/{restApiId}/resources/{resourceId}/methods/{httpMethod}/responses/{statusCode}", cloudTrailRecordedREST("PutMethodResponse", "apigateway.amazonaws.com", apiResource, apigwValidated("PutMethodResponse", handleAPIGWPutMethodResponse)))
	mux.HandleFunc("GET /restapis/{restApiId}/resources/{resourceId}/methods/{httpMethod}/responses/{statusCode}", cloudTrailRecordedREST("GetMethodResponse", "apigateway.amazonaws.com", apiResource, apigwValidated("GetMethodResponse", handleAPIGWGetMethodResponse)))
	mux.HandleFunc("DELETE /restapis/{restApiId}/resources/{resourceId}/methods/{httpMethod}/responses/{statusCode}", cloudTrailRecordedREST("DeleteMethodResponse", "apigateway.amazonaws.com", apiResource, apigwValidated("DeleteMethodResponse", handleAPIGWDeleteMethodResponse)))
	mux.HandleFunc("PUT /restapis/{restApiId}/resources/{resourceId}/methods/{httpMethod}/integration/responses/{statusCode}", cloudTrailRecordedREST("PutIntegrationResponse", "apigateway.amazonaws.com", apiResource, apigwValidated("PutIntegrationResponse", handleAPIGWPutIntegrationResponse)))
	mux.HandleFunc("GET /restapis/{restApiId}/resources/{resourceId}/methods/{httpMethod}/integration/responses/{statusCode}", cloudTrailRecordedREST("GetIntegrationResponse", "apigateway.amazonaws.com", apiResource, apigwValidated("GetIntegrationResponse", handleAPIGWGetIntegrationResponse)))
	mux.HandleFunc("DELETE /restapis/{restApiId}/resources/{resourceId}/methods/{httpMethod}/integration/responses/{statusCode}", cloudTrailRecordedREST("DeleteIntegrationResponse", "apigateway.amazonaws.com", apiResource, apigwValidated("DeleteIntegrationResponse", handleAPIGWDeleteIntegrationResponse)))

	keyResource := cloudTrailRESTResource("AWS::ApiGateway::ApiKey", "apiKey")
	mux.HandleFunc("POST /apikeys", cloudTrailRecordedREST("CreateApiKey", "apigateway.amazonaws.com", nil, handleAPIGWCreateApiKey))
	mux.HandleFunc("GET /apikeys", cloudTrailRecordedREST("GetApiKeys", "apigateway.amazonaws.com", nil, handleAPIGWListApiKeys))
	mux.HandleFunc("GET /apikeys/{apiKey}", cloudTrailRecordedREST("GetApiKey", "apigateway.amazonaws.com", keyResource, handleAPIGWGetApiKey))
	mux.HandleFunc("PATCH /apikeys/{apiKey}", cloudTrailRecordedREST("UpdateApiKey", "apigateway.amazonaws.com", keyResource, apigwValidated("UpdateApiKey", handleAPIGWUpdateApiKey)))
	mux.HandleFunc("DELETE /apikeys/{apiKey}", cloudTrailRecordedREST("DeleteApiKey", "apigateway.amazonaws.com", keyResource, handleAPIGWDeleteApiKey))

	upResource := cloudTrailRESTResource("AWS::ApiGateway::UsagePlan", "usagePlanId")
	mux.HandleFunc("POST /usageplans", cloudTrailRecordedREST("CreateUsagePlan", "apigateway.amazonaws.com", nil, handleAPIGWCreateUsagePlan))
	mux.HandleFunc("GET /usageplans", cloudTrailRecordedREST("GetUsagePlans", "apigateway.amazonaws.com", nil, handleAPIGWListUsagePlans))
	mux.HandleFunc("GET /usageplans/{usagePlanId}", cloudTrailRecordedREST("GetUsagePlan", "apigateway.amazonaws.com", upResource, handleAPIGWGetUsagePlan))
	mux.HandleFunc("PATCH /usageplans/{usagePlanId}", cloudTrailRecordedREST("UpdateUsagePlan", "apigateway.amazonaws.com", upResource, apigwValidated("UpdateUsagePlan", handleAPIGWUpdateUsagePlan)))
	mux.HandleFunc("DELETE /usageplans/{usagePlanId}", cloudTrailRecordedREST("DeleteUsagePlan", "apigateway.amazonaws.com", upResource, handleAPIGWDeleteUsagePlan))
	mux.HandleFunc("POST /usageplans/{usagePlanId}/keys", cloudTrailRecordedREST("CreateUsagePlanKey", "apigateway.amazonaws.com", upResource, handleAPIGWCreateUsagePlanKey))
	mux.HandleFunc("GET /usageplans/{usagePlanId}/keys", cloudTrailRecordedREST("GetUsagePlanKeys", "apigateway.amazonaws.com", upResource, handleAPIGWListUsagePlanKeys))
	mux.HandleFunc("GET /usageplans/{usagePlanId}/keys/{keyId}", cloudTrailRecordedREST("GetUsagePlanKey", "apigateway.amazonaws.com", upResource, handleAPIGWGetUsagePlanKey))
	mux.HandleFunc("DELETE /usageplans/{usagePlanId}/keys/{keyId}", cloudTrailRecordedREST("DeleteUsagePlanKey", "apigateway.amazonaws.com", upResource, handleAPIGWDeleteUsagePlanKey))

	mux.HandleFunc("POST /restapis/{restApiId}/models", cloudTrailRecordedREST("CreateModel", "apigateway.amazonaws.com", apiResource, handleAPIGWCreateModel))
	mux.HandleFunc("GET /restapis/{restApiId}/models", cloudTrailRecordedREST("GetModels", "apigateway.amazonaws.com", apiResource, handleAPIGWListModels))
	mux.HandleFunc("GET /restapis/{restApiId}/models/{modelName}", cloudTrailRecordedREST("GetModel", "apigateway.amazonaws.com", apiResource, handleAPIGWGetModel))
	mux.HandleFunc("DELETE /restapis/{restApiId}/models/{modelName}", cloudTrailRecordedREST("DeleteModel", "apigateway.amazonaws.com", apiResource, handleAPIGWDeleteModel))
	mux.HandleFunc("POST /restapis/{restApiId}/requestvalidators", cloudTrailRecordedREST("CreateRequestValidator", "apigateway.amazonaws.com", apiResource, handleAPIGWCreateRequestValidator))
	mux.HandleFunc("GET /restapis/{restApiId}/requestvalidators", cloudTrailRecordedREST("GetRequestValidators", "apigateway.amazonaws.com", apiResource, handleAPIGWListRequestValidators))
	mux.HandleFunc("DELETE /restapis/{restApiId}/requestvalidators/{requestValidatorId}", cloudTrailRecordedREST("DeleteRequestValidator", "apigateway.amazonaws.com", apiResource, handleAPIGWDeleteRequestValidator))
	mux.HandleFunc("POST /restapis/{restApiId}/authorizers", cloudTrailRecordedREST("CreateAuthorizer", "apigateway.amazonaws.com", apiResource, handleAPIGWCreateAuthorizer))
	mux.HandleFunc("GET /restapis/{restApiId}/authorizers", cloudTrailRecordedREST("GetAuthorizers", "apigateway.amazonaws.com", apiResource, handleAPIGWListAuthorizers))
	mux.HandleFunc("GET /restapis/{restApiId}/authorizers/{authorizerId}", cloudTrailRecordedREST("GetAuthorizer", "apigateway.amazonaws.com", apiResource, handleAPIGWGetAuthorizer))
	mux.HandleFunc("DELETE /restapis/{restApiId}/authorizers/{authorizerId}", cloudTrailRecordedREST("DeleteAuthorizer", "apigateway.amazonaws.com", apiResource, handleAPIGWDeleteAuthorizer))

	registerAPIGatewayExtras(srv)
	registerAPIGatewayComplete(srv)
	registerAPIGatewayExecuteAPI(srv)
	registerAPIGatewayCustomDomains(srv)
	registerAPIGatewayDomains(srv)
	registerAPIGatewayV2Domains(srv)
}

func handleAPIGWListRestApis(w http.ResponseWriter, r *http.Request) {
	all := []APIGWRestApi{}
	for _, api := range apigwRestApis.List() {
		all = append(all, apigwRestApiOut(api))
	}
	apigwWritePage(w, r, all, func(a APIGWRestApi) string { return a.Id })
}

func handleAPIGWGetRestApi(w http.ResponseWriter, r *http.Request) {
	id := sim.PathParam(r, "restApiId")
	api, ok := apigwRestApis.Get(id)
	if !ok {
		apigwMissingApi(w, id)
		return
	}
	sim.WriteJSON(w, http.StatusOK, apigwRestApiOut(api))
}

func handleAPIGWCreateResource(w http.ResponseWriter, r *http.Request) {
	apiId := sim.PathParam(r, "restApiId")
	parentId := sim.PathParam(r, "parentId")
	if _, ok := apigwRestApis.Get(apiId); !ok {
		apigwMissingApi(w, apiId)
		return
	}
	var req struct {
		PathPart string `json:"pathPart"`
	}
	if !apigwReadJSON(w, r, &req) {
		return
	}
	parent, ok := apigwResources.Get(apiId + "/" + parentId)
	if !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid Resource identifier specified")
		return
	}
	if refusal := apigwPlaceResource(apiId, "", parent, req.PathPart); refusal != nil {
		AWSError(w, refusal.Code, refusal.Message, refusal.Status)
		return
	}
	res := APIGWResource{
		Id:        apigwChildID(),
		RestApiId: apiId,
		ParentId:  parentId,
		PathPart:  req.PathPart,
		Path:      apigwChildPath(parent.Path, req.PathPart),
	}
	apigwResources.Put(apiId+"/"+res.Id, res)
	sim.WriteJSON(w, http.StatusCreated, res)
}

func handleAPIGWCreateDeployment(w http.ResponseWriter, r *http.Request) {
	apiId := sim.PathParam(r, "restApiId")
	var req struct {
		Description         string            `json:"description"`
		StageName           string            `json:"stageName"`
		StageDescription    string            `json:"stageDescription"`
		CacheClusterEnabled *bool             `json:"cacheClusterEnabled"`
		CacheClusterSize    string            `json:"cacheClusterSize"`
		Variables           map[string]string `json:"variables"`
		TracingEnabled      *bool             `json:"tracingEnabled"`
		CanarySettings      *struct {
			PercentTraffic         float64           `json:"percentTraffic"`
			StageVariableOverrides map[string]string `json:"stageVariableOverrides"`
			UseStageCache          bool              `json:"useStageCache"`
		} `json:"canarySettings"`
	}
	if !apigwReadJSON(w, r, &req) {
		return
	}
	if _, ok := apigwRestApis.Get(apiId); !ok {
		apigwMissingApi(w, apiId)
		return
	}
	if req.CacheClusterSize != "" && !apigwCacheClusterSizes[req.CacheClusterSize] {
		AWSError(w, "BadRequestException", "Invalid cache cluster size specified: "+req.CacheClusterSize, http.StatusBadRequest)
		return
	}
	stageKey := apigwStageKey(apiId, req.StageName)
	stage, stageExists := apigwStages.Get(stageKey)
	if req.CanarySettings != nil && !stageExists {
		AWSError(w, "BadRequestException", "Invalid stage identifier specified: a canary deployment requires an existing stage", http.StatusBadRequest)
		return
	}
	api, _ := apigwRestApis.Get(apiId)
	if apigwPrivate(api) && strings.TrimSpace(api.Policy) == "" {
		AWSError(w, "BadRequestException", "Private REST API doesn't have a resource policy attached to it", http.StatusBadRequest)
		return
	}
	snap, refusal := apigwSnapshot(api)
	if refusal != "" {
		AWSError(w, "BadRequestException", refusal, http.StatusBadRequest)
		return
	}
	now := time.Now().Unix()
	d := APIGWDeployment{
		Id:          apigwChildID(),
		RestApiId:   apiId,
		Description: req.Description,
		CreatedDate: now,
	}
	apigwDeployments.Put(apigwDeploymentKey(apiId, d.Id), d)
	apigwDeployedApis.Put(apigwDeploymentKey(apiId, d.Id), snap)
	if req.StageName != "" {
		if !stageExists {
			stage = APIGWStage{StageName: req.StageName, RestApiId: apiId, CreatedDate: now}
		}
		if req.CanarySettings != nil {
			stage.CanarySettings = &APIGWCanarySettings{
				PercentTraffic:         req.CanarySettings.PercentTraffic,
				DeploymentId:           d.Id,
				StageVariableOverrides: req.CanarySettings.StageVariableOverrides,
				UseStageCache:          req.CanarySettings.UseStageCache,
			}
		} else {
			stage.DeploymentId = d.Id
		}
		if req.StageDescription != "" {
			stage.Description = req.StageDescription
		}
		for k, v := range req.Variables {
			if stage.Variables == nil {
				stage.Variables = map[string]string{}
			}
			stage.Variables[k] = v
		}
		if req.TracingEnabled != nil {
			stage.TracingEnabled = *req.TracingEnabled
		}
		prevSize := stage.CacheClusterSize
		if req.CacheClusterSize != "" {
			stage.CacheClusterSize = req.CacheClusterSize
		}
		cache := stage.CacheClusterEnabled
		if req.CacheClusterEnabled != nil {
			cache = *req.CacheClusterEnabled
		}
		settle := apigwSetCacheCluster(stageKey, &stage, cache, prevSize)
		stage.LastUpdatedDate = now
		apigwStages.Put(stageKey, stage)
		settle()
	}
	sim.WriteJSON(w, http.StatusCreated, d)
}

func handleAPIGWListDeployments(w http.ResponseWriter, r *http.Request) {
	apigwWriteApiPage(w, r, apigwDeployments, func(d APIGWDeployment) string { return d.Id })
}

func handleAPIGWGetDeployment(w http.ResponseWriter, r *http.Request) {
	apiId := sim.PathParam(r, "restApiId")
	deploymentId := sim.PathParam(r, "deploymentId")
	d, ok := apigwDeployments.Get(apigwDeploymentKey(apiId, deploymentId))
	if !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid Deployment identifier specified")
		return
	}
	if slices.ContainsFunc(r.URL.Query()["embed"], func(v string) bool { return slices.Contains(strings.Split(v, ","), "apisummary") }) {
		if snap, ok := apigwDeployedApis.Get(apigwDeploymentKey(apiId, deploymentId)); ok {
			d.ApiSummary = apigwApiSummary(snap)
		}
	}
	sim.WriteJSON(w, http.StatusOK, d)
}

func handleAPIGWDeleteDeployment(w http.ResponseWriter, r *http.Request) {
	apiId := sim.PathParam(r, "restApiId")
	deploymentId := sim.PathParam(r, "deploymentId")
	if !apigwDeploymentExists(apiId, deploymentId) {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid Deployment identifier specified")
		return
	}
	for _, st := range apigwStages.List() {
		if st.RestApiId == apiId && (st.DeploymentId == deploymentId || st.CanarySettings != nil && st.CanarySettings.DeploymentId == deploymentId) {
			AWSError(w, "BadRequestException", "Active stages pointing to this deployment must be moved or deleted", http.StatusBadRequest)
			return
		}
	}
	apigwDeployments.Delete(apigwDeploymentKey(apiId, deploymentId))
	apigwDeployedApis.Delete(apigwDeploymentKey(apiId, deploymentId))
	w.WriteHeader(http.StatusAccepted)
}

func apigwMethodKey(restApiId, resourceId, httpMethod string) string {
	return restApiId + "/" + resourceId + "/" + httpMethod
}

func apigwDeploymentKey(restApiId, deploymentId string) string {
	return restApiId + "/" + deploymentId
}

func apigwChildPath(parentPath, pathPart string) string {
	part := strings.Trim(pathPart, "/")
	if parentPath == "/" {
		return "/" + part
	}
	return strings.TrimRight(parentPath, "/") + "/" + part
}

func apigwMethodResponseKey(restApiId, resourceId, httpMethod, statusCode string) string {
	return restApiId + "/" + resourceId + "/" + httpMethod + "/" + statusCode
}

func handleAPIGWPutMethodResponse(w http.ResponseWriter, r *http.Request) {
	apigwPutStatusResponse(w, r, apigwMethods, "Invalid Method identifier specified", apigwMethodResponses,
		func(mr *APIGWMethodResponse, status string) { mr.StatusCode = status },
		func(apiId string, mr *APIGWMethodResponse) string {
			return apigwCheckModelRefs(apiId, mr.ResponseModels)
		})
}

func handleAPIGWGetMethodResponse(w http.ResponseWriter, r *http.Request) {
	if apigwRequireMethod(w, r, "Invalid Method identifier specified", false) {
		apigwGetStatusResponse(w, r, apigwMethodResponses)
	}
}

func handleAPIGWDeleteMethodResponse(w http.ResponseWriter, r *http.Request) {
	if apigwRequireMethod(w, r, "Invalid Method identifier specified", false) {
		apigwDeleteStatusResponse(w, r, apigwMethodResponses)
	}
}

// apigwRequireMethod refuses a request whose resource, method or, when
// integration is set, integration does not exist, naming the first missing.
func apigwRequireMethod(w http.ResponseWriter, r *http.Request, missingMethod string, integration bool) bool {
	apiId, resourceId := sim.PathParam(r, "restApiId"), sim.PathParam(r, "resourceId")
	key := apigwMethodKey(apiId, resourceId, sim.PathParam(r, "httpMethod"))
	refusal := ""
	if _, ok := apigwResources.Get(apiId + "/" + resourceId); !ok {
		refusal = "Invalid Resource identifier specified"
	} else if _, ok := apigwMethods.Get(key); !ok {
		refusal = missingMethod
	} else if _, ok := apigwIntegrations.Get(key); integration && !ok {
		refusal = "Invalid Integration identifier specified"
	}
	if refusal != "" {
		AWSError(w, "NotFoundException", refusal, http.StatusNotFound)
		return false
	}
	return true
}

func handleAPIGWPutIntegrationResponse(w http.ResponseWriter, r *http.Request) {
	apigwPutStatusResponse(w, r, apigwIntegrations, "No integration defined for method", apigwIntegrationResponses,
		func(ir *APIGWIntegrationResponse, status string) { ir.StatusCode = status },
		func(_ string, ir *APIGWIntegrationResponse) string {
			return apigwCheckContentTypes(ir.ResponseTemplates)
		})
}

func handleAPIGWGetIntegrationResponse(w http.ResponseWriter, r *http.Request) {
	if apigwRequireMethod(w, r, "Invalid Method identifier specified", true) {
		apigwGetStatusResponse(w, r, apigwIntegrationResponses)
	}
}

// DeleteIntegrationResponse names a missing method as a missing integration.
func handleAPIGWDeleteIntegrationResponse(w http.ResponseWriter, r *http.Request) {
	if apigwRequireMethod(w, r, "Invalid Integration identifier specified", true) {
		apigwDeleteStatusResponse(w, r, apigwIntegrationResponses)
	}
}

func apigwStatusResponseKey(r *http.Request) string {
	return apigwMethodResponseKey(sim.PathParam(r, "restApiId"), sim.PathParam(r, "resourceId"), sim.PathParam(r, "httpMethod"), sim.PathParam(r, "statusCode"))
}

// apigwCheckContentTypes refuses a template keyed by anything but a media
// type.
func apigwCheckContentTypes[V any](templates map[string]V) string {
	var bad []string
	for _, ct := range slices.Sorted(maps.Keys(templates)) {
		if typ, sub, ok := strings.Cut(ct, "/"); !ok || typ == "" || sub == "" {
			bad = append(bad, "Invalid content type specified: "+ct)
		}
	}
	if len(bad) == 0 {
		return ""
	}
	return "Validation Result: warnings : [], errors : [" + strings.Join(bad, ", ") + "]"
}

// apigwPutStatusResponse stores a method or integration response for the path's status code, refusing one whose
// method or integration does not exist.
func apigwPutStatusResponse[P, T any](w http.ResponseWriter, r *http.Request, parents sim.Store[P], missingParent string, store sim.Store[T], setStatus func(*T, string), check func(string, *T) string) {
	var req T
	if !apigwReadJSON(w, r, &req) {
		return
	}
	if !apigwRequireMethod(w, r, "Invalid Method identifier specified", false) {
		return
	}
	if _, ok := parents.Get(apigwMethodKey(sim.PathParam(r, "restApiId"), sim.PathParam(r, "resourceId"), sim.PathParam(r, "httpMethod"))); !ok {
		AWSError(w, "NotFoundException", missingParent, http.StatusNotFound)
		return
	}
	setStatus(&req, sim.PathParam(r, "statusCode"))
	if msg := check(sim.PathParam(r, "restApiId"), &req); msg != "" {
		AWSError(w, "BadRequestException", msg, http.StatusBadRequest)
		return
	}
	store.Put(apigwStatusResponseKey(r), req)
	sim.WriteJSON(w, http.StatusCreated, req)
}

func apigwGetStatusResponse[T any](w http.ResponseWriter, r *http.Request, store sim.Store[T]) {
	resp, ok := store.Get(apigwStatusResponseKey(r))
	if !ok {
		AWSError(w, "NotFoundException", "Invalid Response status code specified", http.StatusNotFound)
		return
	}
	sim.WriteJSON(w, http.StatusOK, resp)
}

func apigwDeleteStatusResponse[T any](w http.ResponseWriter, r *http.Request, store sim.Store[T]) {
	if !store.Delete(apigwStatusResponseKey(r)) {
		AWSError(w, "NotFoundException", "Invalid Response status code specified", http.StatusNotFound)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// Honour only "replace" and "add" on a "/<field>" path, the shape the SDK and
// CLI update flows produce.
type apigwPatchOp struct {
	Op    string `json:"op"`
	Path  string `json:"path"`
	Value string `json:"value"`
	From  string `json:"from"`
}

func handleAPIGWCreateApiKey(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Enabled     bool   `json:"enabled"`
		Value       string `json:"value"`
		CustomerId  string `json:"customerId"`
		StageKeys   []struct {
			RestApiId string `json:"restApiId"`
			StageName string `json:"stageName"`
		} `json:"stageKeys"`
		Tags map[string]string `json:"tags"`
	}
	if !apigwReadJSON(w, r, &req) {
		return
	}
	now := time.Now().Unix()
	value := req.Value
	if value == "" {
		value = sim.NewUUID() + sim.NewUUID()[:8]
	}
	var stageKeys []string
	for _, sk := range req.StageKeys {
		stageKeys = append(stageKeys, sk.RestApiId+"/"+sk.StageName)
	}
	key := APIGWApiKey{
		Id:              apigwRandomLower(10),
		Value:           value,
		Name:            req.Name,
		Description:     req.Description,
		Enabled:         req.Enabled,
		CustomerId:      req.CustomerId,
		CreatedDate:     now,
		LastUpdatedDate: now,
		StageKeys:       stageKeys,
		Tags:            req.Tags,
	}
	apigwApiKeys.Put(key.Id, key)
	sim.WriteJSON(w, http.StatusCreated, key)
}

func handleAPIGWListApiKeys(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	name, customer, values := q.Get("name"), q.Get("customerId"), q.Get("includeValues") == "true"
	out := []APIGWApiKey{}
	for _, k := range apigwApiKeys.List() {
		if !strings.HasPrefix(k.Name, name) || customer != "" && k.CustomerId != customer {
			continue
		}
		if !values {
			k.Value = ""
		}
		out = append(out, k)
	}
	apigwWritePage(w, r, out, func(k APIGWApiKey) string { return k.Id })
}

func handleAPIGWGetApiKey(w http.ResponseWriter, r *http.Request) {
	key, ok := apigwApiKeys.Get(sim.PathParam(r, "apiKey"))
	if !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid API Key identifier specified")
		return
	}
	if r.URL.Query().Get("includeValue") != "true" {
		key.Value = ""
	}
	sim.WriteJSON(w, http.StatusOK, key)
}

func handleAPIGWUpdateApiKey(w http.ResponseWriter, r *http.Request) {
	id := sim.PathParam(r, "apiKey")
	key, ok := apigwApiKeys.Get(id)
	if !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid API Key identifier specified")
		return
	}
	var req struct {
		PatchOperations []apigwPatchOp `json:"patchOperations"`
	}
	if !apigwReadJSON(w, r, &req) {
		return
	}
	for _, op := range req.PatchOperations {
		if op.Op != "replace" && op.Op != "add" {
			continue
		}
		switch strings.TrimPrefix(op.Path, "/") {
		case "name":
			key.Name = op.Value
		case "description":
			key.Description = op.Value
		case "customerId":
			key.CustomerId = op.Value
		case "enabled":
			key.Enabled = op.Value == "true"
		}
	}
	key.LastUpdatedDate = time.Now().Unix()
	apigwApiKeys.Put(id, key)
	sim.WriteJSON(w, http.StatusOK, key)
}

func handleAPIGWDeleteApiKey(w http.ResponseWriter, r *http.Request) {
	keyID := sim.PathParam(r, "apiKey")
	if !apigwApiKeys.Delete(keyID) {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid API Key identifier specified")
		return
	}
	for _, k := range apigwUsagePlanKeys.List() {
		if k.Id == keyID {
			apigwUsagePlanKeys.Delete(k.UsagePlanId + "/" + keyID)
			apigwForgetUsage(k.UsagePlanId + "/" + keyID)
		}
	}
	w.WriteHeader(http.StatusAccepted)
}

func handleAPIGWCreateUsagePlan(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name        string                 `json:"name"`
		Description string                 `json:"description"`
		ApiStages   []APIGWApiStage        `json:"apiStages"`
		Throttle    *APIGWThrottleSettings `json:"throttle"`
		Quota       *APIGWQuotaSettings    `json:"quota"`
		Tags        map[string]string      `json:"tags"`
	}
	if !apigwReadJSON(w, r, &req) {
		return
	}
	up := APIGWUsagePlan{
		Id:          apigwRandomLower(10),
		Name:        req.Name,
		Description: req.Description,
		ApiStages:   req.ApiStages,
		Throttle:    req.Throttle,
		Quota:       req.Quota,
		Tags:        req.Tags,
		Created:     time.Now().Unix(),
	}
	apigwUsagePlans.Put(up.Id, up)
	sim.WriteJSON(w, http.StatusCreated, up)
}

func handleAPIGWListUsagePlans(w http.ResponseWriter, r *http.Request) {
	all := []APIGWUsagePlan{}
	keyId := r.URL.Query().Get("keyId")
	for _, p := range apigwUsagePlans.List() {
		if _, ok := apigwUsagePlanKeys.Get(p.Id + "/" + keyId); keyId != "" && !ok {
			continue
		}
		all = append(all, p)
	}
	apigwWritePage(w, r, all, func(p APIGWUsagePlan) string { return p.Id })
}

func handleAPIGWGetUsagePlan(w http.ResponseWriter, r *http.Request) {
	up, ok := apigwUsagePlans.Get(sim.PathParam(r, "usagePlanId"))
	if !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid Usage Plan ID specified")
		return
	}
	sim.WriteJSON(w, http.StatusOK, up)
}

func handleAPIGWUpdateUsagePlan(w http.ResponseWriter, r *http.Request) {
	apigwPatchRefusingHandler(apigwUsagePlans, func(r *http.Request) string { return sim.PathParam(r, "usagePlanId") },
		"Invalid Usage Plan ID specified", http.StatusOK, apigwPatchUsagePlanStages, apigwNoCheck[APIGWUsagePlan],
		func(up APIGWUsagePlan) any { return up })(w, r)
}

func handleAPIGWDeleteUsagePlan(w http.ResponseWriter, r *http.Request) {
	id := sim.PathParam(r, "usagePlanId")
	if !apigwUsagePlans.Delete(id) {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid Usage Plan ID specified")
		return
	}
	for _, k := range apigwUsagePlanKeys.List() {
		if k.UsagePlanId == id {
			apigwUsagePlanKeys.Delete(id + "/" + k.Id)
			apigwForgetUsage(id + "/" + k.Id)
		}
	}
	w.WriteHeader(http.StatusAccepted)
}

func handleAPIGWCreateUsagePlanKey(w http.ResponseWriter, r *http.Request) {
	usagePlanId := sim.PathParam(r, "usagePlanId")
	if _, ok := apigwUsagePlans.Get(usagePlanId); !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid Usage Plan ID specified")
		return
	}
	var req struct {
		KeyId   string `json:"keyId"`
		KeyType string `json:"keyType"`
	}
	if !apigwReadJSON(w, r, &req) {
		return
	}
	// The usage-plan key surfaces the referenced API key's id/name/value.
	name := ""
	value := ""
	if ak, ok := apigwApiKeys.Get(req.KeyId); ok {
		name = ak.Name
		value = ak.Value
	}
	k := APIGWUsagePlanKey{
		Id:          req.KeyId,
		Type:        req.KeyType,
		Value:       value,
		Name:        name,
		UsagePlanId: usagePlanId,
	}
	apigwUsagePlanKeys.Put(usagePlanId+"/"+k.Id, k)
	sim.WriteJSON(w, http.StatusCreated, k)
}

func handleAPIGWListUsagePlanKeys(w http.ResponseWriter, r *http.Request) {
	usagePlanId := sim.PathParam(r, "usagePlanId")
	if _, ok := apigwUsagePlans.Get(usagePlanId); !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid Usage Plan ID specified")
		return
	}
	var out []APIGWUsagePlanKey
	name := r.URL.Query().Get("name")
	for _, k := range apigwUsagePlanKeys.List() {
		if k.UsagePlanId == usagePlanId && strings.HasPrefix(k.Name, name) {
			out = append(out, k)
		}
	}
	if out == nil {
		out = []APIGWUsagePlanKey{}
	}
	apigwWritePage(w, r, out, func(k APIGWUsagePlanKey) string { return k.Id })
}

func handleAPIGWGetUsagePlanKey(w http.ResponseWriter, r *http.Request) {
	usagePlanId := sim.PathParam(r, "usagePlanId")
	keyId := sim.PathParam(r, "keyId")
	k, ok := apigwUsagePlanKeys.Get(usagePlanId + "/" + keyId)
	if !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid Usage Plan Key identifier specified")
		return
	}
	sim.WriteJSON(w, http.StatusOK, k)
}

func handleAPIGWDeleteUsagePlanKey(w http.ResponseWriter, r *http.Request) {
	usagePlanId := sim.PathParam(r, "usagePlanId")
	keyId := sim.PathParam(r, "keyId")
	if !apigwUsagePlanKeys.Delete(usagePlanId + "/" + keyId) {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid Usage Plan Key identifier specified")
		return
	}
	apigwForgetUsage(usagePlanId + "/" + keyId)
	w.WriteHeader(http.StatusAccepted)
}

const apigwEmptyModelSchema = "Model schema must have at least 1 property or array items defined"

func handleAPIGWCreateModel(w http.ResponseWriter, r *http.Request) {
	restApiId := sim.PathParam(r, "restApiId")
	if _, ok := apigwRestApis.Get(restApiId); !ok {
		apigwMissingApi(w, restApiId)
		return
	}
	var req struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Schema      string `json:"schema"`
		ContentType string `json:"contentType"`
	}
	if !apigwReadJSON(w, r, &req) {
		return
	}
	if req.Name == "" {
		AWSError(w, "BadRequestException", "Model name must be non-empty", http.StatusBadRequest)
		return
	}
	if req.Schema == "" {
		AWSError(w, "BadRequestException", apigwEmptyModelSchema, http.StatusBadRequest)
		return
	}
	m := APIGWModel{
		Id:          apigwChildID(),
		Name:        req.Name,
		Description: req.Description,
		Schema:      req.Schema,
		ContentType: req.ContentType,
		RestApiId:   restApiId,
	}
	if _, exists := apigwModels.Get(restApiId + "/" + m.Name); exists {
		AWSErrorf(w, "ConflictException", http.StatusConflict, "Model name already exists for this REST API")
		return
	}
	apigwModels.Put(restApiId+"/"+m.Name, m)
	sim.WriteJSON(w, http.StatusCreated, m)
}

func handleAPIGWListModels(w http.ResponseWriter, r *http.Request) {
	apigwWriteApiPage(w, r, apigwModels, func(m APIGWModel) string { return m.Name })
}

func handleAPIGWGetModel(w http.ResponseWriter, r *http.Request) {
	restApiId := sim.PathParam(r, "restApiId")
	modelName := sim.PathParam(r, "modelName")
	m, ok := apigwModels.Get(restApiId + "/" + modelName)
	if !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid model name specified: %s", modelName)
		return
	}
	sim.WriteJSON(w, http.StatusOK, m)
}

func handleAPIGWDeleteModel(w http.ResponseWriter, r *http.Request) {
	restApiId := sim.PathParam(r, "restApiId")
	modelName := sim.PathParam(r, "modelName")
	if _, ok := apigwModels.Get(restApiId + "/" + modelName); !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid model name specified: %s", modelName)
		return
	}
	if ref := apigwModelReference(restApiId, modelName); ref != "" {
		AWSErrorf(w, "ConflictException", http.StatusConflict, "Cannot delete model '%s', is referenced in %s", modelName, ref)
		return
	}
	apigwModels.Delete(restApiId + "/" + modelName)
	w.WriteHeader(http.StatusAccepted)
}

// apigwModelReference names the first method request or method response that
// uses the model, or returns "".
func apigwModelReference(apiId, modelName string) string {
	path := func(resourceId string) string {
		res, _ := apigwResources.Get(apiId + "/" + resourceId)
		return res.Path
	}
	for _, k := range apigwMethods.ListPrefix(apiId + "/") {
		if slices.Contains(slices.Collect(maps.Values(k.Item.RequestModels)), modelName) {
			return fmt.Sprintf("method request: %s/%s", path(k.Item.ResourceId), k.Item.HttpMethod)
		}
	}
	for _, k := range apigwMethodResponses.ListPrefix(apiId + "/") {
		if slices.Contains(slices.Collect(maps.Values(k.Item.ResponseModels)), modelName) {
			// The key reads <restApiId>/<resourceId>/<httpMethod>/<statusCode>.
			parts := strings.Split(k.ID, "/")
			return fmt.Sprintf("method response: %s/%s %s", path(parts[1]), parts[2], parts[3])
		}
	}
	return ""
}

func handleAPIGWCreateRequestValidator(w http.ResponseWriter, r *http.Request) {
	restApiId := sim.PathParam(r, "restApiId")
	if _, ok := apigwRestApis.Get(restApiId); !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid REST API identifier specified")
		return
	}
	var req struct {
		Name                      string `json:"name"`
		ValidateRequestBody       bool   `json:"validateRequestBody"`
		ValidateRequestParameters bool   `json:"validateRequestParameters"`
	}
	if !apigwReadJSON(w, r, &req) {
		return
	}
	rv := APIGWRequestValidator{
		Id:                        apigwChildID(),
		Name:                      req.Name,
		ValidateRequestBody:       req.ValidateRequestBody,
		ValidateRequestParameters: req.ValidateRequestParameters,
		RestApiId:                 restApiId,
	}
	apigwRequestValidators.Put(restApiId+"/"+rv.Id, rv)
	sim.WriteJSON(w, http.StatusCreated, rv)
}

func handleAPIGWListRequestValidators(w http.ResponseWriter, r *http.Request) {
	apigwWriteApiPage(w, r, apigwRequestValidators, func(v APIGWRequestValidator) string { return v.Id })
}

func handleAPIGWDeleteRequestValidator(w http.ResponseWriter, r *http.Request) {
	restApiId := sim.PathParam(r, "restApiId")
	requestValidatorId := sim.PathParam(r, "requestValidatorId")
	if !apigwRequestValidators.Delete(restApiId + "/" + requestValidatorId) {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid Request Validator identifier specified")
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

func handleAPIGWCreateAuthorizer(w http.ResponseWriter, r *http.Request) {
	restApiId := sim.PathParam(r, "restApiId")
	if _, ok := apigwRestApis.Get(restApiId); !ok {
		AWSErrorf(w, "ConflictException", http.StatusConflict, "Unable to complete operation due to concurrent modification. Please try again later.")
		return
	}
	var req struct {
		Name                         string   `json:"name"`
		Type                         string   `json:"type"`
		ProviderARNs                 []string `json:"providerARNs"`
		AuthType                     string   `json:"authType"`
		AuthorizerUri                string   `json:"authorizerUri"`
		AuthorizerCredentials        string   `json:"authorizerCredentials"`
		IdentitySource               string   `json:"identitySource"`
		IdentityValidationExpression string   `json:"identityValidationExpression"`
		AuthorizerResultTtlInSeconds *int     `json:"authorizerResultTtlInSeconds"`
	}
	if !apigwReadJSON(w, r, &req) {
		return
	}
	a := APIGWAuthorizer{
		Id:                           apigwChildID(),
		Name:                         req.Name,
		Type:                         req.Type,
		ProviderARNs:                 req.ProviderARNs,
		AuthType:                     req.AuthType,
		AuthorizerUri:                req.AuthorizerUri,
		AuthorizerCredentials:        req.AuthorizerCredentials,
		IdentitySource:               req.IdentitySource,
		IdentityValidationExpression: req.IdentityValidationExpression,
		AuthorizerResultTtlInSeconds: req.AuthorizerResultTtlInSeconds,
		RestApiId:                    restApiId,
	}
	if msg := apigwCheckAuthorizer(&a); msg != "" {
		AWSError(w, "BadRequestException", msg, http.StatusBadRequest)
		return
	}
	apigwAuthorizers.Put(restApiId+"/"+a.Id, a)
	sim.WriteJSON(w, http.StatusCreated, a)
}

func handleAPIGWListAuthorizers(w http.ResponseWriter, r *http.Request) {
	apigwWriteApiPage(w, r, apigwAuthorizers, func(a APIGWAuthorizer) string { return a.Id })
}

func handleAPIGWGetAuthorizer(w http.ResponseWriter, r *http.Request) {
	restApiId := sim.PathParam(r, "restApiId")
	authorizerId := sim.PathParam(r, "authorizerId")
	a, ok := apigwAuthorizers.Get(restApiId + "/" + authorizerId)
	if !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid Authorizer identifier specified")
		return
	}
	sim.WriteJSON(w, http.StatusOK, a)
}

func handleAPIGWDeleteAuthorizer(w http.ResponseWriter, r *http.Request) {
	restApiId := sim.PathParam(r, "restApiId")
	authorizerId := sim.PathParam(r, "authorizerId")
	if !apigwAuthorizers.Delete(restApiId + "/" + authorizerId) {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid Authorizer identifier specified")
		return
	}
	w.WriteHeader(http.StatusAccepted)
}
