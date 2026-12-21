package main

import (
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
)

// The OpenAPI import payload rides as an httpPayload blob, not a JSON
// envelope.
func apigwReadRawBody(r *http.Request) []byte {
	if r.Body == nil {
		return nil
	}
	defer r.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(r.Body, 64<<20))
	return body
}

// Amazon API Gateway REST API v1 list collections serialize under the
// singular `item` jsonName.

// Keyed by domain name, plus "+domainNameId" for a private one.
type APIGWv1DomainName struct {
	DomainName               string                      `json:"domainName"`
	DomainNameId             string                      `json:"domainNameId,omitempty"`
	DomainNameArn            string                      `json:"domainNameArn,omitempty"`
	CertificateName          string                      `json:"certificateName,omitempty"`
	CertificateArn           string                      `json:"certificateArn,omitempty"`
	CertificateUploadDate    int64                       `json:"certificateUploadDate,omitempty"`
	RegionalCertificateName  string                      `json:"regionalCertificateName,omitempty"`
	RegionalCertificateArn   string                      `json:"regionalCertificateArn,omitempty"`
	RegionalDomainName       string                      `json:"regionalDomainName,omitempty"`
	RegionalHostedZoneId     string                      `json:"regionalHostedZoneId,omitempty"`
	DistributionDomainName   string                      `json:"distributionDomainName,omitempty"`
	DistributionHostedZoneId string                      `json:"distributionHostedZoneId,omitempty"`
	EndpointConfiguration    *APIGWEndpointConfiguration `json:"endpointConfiguration,omitempty"`
	SecurityPolicy           string                      `json:"securityPolicy,omitempty"`
	EndpointAccessMode       string                      `json:"endpointAccessMode,omitempty"`
	RoutingMode              string                      `json:"routingMode,omitempty"`
	Policy                   string                      `json:"policy,omitempty"`
	DomainNameStatus         string                      `json:"domainNameStatus,omitempty"`
	Tags                     map[string]string           `json:"tags,omitempty"`
}

type APIGWv1VpcLink struct {
	Id            string            `json:"id"`
	Name          string            `json:"name,omitempty"`
	Description   string            `json:"description,omitempty"`
	TargetArns    []string          `json:"targetArns,omitempty"`
	Status        string            `json:"status,omitempty"`
	StatusMessage string            `json:"statusMessage,omitempty"`
	Tags          map[string]string `json:"tags,omitempty"`
}

type APIGWDomainNameAccessAssociation struct {
	DomainNameAccessAssociationArn string            `json:"domainNameAccessAssociationArn"`
	DomainNameArn                  string            `json:"domainNameArn,omitempty"`
	AccessAssociationSource        string            `json:"accessAssociationSource,omitempty"`
	AccessAssociationSourceType    string            `json:"accessAssociationSourceType,omitempty"`
	Tags                           map[string]string `json:"tags,omitempty"`
}

var (
	apigwV1DomainNames sim.Store[APIGWv1DomainName]
	apigwV1VpcLinks    sim.Store[APIGWv1VpcLink]
	apigwAccessAssocs  sim.Store[APIGWDomainNameAccessAssociation]
)

