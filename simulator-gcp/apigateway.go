package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/e6qu/sockerless-cloud/sim"
)

type APIGWApi struct {
	Name        string            `json:"name"` // projects/{p}/locations/global/apis/{api}
	DisplayName string            `json:"displayName,omitempty"`
	CreateTime  string            `json:"createTime,omitempty"`
	State       string            `json:"state,omitempty"`
	Labels      map[string]string `json:"labels,omitempty"`
}

type APIGWApiConfig struct {
	Name        string            `json:"name"` // projects/{p}/locations/global/apis/{api}/configs/{cfg}
	DisplayName string            `json:"displayName,omitempty"`
	CreateTime  string            `json:"createTime,omitempty"`
	State       string            `json:"state,omitempty"`
	Labels      map[string]string `json:"labels,omitempty"`
	// openapiDocuments is ForceNew on google_api_gateway_api_config; the read
	// must echo it back or terraform plans a replacement on every refresh.
	OpenapiDocuments      json.RawMessage     `json:"openapiDocuments,omitempty"`
	GatewayServiceAccount string              `json:"gatewayServiceAccount,omitempty"`
	GatewayConfig         *APIGWGatewayConfig `json:"gatewayConfig,omitempty"`
}

// APIGWGatewayConfig is v1beta's gatewayConfig, which v1 does not publish.
type APIGWGatewayConfig struct {
	BackendConfig *struct {
		GoogleServiceAccount string `json:"googleServiceAccount,omitempty"`
	} `json:"backendConfig,omitempty"`
}

// apigwConfigView is c as the API version r addresses publishes it.
func apigwConfigView(r *http.Request, c APIGWApiConfig) APIGWApiConfig {
	if strings.HasPrefix(r.URL.Path, "/v1/") {
		c.GatewayConfig = nil
	}
	return c
}

type APIGWGateway struct {
	Name            string            `json:"name"` // projects/{p}/locations/{loc}/gateways/{gw}
	DisplayName     string            `json:"displayName,omitempty"`
	ApiConfig       string            `json:"apiConfig,omitempty"`
	CreateTime      string            `json:"createTime,omitempty"`
	State           string            `json:"state,omitempty"`
	DefaultHostname string            `json:"defaultHostname,omitempty"`
	Labels          map[string]string `json:"labels,omitempty"`
}

var (
	apigwApis     sim.Store[APIGWApi]
	apigwConfigs  sim.Store[APIGWApiConfig]
	apigwGateways sim.Store[APIGWGateway]
)

// apigwType is the type URL of message in the API version r addresses.
func apigwType(r *http.Request, message string) string {
	version, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	return "type.googleapis.com/google.cloud.apigateway." + version + "." + message
}

func apigatewayLRO(r *http.Request, project, location, target string, resource any, typeName string) Operation {
	return newLRO(project, location, resource, typeName,
		gcpStandardOperationMetadata(apigwType(r, "OperationMetadata"), gcpOperationVerb(r), target))
}

// apigatewayFailedLRO is an operation that ended in err, as a config whose
// documents the service cannot serve ends.
func apigatewayFailedLRO(r *http.Request, project, location, target string, err error) Operation {
	op := apigatewayLRO(r, project, location, target, nil, "type.googleapis.com/google.protobuf.Empty")
	op.Response = nil
	op.Error = &OperationError{Code: 3, Message: err.Error()}
	if crOperations != nil {
		crOperations.Put(op.Name, op)
	}
	return op
}

// apigwCheckDeployable refuses a gateway an API config cannot serve: one that
// does not exist, did not become active, or names a backend deadline past a
// gateway's maximum (api-gateway-oasv2-extensions.md.gz).
func apigwCheckDeployable(w http.ResponseWriter, configName string) bool {
	config, ok := apigwConfigs.Get(configName)
	if !ok {
		GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "api config not found: %s", configName)
		return false
	}
	if config.State != "ACTIVE" {
		GCPErrorf(w, http.StatusBadRequest, "FAILED_PRECONDITION", "api config %s is %s, not ACTIVE", configName, config.State)
		return false
	}
	if service, ok := apigwServices.Get(configName); ok && service.longestDeadline() > apigwMaxDeadline {
		GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT",
			"api config %s names a backend deadline of %g seconds; a gateway allows at most %g", configName, service.longestDeadline(), apigwMaxDeadline)
		return false
	}
	return true
}

