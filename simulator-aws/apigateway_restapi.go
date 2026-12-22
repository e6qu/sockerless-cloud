package main

import (
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	sim "github.com/e6qu/sockerless-cloud/sim"
)

const apigwMaxCompressionSize = 10485760

var (
	apigwEndpointTypes       = []string{"REGIONAL", "EDGE", "PRIVATE"}
	apigwIPAddressTypes      = []string{"ipv4", "dualstack"}
	apigwAPIKeySources       = []string{"HEADER", "AUTHORIZER"}
	apigwEndpointAccessModes = []string{"BASIC", "STRICT"}
	apigwSecurityPolicies    = []string{
		"TLS_1_0", "TLS_1_2",
		"SecurityPolicy_TLS13_1_3_2025_09", "SecurityPolicy_TLS13_1_3_FIPS_2025_09",
		"SecurityPolicy_TLS13_1_2_PFS_PQ_2025_09", "SecurityPolicy_TLS13_1_2_FIPS_PQ_2025_09",
		"SecurityPolicy_TLS13_1_2_FIPS_PFS_PQ_2025_09", "SecurityPolicy_TLS13_1_2_Ext2_PQ_2025_09",
		"SecurityPolicy_TLS13_1_2_Ext2_FIPS_PQ_2025_09", "SecurityPolicy_TLS13_1_2_PQ_2025_09",
		"SecurityPolicy_TLS13_1_2_2021_06", "SecurityPolicy_TLS13_2025_EDGE",
		"SecurityPolicy_TLS12_PFS_2025_EDGE", "SecurityPolicy_TLS12_2018_EDGE",
	}
)

type apigwCreateRestApiRequest struct {
	Name                      string                      `json:"name"`
	Description               *string                     `json:"description"`
	Version                   string                      `json:"version"`
	CloneFrom                 string                      `json:"cloneFrom"`
	BinaryMediaTypes          []string                    `json:"binaryMediaTypes"`
	MinimumCompressionSize    *int                        `json:"minimumCompressionSize"`
	ApiKeySource              string                      `json:"apiKeySource"`
	EndpointConfiguration     *APIGWEndpointConfiguration `json:"endpointConfiguration"`
	Policy                    string                      `json:"policy"`
	Tags                      map[string]string           `json:"tags"`
	DisableExecuteApiEndpoint bool                        `json:"disableExecuteApiEndpoint"`
	SecurityPolicy            string                      `json:"securityPolicy"`
	EndpointAccessMode        string                      `json:"endpointAccessMode"`
}

const (
	apigwInvalidEndpointType = "Invalid EndpointTypes specified. Valid options are REGIONAL,EDGE,PRIVATE"
	apigwReplaceOnly         = "Invalid patch operation specified. Must be one of: [replace]"
)

// apigwCheckRestApi checks the members CreateRestApi and UpdateRestApi share,
// once defaults are in place.
func apigwCheckRestApi(api *APIGWRestApi) string {
	if api.Name == "" {
		return "Invalid API name specified"
	}
	if !slices.Contains(apigwAPIKeySources, api.ApiKeySource) {
		return fmt.Sprintf("Invalid API key source specified: %s", api.ApiKeySource)
	}
	if n := api.MinimumCompressionSize; n != nil && (*n < 0 || *n > apigwMaxCompressionSize) {
		return fmt.Sprintf("Invalid minimum compression size, must be between 0 and %d", apigwMaxCompressionSize)
	}
	if api.SecurityPolicy != "" && !slices.Contains(apigwSecurityPolicies, api.SecurityPolicy) {
		return fmt.Sprintf("Invalid security policy specified: %s", api.SecurityPolicy)
	}
	if api.EndpointAccessMode != "" && !slices.Contains(apigwEndpointAccessModes, api.EndpointAccessMode) {
		return fmt.Sprintf("Invalid endpoint access mode specified: %s", api.EndpointAccessMode)
	}
	cfg := api.EndpointConfiguration
	if len(cfg.Types) > 1 {
		return "Cannot create an api with multiple Endpoint Types."
	}
	if !slices.Contains(apigwEndpointTypes, cfg.Types[0]) {
		return apigwInvalidEndpointType
	}
	if !slices.Contains(apigwIPAddressTypes, cfg.IpAddressType) {
		return "ipAddressType must be either ipv4 or dualstack."
	}
	private := cfg.Types[0] == "PRIVATE"
	if private && cfg.IpAddressType != "dualstack" {
		return "Only dualstack ipAddressType is supported for Private APIs."
	}
	if !private && len(cfg.VpcEndpointIds) > 0 {
		return "VPC endpoint IDs can only be specified for PRIVATE APIs"
	}
	return ""
}