func registerAPIGatewayComplete(srv *sim.Server) {
	apigwV1DomainNames = sim.MakeStore[APIGWv1DomainName](srv.DB(), "apigw_v1_domainnames")
	apigwV1VpcLinks = sim.MakeStore[APIGWv1VpcLink](srv.DB(), "apigw_v1_vpclinks")
	apigwAccessAssocs = sim.MakeStore[APIGWDomainNameAccessAssociation](srv.DB(), "apigw_access_associations")
	apigwUsageExtensions = sim.MakeStore[APIGWUsageExtension](srv.DB(), "apigw_usage_extensions")
	apigwUsageCounts = sim.MakeStore[APIGWUsageCount](srv.DB(), "apigw_usage_counts")

	mux := srv
	const src = "apigateway.amazonaws.com"
	apiResource := cloudTrailRESTResource("AWS::ApiGateway::RestApi", "restApiId")
	domainResource := cloudTrailRESTResource("AWS::ApiGateway::DomainName", "domainName")

	mux.HandleFunc("PATCH /restapis/{restApiId}", cloudTrailRecordedREST("UpdateRestApi", src, apiResource, apigwValidated("UpdateRestApi", handleAPIGWUpdateRestApi)))
	mux.HandleFunc("PATCH /restapis/{restApiId}/resources/{resourceId}", cloudTrailRecordedREST("UpdateResource", src, apiResource, apigwValidated("UpdateResource", handleAPIGWUpdateResource)))
	mux.HandleFunc("PATCH /restapis/{restApiId}/resources/{resourceId}/methods/{httpMethod}", cloudTrailRecordedREST("UpdateMethod", src, apiResource, apigwValidated("UpdateMethod", handleAPIGWUpdateMethod)))
	mux.HandleFunc("PATCH /restapis/{restApiId}/resources/{resourceId}/methods/{httpMethod}/responses/{statusCode}", cloudTrailRecordedREST("UpdateMethodResponse", src, apiResource, apigwValidated("UpdateMethodResponse", handleAPIGWUpdateMethodResponse)))
	mux.HandleFunc("PATCH /restapis/{restApiId}/resources/{resourceId}/methods/{httpMethod}/integration", cloudTrailRecordedREST("UpdateIntegration", src, apiResource, apigwValidated("UpdateIntegration", handleAPIGWUpdateIntegration)))
	mux.HandleFunc("PATCH /restapis/{restApiId}/resources/{resourceId}/methods/{httpMethod}/integration/responses/{statusCode}", cloudTrailRecordedREST("UpdateIntegrationResponse", src, apiResource, apigwValidated("UpdateIntegrationResponse", handleAPIGWUpdateIntegrationResponse)))
	mux.HandleFunc("PATCH /restapis/{restApiId}/authorizers/{authorizerId}", cloudTrailRecordedREST("UpdateAuthorizer", src, apiResource, apigwValidated("UpdateAuthorizer", handleAPIGWUpdateAuthorizer)))
	mux.HandleFunc("PATCH /restapis/{restApiId}/models/{modelName}", cloudTrailRecordedREST("UpdateModel", src, apiResource, apigwValidated("UpdateModel", handleAPIGWUpdateModel)))
	mux.HandleFunc("PATCH /restapis/{restApiId}/requestvalidators/{requestValidatorId}", cloudTrailRecordedREST("UpdateRequestValidator", src, apiResource, apigwValidated("UpdateRequestValidator", handleAPIGWUpdateRequestValidator)))
	mux.HandleFunc("PATCH /restapis/{restApiId}/stages/{stageName}", cloudTrailRecordedREST("UpdateStage", src, apiResource, apigwValidated("UpdateStage", handleAPIGWUpdateStage)))
	mux.HandleFunc("PATCH /restapis/{restApiId}/deployments/{deploymentId}", cloudTrailRecordedREST("UpdateDeployment", src, apiResource, apigwValidated("UpdateDeployment", handleAPIGWUpdateDeployment)))
	mux.HandleFunc("PATCH /domainnames/{domainName}", cloudTrailRecordedREST("UpdateDomainName", src, domainResource, apigwValidated("UpdateDomainName", handleAPIGWUpdateDomainName)))
	mux.HandleFunc("PATCH /vpclinks/{vpcLinkId}", cloudTrailRecordedREST("UpdateVpcLink", src, nil, apigwValidated("UpdateVpcLink", handleAPIGWUpdateVpcLink)))
	mux.HandleFunc("PATCH /usageplans/{usagePlanId}/keys/{keyId}/usage", cloudTrailRecordedREST("UpdateUsage", src, nil, apigwValidated("UpdateUsage", handleAPIGWUpdateUsage)))

	// Tagging answers 204 with no body.
	tagsRoute("apigateway", "PUT", cloudTrailRecordedREST("TagResource", src, nil, handleAPIGWTagResource))
	tagsRoute("apigateway", "DELETE", cloudTrailRecordedREST("UntagResource", src, nil, handleAPIGWUntagResource))

	// ImportRestApi and ImportApiKeys share CreateRestApi's and CreateApiKey's
	// path, told apart only by ?mode=import, which ServeMux cannot route on;
	// apigwImportModeMiddleware dispatches them.
	cloudTrailRecordedREST("ImportRestApi", src, nil, handleAPIGWImportRestApi)
	cloudTrailRecordedREST("ImportApiKeys", src, nil, handleAPIGWImportApiKeys)
	mux.HandleFunc("PUT /restapis/{restApiId}", cloudTrailRecordedREST("PutRestApi", src, apiResource, handleAPIGWPutRestApi))
	srv.WrapHandler(apigwImportModeMiddleware)

	mux.HandleFunc("DELETE /restapis/{restApiId}/stages/{stageName}/cache/data", cloudTrailRecordedREST("FlushStageCache", src, apiResource, handleAPIGWFlushStageCache))
	mux.HandleFunc("DELETE /restapis/{restApiId}/stages/{stageName}/cache/authorizers", cloudTrailRecordedREST("FlushStageAuthorizersCache", src, apiResource, handleAPIGWFlushStageAuthorizersCache))

	mux.HandleFunc("POST /restapis/{restApiId}/resources/{resourceId}/methods/{httpMethod}", cloudTrailRecordedREST("TestInvokeMethod", src, apiResource, handleAPIGWTestInvokeMethod))
	mux.HandleFunc("POST /restapis/{restApiId}/authorizers/{authorizerId}", cloudTrailRecordedREST("TestInvokeAuthorizer", src, apiResource, handleAPIGWTestInvokeAuthorizer))

	// Domain-name access associations bind private custom domains.
	mux.HandleFunc("POST /domainnameaccessassociations", cloudTrailRecordedREST("CreateDomainNameAccessAssociation", src, nil, handleAPIGWCreateDomainNameAccessAssociation))
	mux.HandleFunc("GET /domainnameaccessassociations", cloudTrailRecordedREST("GetDomainNameAccessAssociations", src, nil, handleAPIGWGetDomainNameAccessAssociations))
	mux.HandleFunc("DELETE /domainnameaccessassociations/{domainNameAccessAssociationArn}", cloudTrailRecordedREST("DeleteDomainNameAccessAssociation", src, nil, handleAPIGWDeleteDomainNameAccessAssociation))
	mux.HandleFunc("POST /rejectdomainnameaccessassociations", cloudTrailRecordedREST("RejectDomainNameAccessAssociation", src, nil, handleAPIGWRejectDomainNameAccessAssociation))
}

