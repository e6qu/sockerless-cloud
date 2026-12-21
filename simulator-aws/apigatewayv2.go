package main

import (
	"net/http"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
)

// Amazon API Gateway HTTP and WebSocket APIs speak restJson1 under /v2/.

type APIGWv2Cors struct {
	AllowCredentials bool     `json:"allowCredentials,omitempty"`
	AllowHeaders     []string `json:"allowHeaders,omitempty"`
	AllowMethods     []string `json:"allowMethods,omitempty"`
	AllowOrigins     []string `json:"allowOrigins,omitempty"`
	ExposeHeaders    []string `json:"exposeHeaders,omitempty"`
	MaxAge           *int     `json:"maxAge,omitempty"`
}

type APIGWv2Api struct {
	ApiEndpoint               string            `json:"apiEndpoint,omitempty"`
	ApiGatewayManaged         bool              `json:"apiGatewayManaged,omitempty"`
	ApiId                     string            `json:"apiId"`
	ApiKeySelectionExpression string            `json:"apiKeySelectionExpression,omitempty"`
	CorsConfiguration         *APIGWv2Cors      `json:"corsConfiguration,omitempty"`
	CreatedDate               string            `json:"createdDate"`
	Description               string            `json:"description,omitempty"`
	DisableSchemaValidation   bool              `json:"disableSchemaValidation,omitempty"`
	DisableExecuteApiEndpoint bool              `json:"disableExecuteApiEndpoint"`
	IpAddressType             string            `json:"ipAddressType,omitempty"`
	Name                      string            `json:"name"`
	ProtocolType              string            `json:"protocolType"`
	RouteSelectionExpression  string            `json:"routeSelectionExpression"`
	Tags                      map[string]string `json:"tags,omitempty"`
	Version                   string            `json:"version,omitempty"`
}

// ApiId holds the parent for cascade delete and per-API filtering; the store
// persists it and no response carries it.
type APIGWv2Route struct {
	ApiId                            string                            `json:"-"`
	ApiGatewayManaged                bool                              `json:"apiGatewayManaged,omitempty"`
	ApiKeyRequired                   bool                              `json:"apiKeyRequired"`
	AuthorizationScopes              []string                          `json:"authorizationScopes,omitempty"`
	AuthorizationType                string                            `json:"authorizationType,omitempty"`
	AuthorizerId                     string                            `json:"authorizerId,omitempty"`
	ModelSelectionExpression         string                            `json:"modelSelectionExpression,omitempty"`
	OperationName                    string                            `json:"operationName,omitempty"`
	RequestModels                    map[string]string                 `json:"requestModels,omitempty"`
	RequestParameters                map[string]APIGWv2ParamConstraint `json:"requestParameters,omitempty"`
	RouteId                          string                            `json:"routeId"`
	RouteKey                         string                            `json:"routeKey"`
	RouteResponseSelectionExpression string                            `json:"routeResponseSelectionExpression,omitempty"`
	Target                           string                            `json:"target,omitempty"`
}

type APIGWv2TLSConfig struct {
	ServerNameToVerify string `json:"serverNameToVerify,omitempty"`
}

type APIGWv2Integration struct {
	ApiId                                  string                       `json:"-"`
	ApiGatewayManaged                      bool                         `json:"apiGatewayManaged,omitempty"`
	ConnectionId                           string                       `json:"connectionId,omitempty"`
	ConnectionType                         string                       `json:"connectionType,omitempty"`
	ContentHandlingStrategy                string                       `json:"contentHandlingStrategy,omitempty"`
	CredentialsArn                         string                       `json:"credentialsArn,omitempty"`
	Description                            string                       `json:"description,omitempty"`
	IntegrationId                          string                       `json:"integrationId"`
	IntegrationMethod                      string                       `json:"integrationMethod,omitempty"`
	IntegrationResponseSelectionExpression string                       `json:"integrationResponseSelectionExpression,omitempty"`
	IntegrationSubtype                     string                       `json:"integrationSubtype,omitempty"`
	IntegrationType                        string                       `json:"integrationType"`
	IntegrationUri                         string                       `json:"integrationUri,omitempty"`
	PassthroughBehavior                    string                       `json:"passthroughBehavior,omitempty"`
	PayloadFormatVersion                   string                       `json:"payloadFormatVersion,omitempty"`
	RequestParameters                      map[string]string            `json:"requestParameters,omitempty"`
	RequestTemplates                       map[string]string            `json:"requestTemplates,omitempty"`
	ResponseParameters                     map[string]map[string]string `json:"responseParameters,omitempty"`
	TemplateSelectionExpression            string                       `json:"templateSelectionExpression,omitempty"`
	TimeoutInMillis                        int                          `json:"timeoutInMillis,omitempty"`
	TlsConfig                              *APIGWv2TLSConfig            `json:"tlsConfig,omitempty"`
}