// apigwDefaultEndpoint fills the members API Gateway defaults: an edge-optimized
// endpoint, IPv4 for public endpoints and dualstack, their only option, for
// private ones.
func apigwDefaultEndpoint(cfg *APIGWEndpointConfiguration) *APIGWEndpointConfiguration {
	out := APIGWEndpointConfiguration{Types: []string{"EDGE"}}
	if cfg != nil {
		out = *cfg
		out.Types = slices.Clone(cfg.Types)
		out.VpcEndpointIds = slices.Clone(cfg.VpcEndpointIds)
	}
	if len(out.Types) == 0 {
		out.Types = []string{"EDGE"}
	}
	if out.IpAddressType == "" {
		out.IpAddressType = "ipv4"
		if out.Types[0] == "PRIVATE" {
			out.IpAddressType = "dualstack"
		}
	}
	return &out
}

// apigwDefaultRestApi fills the members API Gateway sets when a request
// leaves them out.
// apigwRestApiOut is the API as API Gateway answers it, its policy's quotes
// and backslashes escaped once more inside the JSON string, which the
// Terraform provider unquotes when it reads the policy back.
func apigwRestApiOut(api APIGWRestApi) APIGWRestApi {
	api.Policy = strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(api.Policy)
	return api
}

func apigwDefaultRestApi(api *APIGWRestApi) {
	if api.ApiKeySource == "" {
		api.ApiKeySource = "HEADER"
	}
	api.EndpointConfiguration = apigwDefaultEndpoint(api.EndpointConfiguration)
}

func handleAPIGWCreateRestApi(w http.ResponseWriter, r *http.Request) {
	var req apigwCreateRestApiRequest
	if !apigwReadJSON(w, r, &req) {
		return
	}
	api := APIGWRestApi{
		Id:                        apigwRandomLower(10),
		Name:                      req.Name,
		Version:                   req.Version,
		CreatedDate:               time.Now().Unix(),
		BinaryMediaTypes:          req.BinaryMediaTypes,
		MinimumCompressionSize:    req.MinimumCompressionSize,
		ApiKeySource:              req.ApiKeySource,
		EndpointConfiguration:     req.EndpointConfiguration,
		Policy:                    req.Policy,
		DisableExecuteApiEndpoint: req.DisableExecuteApiEndpoint,
		SecurityPolicy:            req.SecurityPolicy,
		EndpointAccessMode:        req.EndpointAccessMode,
		ApiStatus:                 apigwStatusAvailable,
		Tags:                      req.Tags,
	}
	if req.Description != nil {
		if *req.Description == "" {
			AWSError(w, "BadRequestException", "Description cannot be an empty string", http.StatusBadRequest)
			return
		}
		api.Description = *req.Description
	}
	if cfg := req.EndpointConfiguration; cfg != nil && cfg.Types != nil && len(cfg.Types) == 0 {
		AWSError(w, "BadRequestException", "REGIONAL Configuration and EDGE Configuration cannot be both DISABLED.", http.StatusBadRequest)
		return
	}
	apigwDefaultRestApi(&api)
	if msg := apigwCheckRestApi(&api); msg != "" {
		AWSError(w, "BadRequestException", msg, http.StatusBadRequest)
		return
	}
	var source APIGWRestApi
	if req.CloneFrom != "" {
		var ok bool
		if source, ok = apigwRestApis.Get(req.CloneFrom); !ok {
			apigwMissingApi(w, req.CloneFrom)
			return
		}
	}
	// Amazon API Gateway creates the root "/" resource with the API.
	root := APIGWResource{
		Id:        apigwRandomLower(10),
		RestApiId: api.Id,
		Path:      "/",
	}
	api.RootResourceId = root.Id
	apigwResources.Put(api.Id+"/"+root.Id, root)
	if req.CloneFrom != "" {
		apigwCloneRestApi(source, api.Id, root.Id)
	} else {
		apigwPutDefaultModels(api.Id)
	}
	apigwRestApis.Put(api.Id, api)
	apigwPrivateAPIChanged(api)
	sim.WriteJSON(w, http.StatusCreated, apigwRestApiOut(api))
}

// apigwPrivateAPIChanged has the interface endpoint nodes take a change to a
// private API, whose names they serve under its security policy, before the
// change answers.
func apigwPrivateAPIChanged(apis ...APIGWRestApi) {
	if slices.ContainsFunc(apis, apigwPrivate) {
		ec2ReapplyEndpointNodeState("")
	}
}