// The model routes POST /restapis?mode=import and POST /apikeys?mode=import;
// ServeMux matches the path alone.
func apigwImportModeMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Query().Get("mode") == "import" {
			switch r.URL.Path {
			case "/restapis":
				cloudTrailRecordedREST("ImportRestApi", "apigateway.amazonaws.com", nil, handleAPIGWImportRestApi)(w, r)
				return
			case "/apikeys":
				cloudTrailRecordedREST("ImportApiKeys", "apigateway.amazonaws.com", nil, handleAPIGWImportApiKeys)(w, r)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func apigwReadPatches(w http.ResponseWriter, r *http.Request) ([]apigwPatchOp, bool) {
	var req struct {
		PatchOperations []apigwPatchOp `json:"patchOperations"`
	}
	if !apigwReadJSON(w, r, &req) {
		return nil, false
	}
	return req.PatchOperations, true
}

func apigwPatchNameDescription(ops []apigwPatchOp, name, description *string) {
	for _, op := range ops {
		if op.Op != "replace" && op.Op != "add" {
			continue
		}
		switch strings.TrimPrefix(op.Path, "/") {
		case "name":
			*name = op.Value
		case "description":
			*description = op.Value
		}
	}
}

// apigwReplaceOnlyPatch refuses a patch operation of a resource that admits
// only replace, on the paths given.
func apigwReplaceOnlyPatch(op apigwPatchOp, paths ...string) string {
	if op.Op != "replace" {
		return fmt.Sprintf("Invalid patch path  '%s' specified for op '%s'. Please choose supported operations", op.Path, op.Op)
	}
	if !slices.Contains(paths, op.Path) {
		return fmt.Sprintf("Invalid patch path  '%s' specified for op 'replace'. Must be one of: [%s]", op.Path, strings.Join(paths, ", "))
	}
	return ""
}

func handleAPIGWUpdateResource(w http.ResponseWriter, r *http.Request) {
	apiId := sim.PathParam(r, "restApiId")
	resourceId := sim.PathParam(r, "resourceId")
	key := apiId + "/" + resourceId
	res, ok := apigwResources.Get(key)
	if !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid Resource identifier specified")
		return
	}
	ops, ok := apigwReadPatches(w, r)
	if !ok {
		return
	}
	api, _ := apigwRestApis.Get(apiId)
	root := resourceId == api.RootResourceId
	for _, op := range ops {
		if msg := apigwReplaceOnlyPatch(op, "/parentId", "/pathPart"); msg != "" {
			AWSError(w, "BadRequestException", msg, http.StatusBadRequest)
			return
		}
		if root {
			AWSError(w, "BadRequestException", "Root resource cannot update its "+strings.TrimPrefix(op.Path, "/")+".", http.StatusBadRequest)
			return
		}
		parentId := res.ParentId
		if op.Path == "/parentId" {
			parentId = op.Value
		} else {
			res.PathPart = op.Value
		}
		parent, ok := apigwResources.Get(apiId + "/" + parentId)
		if !ok {
			AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid Resource identifier specified")
			return
		}
		if apigwResourceWithin(apiId, parent, resourceId) {
			AWSError(w, "BadRequestException", "Resources cannot be cyclical.", http.StatusBadRequest)
			return
		}
		if refusal := apigwPlaceResource(apiId, resourceId, parent, res.PathPart); refusal != nil {
			AWSError(w, refusal.Code, refusal.Message, refusal.Status)
			return
		}
		res.ParentId = parentId
	}
	apigwRepathResource(apiId, res)
	res, _ = apigwResources.Get(key)
	sim.WriteJSON(w, http.StatusOK, res)
}

// apigwResourceWithin reports whether res is the resource id or one of its
// descendants.
func apigwResourceWithin(apiId string, res APIGWResource, id string) bool {
	for {
		if res.Id == id {
			return true
		}
		if res.ParentId == "" {
			return false
		}
		parent, ok := apigwResources.Get(apiId + "/" + res.ParentId)
		if !ok {
			return false
		}
		res = parent
	}
}

// apigwPlaceResource refuses to give resource id the path part under parent
// when a greedy parent, a sibling of the same name or a second variable path
// part among siblings forbids it.
func apigwPlaceResource(apiId, id string, parent APIGWResource, pathPart string) *apigwRefusal {
	if strings.HasSuffix(parent.PathPart, "+}") {
		return &apigwRefusal{Code: "BadRequestException", Status: http.StatusBadRequest,
			Message: "Cannot create a child of a resource with a greedy path variable: " + parent.PathPart}
	}
	variable := func(part string) bool { return strings.HasPrefix(part, "{") && strings.HasSuffix(part, "}") }
	for _, k := range apigwResources.ListPrefix(apiId + "/") {
		sibling := k.Item
		if sibling.ParentId != parent.Id || sibling.Id == id {
			continue
		}
		if sibling.PathPart == pathPart {
			return &apigwRefusal{Code: "ConflictException", Status: http.StatusConflict,
				Message: "Another resource with the same parent already has this name: " + pathPart}
		}
		if variable(pathPart) && variable(sibling.PathPart) {
			return &apigwRefusal{Code: "BadRequestException", Status: http.StatusBadRequest,
				Message: fmt.Sprintf("A sibling (%s) of this resource already has a variable path part -- only one is allowed", sibling.PathPart)}
		}
	}
	return nil
}

// apigwRepathResource stores the resource with the path its parent and path
// part give it, and its descendants with theirs.
func apigwRepathResource(apiId string, res APIGWResource) {
	if parent, ok := apigwResources.Get(apiId + "/" + res.ParentId); ok {
		res.Path = apigwChildPath(parent.Path, res.PathPart)
	}
	apigwResources.Put(apiId+"/"+res.Id, res)
	for _, k := range apigwResources.ListPrefix(apiId + "/") {
		if k.Item.ParentId == res.Id {
			apigwRepathResource(apiId, k.Item)
		}
	}
}

func handleAPIGWUpdateModel(w http.ResponseWriter, r *http.Request) {
	restApiId := sim.PathParam(r, "restApiId")
	modelName := sim.PathParam(r, "modelName")
	key := restApiId + "/" + modelName
	m, ok := apigwModels.Get(key)
	if !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid model name specified: %s", modelName)
		return
	}
	ops, ok := apigwReadPatches(w, r)
	if !ok {
		return
	}
	for _, op := range ops {
		if msg := apigwReplaceOnlyPatch(op, "/description", "/schema"); msg != "" {
			AWSError(w, "BadRequestException", msg, http.StatusBadRequest)
			return
		}
		if op.Path == "/description" {
			m.Description = op.Value
			continue
		}
		if op.Value == "" {
			AWSError(w, "BadRequestException", apigwEmptyModelSchema, http.StatusBadRequest)
			return
		}
		m.Schema = op.Value
	}
	apigwModels.Put(key, m)
	sim.WriteJSON(w, http.StatusOK, m)
}