type APIGWv2AccessLogSettings struct {
	DestinationArn string `json:"destinationArn,omitempty"`
	Format         string `json:"format,omitempty"`
}

type APIGWv2RouteSettings struct {
	DataTraceEnabled       bool     `json:"dataTraceEnabled,omitempty"`
	DetailedMetricsEnabled bool     `json:"detailedMetricsEnabled,omitempty"`
	LoggingLevel           string   `json:"loggingLevel,omitempty"`
	ThrottlingBurstLimit   *int     `json:"throttlingBurstLimit,omitempty"`
	ThrottlingRateLimit    *float64 `json:"throttlingRateLimit,omitempty"`
}

type APIGWv2Stage struct {
	AccessLogSettings           *APIGWv2AccessLogSettings       `json:"accessLogSettings,omitempty"`
	ApiId                       string                          `json:"-"`
	ApiGatewayManaged           bool                            `json:"apiGatewayManaged,omitempty"`
	AutoDeploy                  bool                            `json:"autoDeploy"`
	ClientCertificateId         string                          `json:"clientCertificateId,omitempty"`
	CreatedDate                 string                          `json:"createdDate"`
	DefaultRouteSettings        *APIGWv2RouteSettings           `json:"defaultRouteSettings,omitempty"`
	DeploymentId                string                          `json:"deploymentId,omitempty"`
	Description                 string                          `json:"description,omitempty"`
	LastDeploymentStatusMessage string                          `json:"lastDeploymentStatusMessage,omitempty"`
	LastUpdatedDate             string                          `json:"lastUpdatedDate,omitempty"`
	RouteSettings               map[string]APIGWv2RouteSettings `json:"routeSettings,omitempty"`
	StageName                   string                          `json:"stageName"`
	StageVariables              map[string]string               `json:"stageVariables,omitempty"`
	Tags                        map[string]string               `json:"tags,omitempty"`
}

type APIGWv2Deployment struct {
	ApiId                   string `json:"-"`
	AutoDeployed            bool   `json:"autoDeployed"`
	CreatedDate             string `json:"createdDate"`
	DeploymentId            string `json:"deploymentId"`
	DeploymentStatus        string `json:"deploymentStatus"`
	DeploymentStatusMessage string `json:"deploymentStatusMessage,omitempty"`
	Description             string `json:"description,omitempty"`
}

// restJson1 serializes v2 members in lowerCamelCase (the Smithy jsonName
// trait).
type APIGWv2JWTConfig struct {
	Audience []string `json:"audience,omitempty"`
	Issuer   string   `json:"issuer,omitempty"`
}

// Keyed by `<apiId>/<authorizerId>`.
type APIGWv2Authorizer struct {
	AuthorizerId                   string            `json:"authorizerId"`
	ApiId                          string            `json:"-"`
	Name                           string            `json:"name,omitempty"`
	AuthorizerType                 string            `json:"authorizerType,omitempty"`
	AuthorizerUri                  string            `json:"authorizerUri,omitempty"`
	AuthorizerCredentialsArn       string            `json:"authorizerCredentialsArn,omitempty"`
	AuthorizerPayloadFormatVersion string            `json:"authorizerPayloadFormatVersion,omitempty"`
	AuthorizerResultTtlInSeconds   int               `json:"authorizerResultTtlInSeconds,omitempty"`
	EnableSimpleResponses          bool              `json:"enableSimpleResponses,omitempty"`
	IdentitySource                 []string          `json:"identitySource,omitempty"`
	IdentityValidationExpression   string            `json:"identityValidationExpression,omitempty"`
	JwtConfiguration               *APIGWv2JWTConfig `json:"jwtConfiguration,omitempty"`
}

// Keyed by `<apiId>/<modelId>`.
type APIGWv2Model struct {
	ModelId     string `json:"modelId"`
	ApiId       string `json:"-"`
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	Schema      string `json:"schema,omitempty"`
	ContentType string `json:"contentType,omitempty"`
}