func registerGCPAPIGateway(srv *sim.Server) {
	apigwApis = sim.MakeStore[APIGWApi](srv.DB(), "gcp_apigw_apis")
	apigwConfigs = sim.MakeStore[APIGWApiConfig](srv.DB(), "gcp_apigw_configs")
	apigwGateways = sim.MakeStore[APIGWGateway](srv.DB(), "gcp_apigw_gateways")
	registerGCPAPIGatewayServing(srv)

	// API Gateway publishes v1, which the Go client and gcloud speak, and
	// v1beta, which the Terraform provider speaks. v1 shares
	// projects.locations.list and get with Eventarc, which tells the two apart
	// by host.
	srv.HandleFunc("GET /v1beta/projects/{project}/locations", handleAPIGWListLocations)
	srv.HandleFunc("GET /v1beta/projects/{project}/locations/{location}", handleAPIGWGetLocation)

	srv.HandleFunc("POST /v1/projects/{project}/locations/global/apis", handleGCPAPIGWCreateApi)
	srv.HandleFunc("GET /v1/projects/{project}/locations/global/apis/{api}", handleGCPAPIGWGetApi)
	srv.HandleFunc("GET /v1/projects/{project}/locations/global/apis", handleGCPAPIGWListApis)
	srv.HandleFunc("PATCH /v1/projects/{project}/locations/global/apis/{api}", handleGCPAPIGWPatchApi)
	srv.HandleFunc("DELETE /v1/projects/{project}/locations/global/apis/{api}", handleGCPAPIGWDeleteApi)

	srv.HandleFunc("POST /v1/projects/{project}/locations/global/apis/{api}/configs", handleGCPAPIGWCreateConfig)
	srv.HandleFunc("GET /v1/projects/{project}/locations/global/apis/{api}/configs/{cfg}", handleGCPAPIGWGetConfig)
	srv.HandleFunc("GET /v1/projects/{project}/locations/global/apis/{api}/configs", handleGCPAPIGWListConfigs)
	srv.HandleFunc("PATCH /v1/projects/{project}/locations/global/apis/{api}/configs/{cfg}", handleGCPAPIGWPatchConfig)
	srv.HandleFunc("DELETE /v1/projects/{project}/locations/global/apis/{api}/configs/{cfg}", handleGCPAPIGWDeleteConfig)

	srv.HandleFunc("POST /v1/projects/{project}/locations/{location}/gateways", handleGCPAPIGWCreateGateway)
	srv.HandleFunc("GET /v1/projects/{project}/locations/{location}/gateways/{gw}", handleGCPAPIGWGetGateway)
	srv.HandleFunc("GET /v1/projects/{project}/locations/{location}/gateways", handleGCPAPIGWListGateways)
	srv.HandleFunc("PATCH /v1/projects/{project}/locations/{location}/gateways/{gw}", handleGCPAPIGWPatchGateway)
	srv.HandleFunc("DELETE /v1/projects/{project}/locations/{location}/gateways/{gw}", handleGCPAPIGWDeleteGateway)

	// ServeMux cannot match `{id}:setIamPolicy`, so one wildcard captures a
	// resource's ID and its verb, and apigwIAM splits them on `:`.
	srv.HandleFunc("POST /v1/projects/{project}/locations/global/apis/{apiAction}", handleGCPAPIGWApiIAM)
	srv.HandleFunc("POST /v1/projects/{project}/locations/global/apis/{api}/configs/{cfgAction}", handleGCPAPIGWConfigIAM)
	srv.HandleFunc("POST /v1/projects/{project}/locations/{location}/gateways/{gwAction}", handleGCPAPIGWGatewayIAM)

	srv.HandleFunc("POST /v1beta/projects/{project}/locations/global/apis", handleGCPAPIGWCreateApi)
	srv.HandleFunc("GET /v1beta/projects/{project}/locations/global/apis/{api}", handleGCPAPIGWGetApi)
	srv.HandleFunc("GET /v1beta/projects/{project}/locations/global/apis", handleGCPAPIGWListApis)
	srv.HandleFunc("PATCH /v1beta/projects/{project}/locations/global/apis/{api}", handleGCPAPIGWPatchApi)
	srv.HandleFunc("DELETE /v1beta/projects/{project}/locations/global/apis/{api}", handleGCPAPIGWDeleteApi)

	srv.HandleFunc("POST /v1beta/projects/{project}/locations/global/apis/{api}/configs", handleGCPAPIGWCreateConfig)
	srv.HandleFunc("GET /v1beta/projects/{project}/locations/global/apis/{api}/configs/{cfg}", handleGCPAPIGWGetConfig)
	srv.HandleFunc("GET /v1beta/projects/{project}/locations/global/apis/{api}/configs", handleGCPAPIGWListConfigs)
	srv.HandleFunc("PATCH /v1beta/projects/{project}/locations/global/apis/{api}/configs/{cfg}", handleGCPAPIGWPatchConfig)
	srv.HandleFunc("DELETE /v1beta/projects/{project}/locations/global/apis/{api}/configs/{cfg}", handleGCPAPIGWDeleteConfig)

	srv.HandleFunc("POST /v1beta/projects/{project}/locations/{location}/gateways", handleGCPAPIGWCreateGateway)
	srv.HandleFunc("GET /v1beta/projects/{project}/locations/{location}/gateways/{gw}", handleGCPAPIGWGetGateway)
	srv.HandleFunc("GET /v1beta/projects/{project}/locations/{location}/gateways", handleGCPAPIGWListGateways)
	srv.HandleFunc("PATCH /v1beta/projects/{project}/locations/{location}/gateways/{gw}", handleGCPAPIGWPatchGateway)
	srv.HandleFunc("DELETE /v1beta/projects/{project}/locations/{location}/gateways/{gw}", handleGCPAPIGWDeleteGateway)

	srv.HandleFunc("POST /v1beta/projects/{project}/locations/global/apis/{apiAction}", handleGCPAPIGWApiIAM)
	srv.HandleFunc("POST /v1beta/projects/{project}/locations/global/apis/{api}/configs/{cfgAction}", handleGCPAPIGWConfigIAM)
	srv.HandleFunc("POST /v1beta/projects/{project}/locations/{location}/gateways/{gwAction}", handleGCPAPIGWGatewayIAM)
}