func handleAPIGWUpdateRequestValidator(w http.ResponseWriter, r *http.Request) {
	restApiId := sim.PathParam(r, "restApiId")
	key := restApiId + "/" + sim.PathParam(r, "requestValidatorId")
	rv, ok := apigwRequestValidators.Get(key)
	if !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid Request Validator identifier specified")
		return
	}
	ops, ok := apigwReadPatches(w, r)
	if !ok {
		return
	}
	for _, op := range ops {
		if msg := apigwReplaceOnlyPatch(op, "/name", "/validateRequestParameters", "/validateRequestBody"); msg != "" {
			AWSError(w, "BadRequestException", msg, http.StatusBadRequest)
			return
		}
		// API Gateway reads a flag as Java's Boolean.parseBoolean does.
		switch op.Path {
		case "/name":
			if op.Value == "" {
				AWSError(w, "BadRequestException", "Request Validator name cannot be blank", http.StatusBadRequest)
				return
			}
			rv.Name = op.Value
		case "/validateRequestBody":
			rv.ValidateRequestBody = strings.EqualFold(op.Value, "true")
		case "/validateRequestParameters":
			rv.ValidateRequestParameters = strings.EqualFold(op.Value, "true")
		}
	}
	apigwRequestValidators.Put(key, rv)
	sim.WriteJSON(w, http.StatusOK, rv)
}