// Keyed by domain name.
type APIGWv2DomainName struct {
	DomainName                    string                    `json:"domainName"`
	DomainNameArn                 string                    `json:"domainNameArn,omitempty"`
	ApiMappingSelectionExpression string                    `json:"apiMappingSelectionExpression,omitempty"`
	DomainNameConfigurations      []APIGWv2DomainNameConfig `json:"domainNameConfigurations,omitempty"`
	RoutingMode                   string                    `json:"routingMode,omitempty"`
	Tags                          map[string]string         `json:"tags,omitempty"`
}

type APIGWv2DomainNameConfig struct {
	ApiGatewayDomainName  string `json:"apiGatewayDomainName,omitempty"`
	CertificateArn        string `json:"certificateArn,omitempty"`
	CertificateName       string `json:"certificateName,omitempty"`
	CertificateUploadDate string `json:"certificateUploadDate,omitempty"`
	DomainNameStatus      string `json:"domainNameStatus,omitempty"`
	EndpointType          string `json:"endpointType,omitempty"`
	HostedZoneId          string `json:"hostedZoneId,omitempty"`
	SecurityPolicy        string `json:"securityPolicy,omitempty"`
	IpAddressType         string `json:"ipAddressType,omitempty"`
}

// Keyed by `<domainName>/<apiMappingId>`.
type APIGWv2ApiMapping struct {
	ApiMappingId  string `json:"apiMappingId"`
	ApiId         string `json:"apiId,omitempty"`
	ApiMappingKey string `json:"apiMappingKey,omitempty"`
	Stage         string `json:"stage,omitempty"`
	DomainName    string `json:"-"`
}

type APIGWv2VpcLink struct {
	VpcLinkId            string            `json:"vpcLinkId"`
	Name                 string            `json:"name,omitempty"`
	SecurityGroupIds     []string          `json:"securityGroupIds"`
	SubnetIds            []string          `json:"subnetIds,omitempty"`
	Tags                 map[string]string `json:"tags,omitempty"`
	CreatedDate          string            `json:"createdDate,omitempty"`
	VpcLinkStatus        string            `json:"vpcLinkStatus,omitempty"`
	VpcLinkStatusMessage string            `json:"vpcLinkStatusMessage,omitempty"`
	VpcLinkVersion       string            `json:"vpcLinkVersion,omitempty"`
	NetworkInterfaceIds  []string          `json:"-"`
}

var (
	apigwv2Apis         sim.Store[APIGWv2Api]
	apigwv2Routes       sim.Store[APIGWv2Route]
	apigwv2Integrations sim.Store[APIGWv2Integration]
	apigwv2Stages       sim.Store[APIGWv2Stage]
	apigwv2Deployments  sim.Store[APIGWv2Deployment]
	apigwv2Authorizers  sim.Store[APIGWv2Authorizer]
	apigwv2Models       sim.Store[APIGWv2Model]
	apigwv2ApiMappings  sim.Store[APIGWv2ApiMapping]
	apigwv2VpcLinks     sim.Store[APIGWv2VpcLink]
	apigwv2DeployedApis sim.Store[apigwv2DeployedApi]
)