// apigwIAM serves getIamPolicy, setIamPolicy and testIamPermissions on the
// API Gateway resource named parent + "/" + idAction, where idAction is the
// resource's ID and the method's verb after a colon.
func apigwIAM(w http.ResponseWriter, r *http.Request, parent, idAction string) {
	id, action, found := strings.Cut(idAction, ":")
	if !found || (r.Method == http.MethodGet) != (action == "getIamPolicy") {
		GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "unknown method %q on %s", action, parent+"/"+id)
		return
	}
	switch action {
	case "getIamPolicy", "setIamPolicy", "testIamPermissions":
		handleResourceIAM(w, r, gcpResourcePolicies, parent+"/"+id, action)
	default:
		GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "unknown method %q on %s", action, parent+"/"+id)
	}
}

func handleGCPAPIGWApiIAM(w http.ResponseWriter, r *http.Request) {
	apigwIAM(w, r, apigwAPIsParent(r), sim.PathParam(r, "apiAction"))
}

func handleGCPAPIGWConfigIAM(w http.ResponseWriter, r *http.Request) {
	apigwIAM(w, r, apigwConfigsParent(r), sim.PathParam(r, "cfgAction"))
}

func handleGCPAPIGWGatewayIAM(w http.ResponseWriter, r *http.Request) {
	apigwIAM(w, r, apigwGatewaysParent(r), sim.PathParam(r, "gwAction"))
}

func apigwAPIsParent(r *http.Request) string {
	return fmt.Sprintf("projects/%s/locations/global/apis", sim.PathParam(r, "project"))
}

func apigwConfigsParent(r *http.Request) string {
	return apigwAPIsParent(r) + "/" + sim.PathParam(r, "api") + "/configs"
}

func apigwGatewaysParent(r *http.Request) string {
	return fmt.Sprintf("projects/%s/locations/%s/gateways", sim.PathParam(r, "project"), sim.PathParam(r, "location"))
}

func handleGCPAPIGWCreateApi(w http.ResponseWriter, r *http.Request) {
	project := sim.PathParam(r, "project")
	apiId := r.URL.Query().Get("apiId")
	if apiId == "" {
		GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "apiId query param is required")
		return
	}
	var req APIGWApi
	if err := sim.ReadJSON(r, &req); err != nil {
		GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "%s", err.Error())
		return
	}
	name := fmt.Sprintf("projects/%s/locations/global/apis/%s", project, apiId)
	api := APIGWApi{
		Name:        name,
		DisplayName: defaultStr(req.DisplayName, apiId),
		CreateTime:  nowTimestamp(),
		State:       "ACTIVE",
		Labels:      req.Labels,
	}
	apigwApis.Put(name, api)
	op := apigatewayLRO(r, project, "global", name, api, apigwType(r, "Api"))
	sim.WriteJSON(w, http.StatusOK, op)
}