func handleAPIGWUpdateDeployment(w http.ResponseWriter, r *http.Request) {
	apiId := sim.PathParam(r, "restApiId")
	deploymentId := sim.PathParam(r, "deploymentId")
	key := apigwDeploymentKey(apiId, deploymentId)
	d, ok := apigwDeployments.Get(key)
	if !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid Deployment identifier specified")
		return
	}
	ops, ok := apigwReadPatches(w, r)
	if !ok {
		return
	}
	for _, op := range ops {
		if op.Op != "replace" && op.Op != "add" {
			continue
		}
		if strings.TrimPrefix(op.Path, "/") == "description" {
			d.Description = op.Value
		}
	}
	apigwDeployments.Put(key, d)
	sim.WriteJSON(w, http.StatusOK, d)
}

func handleAPIGWUpdateDomainName(w http.ResponseWriter, r *http.Request) {
	name := apigwDomainKey(r)
	d, ok := apigwV1DomainNames.Get(name)
	if !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid domain name identifier specified")
		return
	}
	ops, ok := apigwReadPatches(w, r)
	if !ok {
		return
	}
	for _, op := range ops {
		if op.Op != "replace" && op.Op != "add" {
			continue
		}
		switch strings.TrimPrefix(op.Path, "/") {
		case "certificateName":
			d.CertificateName = op.Value
		case "certificateArn":
			if msg := apigwCheckCertificate(op.Value, "us-east-1"); msg != "" {
				AWSError(w, "BadRequestException", msg, http.StatusBadRequest)
				return
			}
			d.CertificateArn = op.Value
			d.CertificateUploadDate = time.Now().Unix()
		case "regionalCertificateName":
			d.RegionalCertificateName = op.Value
		case "regionalCertificateArn":
			if msg := apigwCheckCertificate(op.Value, awsRegion()); msg != "" {
				AWSError(w, "BadRequestException", msg, http.StatusBadRequest)
				return
			}
			d.RegionalCertificateArn = op.Value
		case "securityPolicy":
			d.SecurityPolicy = op.Value
		}
	}
	apigwV1DomainNames.Put(name, d)
	if d.DomainNameId != "" {
		ec2ReapplyEndpointNodeState("")
	}
	sim.WriteJSON(w, http.StatusOK, d)
}