func registerAPIGatewayV2(srv *sim.Server) {
	apigwv2Apis = sim.MakeStore[APIGWv2Api](srv.DB(), "apigwv2_apis")
	apigwv2Routes = sim.MakeStore[APIGWv2Route](srv.DB(), "apigwv2_routes")
	apigwv2Integrations = sim.MakeStore[APIGWv2Integration](srv.DB(), "apigwv2_integrations")
	apigwv2Stages = sim.MakeStore[APIGWv2Stage](srv.DB(), "apigwv2_stages")
	apigwv2Deployments = sim.MakeStore[APIGWv2Deployment](srv.DB(), "apigwv2_deployments")
	apigwv2Authorizers = sim.MakeStore[APIGWv2Authorizer](srv.DB(), "apigwv2_authorizers")
	apigwv2Models = sim.MakeStore[APIGWv2Model](srv.DB(), "apigwv2_models")
	apigwv2ApiMappings = sim.MakeStore[APIGWv2ApiMapping](srv.DB(), "apigwv2_apimappings")
	apigwv2VpcLinks = sim.MakeStore[APIGWv2VpcLink](srv.DB(), "apigwv2_vpclinks")
	apigwv2DeployedApis = sim.MakeStore[apigwv2DeployedApi](srv.DB(), "apigwv2_deployed_apis")

	mux := srv
	apiResource := cloudTrailRESTResource("AWS::ApiGatewayV2::Api", "apiId")
	mux.HandleFunc("POST /v2/apis", cloudTrailRecordedREST("CreateApi", "apigateway.amazonaws.com", nil, handleAPIGWv2CreateApi))
	mux.HandleFunc("GET /v2/apis", cloudTrailRecordedREST("GetApis", "apigateway.amazonaws.com", nil, handleAPIGWv2ListApis))
	mux.HandleFunc("GET /v2/apis/{apiId}", cloudTrailRecordedREST("GetApi", "apigateway.amazonaws.com", apiResource, handleAPIGWv2GetApi))
	mux.HandleFunc("DELETE /v2/apis/{apiId}", cloudTrailRecordedREST("DeleteApi", "apigateway.amazonaws.com", apiResource, handleAPIGWv2DeleteApi))
	mux.HandleFunc("POST /v2/apis/{apiId}/routes", cloudTrailRecordedREST("CreateRoute", "apigateway.amazonaws.com", apiResource, handleAPIGWv2CreateRoute))
	mux.HandleFunc("GET /v2/apis/{apiId}/routes", cloudTrailRecordedREST("GetRoutes", "apigateway.amazonaws.com", apiResource, handleAPIGWv2ListRoutes))
	mux.HandleFunc("GET /v2/apis/{apiId}/routes/{routeId}", cloudTrailRecordedREST("GetRoute", "apigateway.amazonaws.com", apiResource, handleAPIGWv2GetRoute))
	mux.HandleFunc("PATCH /v2/apis/{apiId}/routes/{routeId}", cloudTrailRecordedREST("UpdateRoute", "apigateway.amazonaws.com", apiResource, handleAPIGWv2UpdateRoute))
	mux.HandleFunc("DELETE /v2/apis/{apiId}/routes/{routeId}", cloudTrailRecordedREST("DeleteRoute", "apigateway.amazonaws.com", apiResource, handleAPIGWv2DeleteRoute))
	mux.HandleFunc("POST /v2/apis/{apiId}/integrations", cloudTrailRecordedREST("CreateIntegration", "apigateway.amazonaws.com", apiResource, handleAPIGWv2CreateIntegration))
	mux.HandleFunc("GET /v2/apis/{apiId}/integrations", cloudTrailRecordedREST("GetIntegrations", "apigateway.amazonaws.com", apiResource, handleAPIGWv2ListIntegrations))
	mux.HandleFunc("GET /v2/apis/{apiId}/integrations/{integrationId}", cloudTrailRecordedREST("GetIntegration", "apigateway.amazonaws.com", apiResource, handleAPIGWv2GetIntegration))
	mux.HandleFunc("PATCH /v2/apis/{apiId}/integrations/{integrationId}", cloudTrailRecordedREST("UpdateIntegration", "apigateway.amazonaws.com", apiResource, handleAPIGWv2UpdateIntegration))
	mux.HandleFunc("DELETE /v2/apis/{apiId}/integrations/{integrationId}", cloudTrailRecordedREST("DeleteIntegration", "apigateway.amazonaws.com", apiResource, handleAPIGWv2DeleteIntegration))
	mux.HandleFunc("POST /v2/apis/{apiId}/stages", cloudTrailRecordedREST("CreateStage", "apigateway.amazonaws.com", apiResource, handleAPIGWv2CreateStage))
	mux.HandleFunc("GET /v2/apis/{apiId}/stages", cloudTrailRecordedREST("GetStages", "apigateway.amazonaws.com", apiResource, handleAPIGWv2ListStages))
	mux.HandleFunc("GET /v2/apis/{apiId}/stages/{stageName}", cloudTrailRecordedREST("GetStage", "apigateway.amazonaws.com", apiResource, handleAPIGWv2GetStage))
	mux.HandleFunc("PATCH /v2/apis/{apiId}/stages/{stageName}", cloudTrailRecordedREST("UpdateStage", "apigateway.amazonaws.com", apiResource, handleAPIGWv2UpdateStage))
	mux.HandleFunc("DELETE /v2/apis/{apiId}/stages/{stageName}", cloudTrailRecordedREST("DeleteStage", "apigateway.amazonaws.com", apiResource, handleAPIGWv2DeleteStage))
	mux.HandleFunc("POST /v2/apis/{apiId}/deployments", cloudTrailRecordedREST("CreateDeployment", "apigateway.amazonaws.com", apiResource, handleAPIGWv2CreateDeployment))
	mux.HandleFunc("GET /v2/apis/{apiId}/deployments", cloudTrailRecordedREST("GetDeployments", "apigateway.amazonaws.com", apiResource, handleAPIGWv2ListDeployments))
	mux.HandleFunc("GET /v2/apis/{apiId}/deployments/{deploymentId}", cloudTrailRecordedREST("GetDeployment", "apigateway.amazonaws.com", apiResource, handleAPIGWv2GetDeployment))
	mux.HandleFunc("DELETE /v2/apis/{apiId}/deployments/{deploymentId}", cloudTrailRecordedREST("DeleteDeployment", "apigateway.amazonaws.com", apiResource, handleAPIGWv2DeleteDeployment))

	mux.HandleFunc("POST /v2/apis/{apiId}/authorizers", cloudTrailRecordedREST("CreateAuthorizer", "apigateway.amazonaws.com", apiResource, handleAPIGWv2CreateAuthorizer))
	mux.HandleFunc("GET /v2/apis/{apiId}/authorizers", cloudTrailRecordedREST("GetAuthorizers", "apigateway.amazonaws.com", apiResource, handleAPIGWv2ListAuthorizers))
	mux.HandleFunc("GET /v2/apis/{apiId}/authorizers/{authorizerId}", cloudTrailRecordedREST("GetAuthorizer", "apigateway.amazonaws.com", apiResource, handleAPIGWv2GetAuthorizer))
	mux.HandleFunc("PATCH /v2/apis/{apiId}/authorizers/{authorizerId}", cloudTrailRecordedREST("UpdateAuthorizer", "apigateway.amazonaws.com", apiResource, handleAPIGWv2UpdateAuthorizer))
	mux.HandleFunc("DELETE /v2/apis/{apiId}/authorizers/{authorizerId}", cloudTrailRecordedREST("DeleteAuthorizer", "apigateway.amazonaws.com", apiResource, handleAPIGWv2DeleteAuthorizer))

	mux.HandleFunc("POST /v2/apis/{apiId}/models", cloudTrailRecordedREST("CreateModel", "apigateway.amazonaws.com", apiResource, handleAPIGWv2CreateModel))
	mux.HandleFunc("GET /v2/apis/{apiId}/models", cloudTrailRecordedREST("GetModels", "apigateway.amazonaws.com", apiResource, handleAPIGWv2ListModels))
	mux.HandleFunc("GET /v2/apis/{apiId}/models/{modelId}", cloudTrailRecordedREST("GetModel", "apigateway.amazonaws.com", apiResource, handleAPIGWv2GetModel))
	mux.HandleFunc("DELETE /v2/apis/{apiId}/models/{modelId}", cloudTrailRecordedREST("DeleteModel", "apigateway.amazonaws.com", apiResource, handleAPIGWv2DeleteModel))

	domainResource := cloudTrailRESTResource("AWS::ApiGatewayV2::DomainName", "domainName")
	mux.HandleFunc("POST /v2/domainnames", cloudTrailRecordedREST("CreateDomainName", "apigateway.amazonaws.com", nil, handleAPIGWv2CreateDomainName))
	mux.HandleFunc("GET /v2/domainnames", cloudTrailRecordedREST("GetDomainNames", "apigateway.amazonaws.com", nil, handleAPIGWv2ListDomainNames))
	mux.HandleFunc("GET /v2/domainnames/{domainName}", cloudTrailRecordedREST("GetDomainName", "apigateway.amazonaws.com", domainResource, handleAPIGWv2GetDomainName))
	mux.HandleFunc("DELETE /v2/domainnames/{domainName}", cloudTrailRecordedREST("DeleteDomainName", "apigateway.amazonaws.com", domainResource, handleAPIGWv2DeleteDomainName))
	mux.HandleFunc("POST /v2/domainnames/{domainName}/apimappings", cloudTrailRecordedREST("CreateApiMapping", "apigateway.amazonaws.com", domainResource, handleAPIGWv2CreateApiMapping))
	mux.HandleFunc("GET /v2/domainnames/{domainName}/apimappings", cloudTrailRecordedREST("GetApiMappings", "apigateway.amazonaws.com", domainResource, handleAPIGWv2ListApiMappings))
	mux.HandleFunc("GET /v2/domainnames/{domainName}/apimappings/{apiMappingId}", cloudTrailRecordedREST("GetApiMapping", "apigateway.amazonaws.com", domainResource, handleAPIGWv2GetApiMapping))
	mux.HandleFunc("DELETE /v2/domainnames/{domainName}/apimappings/{apiMappingId}", cloudTrailRecordedREST("DeleteApiMapping", "apigateway.amazonaws.com", domainResource, handleAPIGWv2DeleteApiMapping))

	vpcLinkResource := cloudTrailRESTResource("AWS::ApiGatewayV2::VpcLink", "vpcLinkId")
	mux.HandleFunc("POST /v2/vpclinks", cloudTrailRecordedREST("CreateVpcLink", "apigateway.amazonaws.com", nil, handleAPIGWv2CreateVpcLink))
	mux.HandleFunc("GET /v2/vpclinks", cloudTrailRecordedREST("GetVpcLinks", "apigateway.amazonaws.com", nil, handleAPIGWv2ListVpcLinks))
	mux.HandleFunc("GET /v2/vpclinks/{vpcLinkId}", cloudTrailRecordedREST("GetVpcLink", "apigateway.amazonaws.com", vpcLinkResource, handleAPIGWv2GetVpcLink))
	mux.HandleFunc("DELETE /v2/vpclinks/{vpcLinkId}", cloudTrailRecordedREST("DeleteVpcLink", "apigateway.amazonaws.com", vpcLinkResource, handleAPIGWv2DeleteVpcLink))

	registerAPIGatewayV2Extras(srv)
	registerAPIGatewayV2Complete(srv)
}