func handleGCPAPIGWGetApi(w http.ResponseWriter, r *http.Request) {
	if strings.Contains(sim.PathParam(r, "api"), ":") {
		apigwIAM(w, r, apigwAPIsParent(r), sim.PathParam(r, "api"))
		return
	}
	name := fmt.Sprintf("projects/%s/locations/global/apis/%s", sim.PathParam(r, "project"), sim.PathParam(r, "api"))
	api, ok := apigwApis.Get(name)
	if !ok {
		GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "api not found: %s", name)
		return
	}
	sim.WriteJSON(w, http.StatusOK, api)
}

func handleGCPAPIGWListApis(w http.ResponseWriter, r *http.Request) {
	prefix := fmt.Sprintf("projects/%s/locations/global/apis/", sim.PathParam(r, "project"))
	var out []APIGWApi
	for _, a := range apigwApis.List() {
		if strings.HasPrefix(a.Name, prefix) && !strings.Contains(strings.TrimPrefix(a.Name, prefix), "/") {
			out = append(out, a)
		}
	}
	if out == nil {
		out = []APIGWApi{}
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{"apis": out})
}

func handleGCPAPIGWPatchApi(w http.ResponseWriter, r *http.Request) {
	project := sim.PathParam(r, "project")
	name := fmt.Sprintf("projects/%s/locations/global/apis/%s", project, sim.PathParam(r, "api"))
	api, ok := apigwApis.Get(name)
	if !ok {
		GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "api not found: %s", name)
		return
	}
	var req APIGWApi
	if err := sim.ReadJSON(r, &req); err != nil {
		GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "%s", err.Error())
		return
	}
	if req.DisplayName != "" {
		api.DisplayName = req.DisplayName
	}
	if req.Labels != nil {
		api.Labels = req.Labels
	}
	apigwApis.Put(name, api)
	op := apigatewayLRO(r, project, "global", name, api, apigwType(r, "Api"))
	sim.WriteJSON(w, http.StatusOK, op)
}

func handleGCPAPIGWDeleteApi(w http.ResponseWriter, r *http.Request) {
	project := sim.PathParam(r, "project")
	name := fmt.Sprintf("projects/%s/locations/global/apis/%s", project, sim.PathParam(r, "api"))
	if !apigwApis.Delete(name) {
		GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "api not found: %s", name)
		return
	}
	op := apigatewayLRO(r, project, "global", name, nil, "type.googleapis.com/google.protobuf.Empty")
	sim.WriteJSON(w, http.StatusOK, op)
}

func handleGCPAPIGWCreateConfig(w http.ResponseWriter, r *http.Request) {
	project := sim.PathParam(r, "project")
	api := sim.PathParam(r, "api")
	cfgId := r.URL.Query().Get("apiConfigId")
	if cfgId == "" {
		GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "apiConfigId query param is required")
		return
	}
	var req APIGWApiConfig
	if err := sim.ReadJSON(r, &req); err != nil {
		GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "%s", err.Error())
		return
	}
	name := fmt.Sprintf("projects/%s/locations/global/apis/%s/configs/%s", project, api, cfgId)
	service, parseErr := apigwParseOpenAPIDocuments(req.OpenapiDocuments)
	c := APIGWApiConfig{
		Name:                  name,
		DisplayName:           defaultStr(req.DisplayName, cfgId),
		CreateTime:            nowTimestamp(),
		State:                 "ACTIVE",
		Labels:                req.Labels,
		OpenapiDocuments:      req.OpenapiDocuments,
		GatewayServiceAccount: req.GatewayServiceAccount,
		GatewayConfig:         apigwConfigView(r, req).GatewayConfig,
	}
	if parseErr != nil {
		c.State = "FAILED"
		apigwConfigs.Put(name, c)
		sim.WriteJSON(w, http.StatusOK, apigatewayFailedLRO(r, project, "global", name, parseErr))
		return
	}
	apigwServices.Put(name, service)
	apigwConfigs.Put(name, c)
	op := apigatewayLRO(r, project, "global", name, apigwConfigView(r, c), apigwType(r, "ApiConfig"))
	sim.WriteJSON(w, http.StatusOK, op)
}