// apigwCloneRestApi copies the source API's resources, methods, integrations,
// their responses, models, request validators, authorizers and gateway
// responses into the new API. Its own root takes the source root's place;
// every other resource takes a new ID.
func apigwCloneRestApi(src APIGWRestApi, to, toRoot string) {
	from := src.Id
	ids := map[string]string{src.RootResourceId: toRoot}
	resources := apigwResources.ListPrefix(from + "/")
	for _, k := range resources {
		if k.Item.Id != src.RootResourceId {
			ids[k.Item.Id] = apigwChildID()
		}
	}
	for _, k := range resources {
		if k.Item.Id == src.RootResourceId {
			continue
		}
		res := k.Item
		res.Id, res.ParentId, res.RestApiId = ids[res.Id], ids[res.ParentId], to
		apigwResources.Put(to+"/"+res.Id, res)
	}
	byResource := func(rest string) string {
		first, tail, found := strings.Cut(rest, "/")
		if mapped, ok := ids[first]; ok {
			first = mapped
		}
		if !found {
			return first
		}
		return first + "/" + tail
	}
	same := func(rest string) string { return rest }
	apigwCloneKeyed(apigwMethods, from, to, byResource, func(m *APIGWMethod) { m.RestApiId, m.ResourceId = to, ids[m.ResourceId] })
	apigwCloneKeyed(apigwIntegrations, from, to, byResource, func(in *APIGWIntegration) { in.RestApiId, in.ResourceId = to, ids[in.ResourceId] })
	apigwCloneKeyed(apigwMethodResponses, from, to, byResource, func(*APIGWMethodResponse) {})
	apigwCloneKeyed(apigwIntegrationResponses, from, to, byResource, func(*APIGWIntegrationResponse) {})
	apigwCloneKeyed(apigwModels, from, to, same, func(m *APIGWModel) { m.RestApiId = to })
	apigwCloneKeyed(apigwRequestValidators, from, to, same, func(v *APIGWRequestValidator) { v.RestApiId = to })
	apigwCloneKeyed(apigwAuthorizers, from, to, same, func(a *APIGWAuthorizer) { a.RestApiId = to })
	apigwCloneKeyed(apigwGatewayResponses, from, to, same, func(g *APIGWGatewayResponse) { g.RestApiId = to })
}

func apigwCloneKeyed[T any](store sim.Store[T], from, to string, rekey func(string) string, relink func(*T)) {
	for _, k := range store.ListPrefix(from + "/") {
		item := k.Item
		relink(&item)
		store.Put(to+"/"+rekey(strings.TrimPrefix(k.ID, from+"/")), item)
	}
}

func apigwDropKeyed[T any](store sim.Store[T], api string) {
	for _, k := range store.ListPrefix(api + "/") {
		store.Delete(k.ID)
	}
}

func handleAPIGWDeleteRestApi(w http.ResponseWriter, r *http.Request) {
	id := sim.PathParam(r, "restApiId")
	deleted, _ := apigwRestApis.Get(id)
	if !apigwRestApis.Delete(id) {
		apigwMissingApi(w, id)
		return
	}
	for _, store := range apigwAllApiStores() {
		store.drop(id)
	}
	apigwPrivateAPIChanged(deleted)
	w.WriteHeader(http.StatusAccepted)
}

// apigwPatchSegment decodes one JSON Pointer segment of a patch path.
func apigwPatchSegment(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "~1", "/"), "~0", "~")
}