func handleAPIGWv2CreateAuthorizer(w http.ResponseWriter, r *http.Request) {
	apiId := sim.PathParam(r, "apiId")
	if _, ok := apigwv2Apis.Get(apiId); !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid API identifier")
		return
	}
	var req struct {
		Name                           string            `json:"Name"`
		AuthorizerType                 string            `json:"AuthorizerType"`
		AuthorizerUri                  string            `json:"AuthorizerUri"`
		AuthorizerCredentialsArn       string            `json:"AuthorizerCredentialsArn"`
		AuthorizerPayloadFormatVersion string            `json:"AuthorizerPayloadFormatVersion"`
		AuthorizerResultTtlInSeconds   int               `json:"AuthorizerResultTtlInSeconds"`
		EnableSimpleResponses          bool              `json:"EnableSimpleResponses"`
		IdentitySource                 []string          `json:"IdentitySource"`
		IdentityValidationExpression   string            `json:"IdentityValidationExpression"`
		JwtConfiguration               *APIGWv2JWTConfig `json:"JwtConfiguration"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "BadRequestException", err.Error(), http.StatusBadRequest)
		return
	}
	a := APIGWv2Authorizer{
		AuthorizerId:                   apigwRandomLower(10),
		ApiId:                          apiId,
		Name:                           req.Name,
		AuthorizerType:                 req.AuthorizerType,
		AuthorizerUri:                  req.AuthorizerUri,
		AuthorizerCredentialsArn:       req.AuthorizerCredentialsArn,
		AuthorizerPayloadFormatVersion: req.AuthorizerPayloadFormatVersion,
		AuthorizerResultTtlInSeconds:   req.AuthorizerResultTtlInSeconds,
		EnableSimpleResponses:          req.EnableSimpleResponses,
		IdentitySource:                 req.IdentitySource,
		IdentityValidationExpression:   req.IdentityValidationExpression,
		JwtConfiguration:               req.JwtConfiguration,
	}
	api, _ := apigwv2Apis.Get(apiId)
	if msg := apigwv2ValidateAuthorizer(api, a); msg != "" {
		apigwv2BadRequest(w, "%s", msg)
		return
	}
	apigwv2Authorizers.Put(apigwv2StoreKey(apiId, a.AuthorizerId), a)
	apigwv2Changed(apiId)
	sim.WriteJSON(w, http.StatusCreated, a)
}

func handleAPIGWv2ListAuthorizers(w http.ResponseWriter, r *http.Request) {
	apiId := sim.PathParam(r, "apiId")
	var out []APIGWv2Authorizer
	for _, a := range apigwv2Authorizers.List() {
		if a.ApiId == apiId {
			out = append(out, a)
		}
	}
	if out == nil {
		out = []APIGWv2Authorizer{}
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{"items": out})
}

func handleAPIGWv2GetAuthorizer(w http.ResponseWriter, r *http.Request) {
	apiId := sim.PathParam(r, "apiId")
	authorizerId := sim.PathParam(r, "authorizerId")
	a, ok := apigwv2Authorizers.Get(apigwv2StoreKey(apiId, authorizerId))
	if !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound,
			"Invalid Authorizer identifier specified %s", authorizerId)
		return
	}
	sim.WriteJSON(w, http.StatusOK, a)
}

func handleAPIGWv2UpdateAuthorizer(w http.ResponseWriter, r *http.Request) {
	apiId := sim.PathParam(r, "apiId")
	authorizerId := sim.PathParam(r, "authorizerId")
	a, ok := apigwv2Authorizers.Get(apigwv2StoreKey(apiId, authorizerId))
	if !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound,
			"Invalid Authorizer identifier specified %s", authorizerId)
		return
	}
	var req struct {
		Name                           *string           `json:"Name"`
		AuthorizerType                 *string           `json:"AuthorizerType"`
		AuthorizerUri                  *string           `json:"AuthorizerUri"`
		AuthorizerCredentialsArn       *string           `json:"AuthorizerCredentialsArn"`
		AuthorizerPayloadFormatVersion *string           `json:"AuthorizerPayloadFormatVersion"`
		AuthorizerResultTtlInSeconds   *int              `json:"AuthorizerResultTtlInSeconds"`
		EnableSimpleResponses          *bool             `json:"EnableSimpleResponses"`
		IdentitySource                 []string          `json:"IdentitySource"`
		IdentityValidationExpression   *string           `json:"IdentityValidationExpression"`
		JwtConfiguration               *APIGWv2JWTConfig `json:"JwtConfiguration"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "BadRequestException", err.Error(), http.StatusBadRequest)
		return
	}
	if req.Name != nil {
		a.Name = *req.Name
	}
	if req.AuthorizerType != nil {
		a.AuthorizerType = *req.AuthorizerType
	}
	if req.AuthorizerUri != nil {
		a.AuthorizerUri = *req.AuthorizerUri
	}
	if req.AuthorizerCredentialsArn != nil {
		a.AuthorizerCredentialsArn = *req.AuthorizerCredentialsArn
	}
	if req.AuthorizerPayloadFormatVersion != nil {
		a.AuthorizerPayloadFormatVersion = *req.AuthorizerPayloadFormatVersion
	}
	if req.AuthorizerResultTtlInSeconds != nil {
		a.AuthorizerResultTtlInSeconds = *req.AuthorizerResultTtlInSeconds
	}
	if req.EnableSimpleResponses != nil {
		a.EnableSimpleResponses = *req.EnableSimpleResponses
	}
	if req.IdentitySource != nil {
		a.IdentitySource = req.IdentitySource
	}
	if req.IdentityValidationExpression != nil {
		a.IdentityValidationExpression = *req.IdentityValidationExpression
	}
	if req.JwtConfiguration != nil {
		a.JwtConfiguration = req.JwtConfiguration
	}
	api, _ := apigwv2Apis.Get(apiId)
	if msg := apigwv2ValidateAuthorizer(api, a); msg != "" {
		apigwv2BadRequest(w, "%s", msg)
		return
	}
	apigwv2Authorizers.Put(apigwv2StoreKey(apiId, authorizerId), a)
	apigwv2Changed(apiId)
	sim.WriteJSON(w, http.StatusOK, a)
}