func handleGCPAPIGWGetConfig(w http.ResponseWriter, r *http.Request) {
	if strings.Contains(sim.PathParam(r, "cfg"), ":") {
		apigwIAM(w, r, apigwConfigsParent(r), sim.PathParam(r, "cfg"))
		return
	}
	name := fmt.Sprintf("projects/%s/locations/global/apis/%s/configs/%s",
		sim.PathParam(r, "project"), sim.PathParam(r, "api"), sim.PathParam(r, "cfg"))
	c, ok := apigwConfigs.Get(name)
	if !ok {
		GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "config not found: %s", name)
		return
	}
	sim.WriteJSON(w, http.StatusOK, apigwConfigView(r, c))
}

func handleGCPAPIGWListConfigs(w http.ResponseWriter, r *http.Request) {
	prefix := fmt.Sprintf("projects/%s/locations/global/apis/%s/configs/", sim.PathParam(r, "project"), sim.PathParam(r, "api"))
	var out []APIGWApiConfig
	for _, c := range apigwConfigs.List() {
		if strings.HasPrefix(c.Name, prefix) {
			out = append(out, apigwConfigView(r, c))
		}
	}
	if out == nil {
		out = []APIGWApiConfig{}
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{"apiConfigs": out})
}

func handleGCPAPIGWPatchConfig(w http.ResponseWriter, r *http.Request) {
	project := sim.PathParam(r, "project")
	name := fmt.Sprintf("projects/%s/locations/global/apis/%s/configs/%s",
		project, sim.PathParam(r, "api"), sim.PathParam(r, "cfg"))
	c, ok := apigwConfigs.Get(name)
	if !ok {
		GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "config not found: %s", name)
		return
	}
	var req APIGWApiConfig
	if err := sim.ReadJSON(r, &req); err != nil {
		GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "%s", err.Error())
		return
	}
	if req.DisplayName != "" {
		c.DisplayName = req.DisplayName
	}
	if req.Labels != nil {
		c.Labels = req.Labels
	}
	apigwConfigs.Put(name, c)
	op := apigatewayLRO(r, project, "global", name, apigwConfigView(r, c), apigwType(r, "ApiConfig"))
	sim.WriteJSON(w, http.StatusOK, op)
}

func handleGCPAPIGWDeleteConfig(w http.ResponseWriter, r *http.Request) {
	project := sim.PathParam(r, "project")
	name := fmt.Sprintf("projects/%s/locations/global/apis/%s/configs/%s",
		project, sim.PathParam(r, "api"), sim.PathParam(r, "cfg"))
	if !apigwConfigs.Delete(name) {
		GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "config not found: %s", name)
		return
	}
	apigwServices.Delete(name)
	op := apigatewayLRO(r, project, "global", name, nil, "type.googleapis.com/google.protobuf.Empty")
	sim.WriteJSON(w, http.StatusOK, op)
}

func handleGCPAPIGWCreateGateway(w http.ResponseWriter, r *http.Request) {
	project := sim.PathParam(r, "project")
	location := sim.PathParam(r, "location")
	gwId := r.URL.Query().Get("gatewayId")
	if gwId == "" {
		GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "gatewayId query param is required")
		return
	}
	var req APIGWGateway
	if err := sim.ReadJSON(r, &req); err != nil {
		GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "%s", err.Error())
		return
	}
	name := fmt.Sprintf("projects/%s/locations/%s/gateways/%s", project, location, gwId)
	hostname, served := apigwNewDefaultHostname(gwId, location)
	if !served {
		GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "API Gateway does not serve gateways in location %s", location)
		return
	}
	if !apigwCheckDeployable(w, req.ApiConfig) {
		return
	}
	g := APIGWGateway{
		Name:            name,
		DisplayName:     defaultStr(req.DisplayName, gwId),
		ApiConfig:       req.ApiConfig,
		CreateTime:      nowTimestamp(),
		State:           "ACTIVE",
		DefaultHostname: hostname,
		Labels:          req.Labels,
	}
	apigwGateways.Put(name, g)
	op := apigatewayLRO(r, project, location, name, g, apigwType(r, "Gateway"))
	sim.WriteJSON(w, http.StatusOK, op)
}