// apigwPatchRestApi applies one UpdateRestApi patch operation as the API
// Gateway Developer Guide's patch-operations table admits it.
func apigwPatchRestApi(api *APIGWRestApi, op apigwPatchOp) string {
	path := op.Path
	unsupported := apigwUnsupportedPatch(op)
	cfg := api.EndpointConfiguration
	switch {
	case strings.HasPrefix(path, "/binaryMediaTypes/"):
		mediaType := apigwPatchSegment(strings.TrimPrefix(strings.TrimPrefix(path, "/binaryMediaTypes"), "/"))
		switch op.Op {
		case "add":
			if mediaType == "" {
				mediaType = op.Value
			}
			if !slices.Contains(api.BinaryMediaTypes, mediaType) {
				api.BinaryMediaTypes = append(api.BinaryMediaTypes, mediaType)
			}
		case "remove":
			api.BinaryMediaTypes = slices.DeleteFunc(api.BinaryMediaTypes, func(t string) bool { return t == mediaType })
		case "replace":
			i := slices.Index(api.BinaryMediaTypes, mediaType)
			if i < 0 {
				return fmt.Sprintf("Binary media type %s does not exist", mediaType)
			}
			api.BinaryMediaTypes[i] = op.Value
		default:
			return unsupported
		}
		if len(api.BinaryMediaTypes) == 0 {
			api.BinaryMediaTypes = nil
		}
	case path == "/description":
		switch op.Op {
		case "add", "replace":
			api.Description = op.Value
		case "remove":
			api.Description = ""
		default:
			return unsupported
		}
	case strings.HasPrefix(path, "/endpointConfiguration/types/"):
		if op.Op != "replace" {
			return "Invalid patch operation specified. Must be 'add'|'remove'|'replace'"
		}
		// The type is addressed by its name or by its index in the list.
		if current := strings.TrimPrefix(path, "/endpointConfiguration/types/"); current != cfg.Types[0] && current != "0" {
			return unsupported
		}
		if !slices.Contains(apigwEndpointTypes, op.Value) {
			return apigwInvalidEndpointType
		}
		if op.Value == "PRIVATE" {
			cfg.IpAddressType = "dualstack"
		} else {
			cfg.VpcEndpointIds = nil
		}
		cfg.Types = []string{op.Value}
	case path == "/endpointConfiguration/vpcEndpointIds":
		if cfg.Types[0] != "PRIVATE" {
			return "VPC endpoint IDs can only be specified for PRIVATE APIs"
		}
		ids := strings.Split(op.Value, ",")
		switch op.Op {
		case "add":
			for _, v := range ids {
				if v = strings.TrimSpace(v); v != "" && !slices.Contains(cfg.VpcEndpointIds, v) {
					cfg.VpcEndpointIds = append(cfg.VpcEndpointIds, v)
				}
			}
		case "remove":
			cfg.VpcEndpointIds = slices.DeleteFunc(cfg.VpcEndpointIds, func(v string) bool {
				return slices.ContainsFunc(ids, func(id string) bool { return strings.TrimSpace(id) == v })
			})
		default:
			return unsupported
		}
		if len(cfg.VpcEndpointIds) == 0 {
			cfg.VpcEndpointIds = nil
		}
	case path == "/minimumCompressionSize":
		if op.Op != "replace" {
			return apigwReplaceOnly
		}
		if op.Value == "" {
			api.MinimumCompressionSize = nil
			return ""
		}
		n, err := strconv.Atoi(op.Value)
		if err != nil {
			return fmt.Sprintf("Invalid minimum compression size, must be between 0 and %d", apigwMaxCompressionSize)
		}
		api.MinimumCompressionSize = &n
	case path == "/disableExecuteApiEndpoint":
		if op.Op != "replace" {
			return apigwReplaceOnly
		}
		v, err := strconv.ParseBool(op.Value)
		if err != nil {
			return fmt.Sprintf("Invalid boolean value: %s", op.Value)
		}
		api.DisableExecuteApiEndpoint = v
	default:
		field, ok := map[string]*string{
			"/apiKeySource":                        &api.ApiKeySource,
			"/endpointConfiguration/ipAddressType": &cfg.IpAddressType,
			"/endpointAccessMode":                  &api.EndpointAccessMode,
			"/name":                                &api.Name,
			"/policy":                              &api.Policy,
			"/securityPolicy":                      &api.SecurityPolicy,
		}[path]
		if !ok {
			return unsupported
		}
		if op.Op != "replace" {
			return apigwReplaceOnly
		}
		*field = op.Value
	}
	return ""
}

func handleAPIGWUpdateRestApi(w http.ResponseWriter, r *http.Request) {
	id := sim.PathParam(r, "restApiId")
	api, ok := apigwRestApis.Get(id)
	if !ok {
		apigwMissingApi(w, id)
		return
	}
	before := api
	ops, ok := apigwReadPatches(w, r)
	if !ok {
		return
	}
	apigwDefaultRestApi(&api)
	for _, op := range ops {
		if msg := apigwPatchRestApi(&api, op); msg != "" {
			AWSError(w, "BadRequestException", msg, http.StatusBadRequest)
			return
		}
	}
	if msg := apigwCheckRestApi(&api); msg != "" {
		AWSError(w, "BadRequestException", msg, http.StatusBadRequest)
		return
	}
	apigwRestApis.Put(id, api)
	apigwPrivateAPIChanged(before, api)
	sim.WriteJSON(w, http.StatusOK, apigwRestApiOut(api))
}

// apigwPutDefaultModels creates the Empty and Error models API Gateway gives
// every REST API it creates.
func apigwPutDefaultModels(apiId string) {
	for _, m := range []APIGWModel{
		{Name: "Empty", Description: "This is a default empty schema model",
			Schema: "{\n  \"$schema\": \"http://json-schema.org/draft-04/schema#\",\n  \"title\" : \"Empty Schema\",\n  \"type\" : \"object\"\n}"},
		{Name: "Error", Description: "This is a default error schema model",
			Schema: "{\n  \"$schema\" : \"http://json-schema.org/draft-04/schema#\",\n  \"title\" : \"Error Schema\",\n  \"type\" : \"object\",\n  \"properties\" : {\n    \"message\" : { \"type\" : \"string\" }\n  }\n}"},
	} {
		m.Id, m.ContentType, m.RestApiId = apigwChildID(), "application/json", apiId
		apigwModels.Put(apiId+"/"+m.Name, m)
	}
}