func handleAPIGWv2DeleteAuthorizer(w http.ResponseWriter, r *http.Request) {
	apiId := sim.PathParam(r, "apiId")
	authorizerId := sim.PathParam(r, "authorizerId")
	if _, ok := apigwv2Authorizers.Get(apigwv2StoreKey(apiId, authorizerId)); !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound,
			"Invalid Authorizer identifier specified %s", authorizerId)
		return
	}
	for _, rt := range apigwv2Routes.List() {
		if rt.ApiId == apiId && rt.AuthorizerId == authorizerId {
			apigwv2BadRequest(w, "Authorizer %s is attached to route %s; detach it first", authorizerId, rt.RouteId)
			return
		}
	}
	apigwv2Authorizers.Delete(apigwv2StoreKey(apiId, authorizerId))
	apigwv2Changed(apiId)
	w.WriteHeader(http.StatusNoContent)
}

func handleAPIGWv2CreateModel(w http.ResponseWriter, r *http.Request) {
	apiId := sim.PathParam(r, "apiId")
	if _, ok := apigwv2Apis.Get(apiId); !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid API identifier")
		return
	}
	var req struct {
		Name        string `json:"Name"`
		Description string `json:"Description"`
		Schema      string `json:"Schema"`
		ContentType string `json:"ContentType"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "BadRequestException", err.Error(), http.StatusBadRequest)
		return
	}
	m := APIGWv2Model{
		ModelId:     apigwRandomLower(10),
		ApiId:       apiId,
		Name:        req.Name,
		Description: req.Description,
		Schema:      req.Schema,
		ContentType: req.ContentType,
	}
	apigwv2Models.Put(apigwv2StoreKey(apiId, m.ModelId), m)
	sim.WriteJSON(w, http.StatusCreated, m)
}

func handleAPIGWv2ListModels(w http.ResponseWriter, r *http.Request) {
	apiId := sim.PathParam(r, "apiId")
	var out []APIGWv2Model
	for _, m := range apigwv2Models.List() {
		if m.ApiId == apiId {
			out = append(out, m)
		}
	}
	if out == nil {
		out = []APIGWv2Model{}
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{"items": out})
}

func handleAPIGWv2GetModel(w http.ResponseWriter, r *http.Request) {
	apiId := sim.PathParam(r, "apiId")
	modelId := sim.PathParam(r, "modelId")
	m, ok := apigwv2Models.Get(apigwv2StoreKey(apiId, modelId))
	if !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound,
			"Invalid Model identifier specified %s", modelId)
		return
	}
	sim.WriteJSON(w, http.StatusOK, m)
}

func handleAPIGWv2DeleteModel(w http.ResponseWriter, r *http.Request) {
	apiId := sim.PathParam(r, "apiId")
	modelId := sim.PathParam(r, "modelId")
	if !apigwv2Models.Delete(apigwv2StoreKey(apiId, modelId)) {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound,
			"Invalid Model identifier specified %s", modelId)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func handleAPIGWv2CreateVpcLink(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name             string            `json:"Name"`
		SecurityGroupIds []string          `json:"SecurityGroupIds"`
		SubnetIds        []string          `json:"SubnetIds"`
		Tags             map[string]string `json:"Tags"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "BadRequestException", err.Error(), http.StatusBadRequest)
		return
	}
	v := APIGWv2VpcLink{
		VpcLinkId:        apigwRandomLower(10),
		Name:             req.Name,
		SecurityGroupIds: append([]string{}, req.SecurityGroupIds...),
		SubnetIds:        req.SubnetIds,
		Tags:             req.Tags,
		CreatedDate:      time.Now().UTC().Format(time.RFC3339),
		VpcLinkStatus:    "PENDING",
		VpcLinkVersion:   "V2",
	}
	apigwv2VpcLinks.Put(v.VpcLinkId, v)
	go apigwv2ProvisionVpcLink(v.VpcLinkId)
	sim.WriteJSON(w, http.StatusCreated, v)
}

func handleAPIGWv2ListVpcLinks(w http.ResponseWriter, r *http.Request) {
	all := apigwv2VpcLinks.List()
	if all == nil {
		all = []APIGWv2VpcLink{}
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{"items": all})
}

func handleAPIGWv2GetVpcLink(w http.ResponseWriter, r *http.Request) {
	v, ok := apigwv2VpcLinks.Get(sim.PathParam(r, "vpcLinkId"))
	if !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid VPC link identifier specified")
		return
	}
	sim.WriteJSON(w, http.StatusOK, v)
}

func handleAPIGWv2DeleteVpcLink(w http.ResponseWriter, r *http.Request) {
	v, ok := apigwv2VpcLinks.Get(sim.PathParam(r, "vpcLinkId"))
	if !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid VPC link identifier specified")
		return
	}
	apigwv2ReleaseVpcLink(v)
	w.WriteHeader(http.StatusAccepted)
}