func handleAPIGWUpdateVpcLink(w http.ResponseWriter, r *http.Request) {
	id := sim.PathParam(r, "vpcLinkId")
	v, ok := apigwV1VpcLinks.Get(id)
	if !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid Vpc Link identifier specified")
		return
	}
	ops, ok := apigwReadPatches(w, r)
	if !ok {
		return
	}
	apigwPatchNameDescription(ops, &v.Name, &v.Description)
	apigwV1VpcLinks.Put(id, v)
	sim.WriteJSON(w, http.StatusOK, v)
}

func handleAPIGWTagResource(w http.ResponseWriter, r *http.Request) {
	arn := sim.PathParam(r, "resourceArn")
	var req struct {
		Tags map[string]string `json:"tags"`
	}
	if !apigwReadJSON(w, r, &req) {
		return
	}
	if !apigwApplyTags(arn, req.Tags, nil) {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid resource ARN specified")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func handleAPIGWUntagResource(w http.ResponseWriter, r *http.Request) {
	arn := sim.PathParam(r, "resourceArn")
	keys := r.URL.Query()["tagKeys"]
	if !apigwApplyTags(arn, nil, keys) {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid resource ARN specified")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// apigwApplyTags changes the tags of the resource an ARN names; false means
// the ARN names no known resource.
func apigwApplyTags(arn string, set map[string]string, remove []string) bool {
	return apigwTagged(arn, func(m *map[string]string) {
		if *m == nil {
			*m = map[string]string{}
		}
		for k, v := range set {
			(*m)[k] = v
		}
		for _, k := range remove {
			delete(*m, k)
		}
	})
}

func apigwTagsForARN(arn string) (map[string]string, bool) {
	var out map[string]string
	found := apigwTagged(arn, func(m *map[string]string) { out = *m })
	return out, found
}

func apigwTagsIn[T any](st sim.Store[T], id string, tags func(*T) *map[string]string, fn func(*map[string]string)) bool {
	return st.Update(id, func(v *T) { fn(tags(v)) })
}

// apigwTagged runs fn on the tag map of the resource an ARN names. A stage ARN
// ends /restapis/<id>/stages/<name>; every other taggable resource ends
// /<collection>/<id>.
func apigwTagged(arn string, fn func(*map[string]string)) bool {
	tail := arn
	if idx := strings.LastIndex(arn, ":"); idx >= 0 {
		tail = arn[idx+1:]
	}
	parts := strings.Split(strings.TrimPrefix(tail, "/"), "/")
	if len(parts) == 4 && parts[0] == "restapis" && parts[2] == "stages" {
		return apigwTagsIn(apigwStages, apigwStageKey(parts[1], parts[3]), func(v *APIGWStage) *map[string]string { return &v.Tags }, fn)
	}
	if len(parts) == 5 && parts[0] == "domainnameaccessassociations" && parts[1] == "domainname" && parts[3] == "vpcesource" {
		return apigwTagsIn(apigwAccessAssocs, arn, func(v *APIGWDomainNameAccessAssociation) *map[string]string { return &v.Tags }, fn)
	}
	if len(parts) != 2 {
		return false
	}
	id := parts[1]
	switch parts[0] {
	case "restapis":
		return apigwTagsIn(apigwRestApis, id, func(v *APIGWRestApi) *map[string]string { return &v.Tags }, fn)
	case "apikeys":
		return apigwTagsIn(apigwApiKeys, id, func(v *APIGWApiKey) *map[string]string { return &v.Tags }, fn)
	case "usageplans":
		return apigwTagsIn(apigwUsagePlans, id, func(v *APIGWUsagePlan) *map[string]string { return &v.Tags }, fn)
	case "clientcertificates":
		return apigwTagsIn(apigwClientCertificates, id, func(v *APIGWClientCertificate) *map[string]string { return &v.Tags }, fn)
	case "domainnames":
		return apigwTagsIn(apigwV1DomainNames, id, func(v *APIGWv1DomainName) *map[string]string { return &v.Tags }, fn)
	case "vpclinks":
		return apigwTagsIn(apigwV1VpcLinks, id, func(v *APIGWv1VpcLink) *map[string]string { return &v.Tags }, fn)
	}
	return false
}

func handleAPIGWImportApiKeys(w http.ResponseWriter, r *http.Request) {
	body := apigwReadRawBody(r)
	failOnWarnings := strings.EqualFold(r.URL.Query().Get("failonwarnings"), "true")
	// The import body is CSV or JSON; create one API key per row.
	rows := apigwParseApiKeyImport(body)
	if len(rows) == 0 {
		if failOnWarnings {
			AWSError(w, "BadRequestException", "No API keys found in the import payload", http.StatusBadRequest)
			return
		}
	}
	now := time.Now().Unix()
	var ids []string
	for _, row := range rows {
		value := row["key"]
		if value == "" {
			value = sim.NewUUID() + sim.NewUUID()[:8]
		}
		key := APIGWApiKey{
			Id:              apigwRandomLower(10),
			Value:           value,
			Name:            row["name"],
			Description:     row["description"],
			Enabled:         true,
			CreatedDate:     now,
			LastUpdatedDate: now,
		}
		apigwApiKeys.Put(key.Id, key)
		ids = append(ids, key.Id)
	}
	if ids == nil {
		ids = []string{}
	}
	sim.WriteJSON(w, http.StatusCreated, map[string]any{"ids": ids})
}

// The format=csv body is a header row, then one row per key.
func apigwParseApiKeyImport(body []byte) []map[string]string {
	text := strings.TrimSpace(string(body))
	if text == "" {
		return nil
	}
	lines := strings.Split(text, "\n")
	if len(lines) < 2 {
		return nil
	}
	headers := apigwSplitCSV(lines[0])
	var rows []map[string]string
	for _, line := range lines[1:] {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		cells := apigwSplitCSV(line)
		row := map[string]string{}
		for i, h := range headers {
			if i < len(cells) {
				row[strings.TrimSpace(h)] = strings.TrimSpace(cells[i])
			}
		}
		rows = append(rows, row)
	}
	return rows
}

func apigwSplitCSV(line string) []string {
	parts := strings.Split(line, ",")
	for i := range parts {
		parts[i] = strings.Trim(strings.TrimSpace(parts[i]), `"`)
	}
	return parts
}

func handleAPIGWFlushStageCache(w http.ResponseWriter, r *http.Request) {
	apiId := sim.PathParam(r, "restApiId")
	stageName := sim.PathParam(r, "stageName")
	key := apigwStageKey(apiId, stageName)
	if _, ok := apigwStages.Get(key); !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid Stage identifier specified")
		return
	}
	apigwFlushStageCache(key)
	w.WriteHeader(http.StatusAccepted)
}

func handleAPIGWFlushStageAuthorizersCache(w http.ResponseWriter, r *http.Request) {
	apiId := sim.PathParam(r, "restApiId")
	stageName := sim.PathParam(r, "stageName")
	if _, ok := apigwStages.Get(apigwStageKey(apiId, stageName)); !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid Stage identifier specified")
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

func handleAPIGWCreateDomainNameAccessAssociation(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DomainNameArn               string            `json:"domainNameArn"`
		AccessAssociationSource     string            `json:"accessAssociationSource"`
		AccessAssociationSourceType string            `json:"accessAssociationSourceType"`
		Tags                        map[string]string `json:"tags"`
	}
	if !apigwReadJSON(w, r, &req) {
		return
	}
	if req.DomainNameArn == "" || req.AccessAssociationSource == "" || req.AccessAssociationSourceType == "" {
		AWSError(w, "BadRequestException", "domainNameArn, accessAssociationSource and accessAssociationSourceType are required", http.StatusBadRequest)
		return
	}
	if req.AccessAssociationSourceType != "VPCE" {
		AWSErrorf(w, "BadRequestException", http.StatusBadRequest, "Invalid access association source type %s", req.AccessAssociationSourceType)
		return
	}
	_, key, _ := strings.Cut(req.DomainNameArn, ":/domainnames/")
	if d, ok := apigwV1DomainNames.Get(key); !ok || d.DomainNameId == "" || d.DomainNameArn != req.DomainNameArn {
		AWSErrorf(w, "BadRequestException", http.StatusBadRequest, "Invalid private domain name ARN %s", req.DomainNameArn)
		return
	}
	arn := apigwAccessAssocARN(key, req.AccessAssociationSource)
	if _, exists := apigwAccessAssocs.Get(arn); exists {
		AWSErrorf(w, "ConflictException", http.StatusConflict, "Domain name access association %s already exists", arn)
		return
	}
	assoc := APIGWDomainNameAccessAssociation{
		DomainNameAccessAssociationArn: arn,
		DomainNameArn:                  req.DomainNameArn,
		AccessAssociationSource:        req.AccessAssociationSource,
		AccessAssociationSourceType:    req.AccessAssociationSourceType,
		Tags:                           req.Tags,
	}
	apigwAccessAssocs.Put(assoc.DomainNameAccessAssociationArn, assoc)
	if ep, ok := ec2VpcEndpoints.Get(req.AccessAssociationSource); ok {
		ec2ReapplyEndpointNodeState(ep.VpcId)
	}
	sim.WriteJSON(w, http.StatusCreated, assoc)
}

func handleAPIGWGetDomainNameAccessAssociations(w http.ResponseWriter, r *http.Request) {
	all := apigwOwnedAs(r, apigwAccessAssocs.List(), func(a APIGWDomainNameAccessAssociation) string { return a.DomainNameAccessAssociationArn })
	apigwWritePage(w, r, all, func(a APIGWDomainNameAccessAssociation) string { return a.DomainNameAccessAssociationArn })
}

func handleAPIGWDeleteDomainNameAccessAssociation(w http.ResponseWriter, r *http.Request) {
	arn := sim.PathParam(r, "domainNameAccessAssociationArn")
	if !apigwAccessAssocs.Delete(arn) {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid domain name access association ARN specified")
		return
	}
	ec2ReapplyEndpointNodeState("")
	w.WriteHeader(http.StatusAccepted)
}

func handleAPIGWRejectDomainNameAccessAssociation(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DomainNameAccessAssociationArn string `json:"domainNameAccessAssociationArn"`
		DomainNameArn                  string `json:"domainNameArn"`
	}
	if !apigwReadJSON(w, r, &req) {
		return
	}
	// Rejecting deletes the pending association.
	if apigwAccessAssocs.Delete(req.DomainNameAccessAssociationArn) {
		ec2ReapplyEndpointNodeState("")
	}
	w.WriteHeader(http.StatusAccepted)
}

func apigwDomainNameARN(name string) string {
	return awsARNOf("apigateway", awsRegion(), "", fmt.Sprintf("/domainnames/%s", name))
}

// apigwAccessAssocARN names the association of the private domain name key
// (<name>+<id>) with a VPC endpoint.
func apigwAccessAssocARN(domainKey, vpceID string) string {
	return awsRegionalARN("apigateway", fmt.Sprintf("/domainnameaccessassociations/domainname/%s/vpcesource/%s", domainKey, vpceID))
}