func handleGCPAPIGWGetGateway(w http.ResponseWriter, r *http.Request) {
	// getIamPolicy is a GET on the gateway with the verb after the colon,
	// which the wildcard captures along with the gateway's ID.
	if strings.Contains(sim.PathParam(r, "gw"), ":") {
		apigwIAM(w, r, apigwGatewaysParent(r), sim.PathParam(r, "gw"))
		return
	}
	name := fmt.Sprintf("projects/%s/locations/%s/gateways/%s",
		sim.PathParam(r, "project"), sim.PathParam(r, "location"), sim.PathParam(r, "gw"))
	g, ok := apigwGateways.Get(name)
	if !ok {
		GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "gateway not found: %s", name)
		return
	}
	sim.WriteJSON(w, http.StatusOK, g)
}

func handleGCPAPIGWListGateways(w http.ResponseWriter, r *http.Request) {
	prefix := fmt.Sprintf("projects/%s/locations/%s/gateways/", sim.PathParam(r, "project"), sim.PathParam(r, "location"))
	var out []APIGWGateway
	for _, g := range apigwGateways.List() {
		if strings.HasPrefix(g.Name, prefix) {
			out = append(out, g)
		}
	}
	if out == nil {
		out = []APIGWGateway{}
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{"gateways": out})
}

func handleGCPAPIGWPatchGateway(w http.ResponseWriter, r *http.Request) {
	project := sim.PathParam(r, "project")
	location := sim.PathParam(r, "location")
	name := fmt.Sprintf("projects/%s/locations/%s/gateways/%s", project, location, sim.PathParam(r, "gw"))
	g, ok := apigwGateways.Get(name)
	if !ok {
		GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "gateway not found: %s", name)
		return
	}
	var req APIGWGateway
	if err := sim.ReadJSON(r, &req); err != nil {
		GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "%s", err.Error())
		return
	}
	if req.DisplayName != "" {
		g.DisplayName = req.DisplayName
	}
	if req.ApiConfig != "" {
		if !apigwCheckDeployable(w, req.ApiConfig) {
			return
		}
		g.ApiConfig = req.ApiConfig
	}
	if req.Labels != nil {
		g.Labels = req.Labels
	}
	apigwGateways.Put(name, g)
	op := apigatewayLRO(r, project, location, name, g, apigwType(r, "Gateway"))
	sim.WriteJSON(w, http.StatusOK, op)
}

func handleGCPAPIGWDeleteGateway(w http.ResponseWriter, r *http.Request) {
	project := sim.PathParam(r, "project")
	location := sim.PathParam(r, "location")
	name := fmt.Sprintf("projects/%s/locations/%s/gateways/%s", project, location, sim.PathParam(r, "gw"))
	if !apigwGateways.Delete(name) {
		GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "gateway not found: %s", name)
		return
	}
	op := apigatewayLRO(r, project, location, name, nil, "type.googleapis.com/google.protobuf.Empty")
	sim.WriteJSON(w, http.StatusOK, op)
}

// apigwLocationIDs are the locations API Gateway holds resources in: global,
// where APIs and their configs live, and the regions that serve gateways.
func apigwLocationIDs() []string {
	ids := []string{"global"}
	for region := range apigwRegionCodes {
		ids = append(ids, region)
	}
	slices.Sort(ids)
	return ids
}

func apigwLocation(project, id string) map[string]any {
	return map[string]any{"name": fmt.Sprintf("projects/%s/locations/%s", project, id), "locationId": id}
}

func handleAPIGWListLocations(w http.ResponseWriter, r *http.Request) {
	project := sim.PathParam(r, "project")
	var locations []map[string]any
	for _, id := range apigwLocationIDs() {
		locations = append(locations, apigwLocation(project, id))
	}
	page, next, ok := paginateList(w, r, locations, gcpAsc(gcpField("name")))
	if !ok {
		return
	}
	resp := map[string]any{"locations": page}
	if next != "" {
		resp["nextPageToken"] = next
	}
	sim.WriteJSON(w, http.StatusOK, resp)
}

func handleAPIGWGetLocation(w http.ResponseWriter, r *http.Request) {
	project, location := sim.PathParam(r, "project"), sim.PathParam(r, "location")
	if !slices.Contains(apigwLocationIDs(), location) {
		GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "location %s not found", location)
		return
	}
	sim.WriteJSON(w, http.StatusOK, apigwLocation(project, location))
}
