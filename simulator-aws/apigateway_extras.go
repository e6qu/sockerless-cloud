package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/simca"
)

type APIGWClientCertificate struct {
	ClientCertificateId   string            `json:"clientCertificateId"`
	Description           string            `json:"description,omitempty"`
	PemEncodedCertificate string            `json:"pemEncodedCertificate,omitempty"`
	CreatedDate           int64             `json:"createdDate,omitempty"`
	ExpirationDate        int64             `json:"expirationDate,omitempty"`
	Tags                  map[string]string `json:"tags,omitempty"`
}

type APIGWDocumentationPartLocation struct {
	Type       string `json:"type"`
	Path       string `json:"path,omitempty"`
	Method     string `json:"method,omitempty"`
	StatusCode string `json:"statusCode,omitempty"`
	Name       string `json:"name,omitempty"`
}

// Keyed by `<restApiId>/<id>`. Properties is a JSON document string.
type APIGWDocumentationPart struct {
	Id         string                         `json:"id"`
	Location   APIGWDocumentationPartLocation `json:"location"`
	Properties string                         `json:"properties,omitempty"`
	RestApiId  string                         `json:"-"`
}

// Keyed by `<restApiId>/<version>`.
type APIGWDocumentationVersion struct {
	Version     string                   `json:"version"`
	CreatedDate int64                    `json:"createdDate,omitempty"`
	Description string                   `json:"description,omitempty"`
	RestApiId   string                   `json:"-"`
	Parts       []APIGWDocumentationPart `json:"-"`
}

// Keyed by `<restApiId>/<responseType>`.
type APIGWGatewayResponse struct {
	ResponseType       string            `json:"responseType"`
	StatusCode         string            `json:"statusCode,omitempty"`
	ResponseParameters map[string]string `json:"responseParameters,omitempty"`
	ResponseTemplates  map[string]string `json:"responseTemplates,omitempty"`
	DefaultResponse    bool              `json:"defaultResponse"`
	RestApiId          string            `json:"-"`
}

// A single row keyed "account".
type APIGWAccount struct {
	CloudwatchRoleArn string                 `json:"cloudwatchRoleArn,omitempty"`
	ThrottleSettings  *APIGWThrottleSettings `json:"throttleSettings,omitempty"`
	Features          []string               `json:"features,omitempty"`
	ApiKeyVersion     string                 `json:"apiKeyVersion,omitempty"`
}

var (
	// apigwClientCertificateKeys holds each client certificate's private key,
	// which no API Gateway operation returns.
	apigwClientCertificateKeys sim.Store[string]
	apigwClientCertificates    sim.Store[APIGWClientCertificate]
	apigwDocParts              sim.Store[APIGWDocumentationPart]
	apigwDocVersions           sim.Store[APIGWDocumentationVersion]
	apigwGatewayResponses      sim.Store[APIGWGatewayResponse]
	apigwAccount               sim.Store[APIGWAccount]
)

// GetGatewayResponses lists these with defaultResponse=true before any
// PutGatewayResponse override.
var apigwDefaultGatewayResponseTypes = []string{
	"DEFAULT_4XX", "DEFAULT_5XX", "RESOURCE_NOT_FOUND", "UNAUTHORIZED",
	"INVALID_API_KEY", "ACCESS_DENIED", "AUTHORIZER_FAILURE",
	"AUTHORIZER_CONFIGURATION_ERROR", "INVALID_SIGNATURE", "EXPIRED_TOKEN",
	"MISSING_AUTHENTICATION_TOKEN", "INTEGRATION_FAILURE", "INTEGRATION_TIMEOUT",
	"API_CONFIGURATION_ERROR", "UNSUPPORTED_MEDIA_TYPE", "BAD_REQUEST_PARAMETERS",
	"BAD_REQUEST_BODY", "REQUEST_TOO_LARGE", "THROTTLED", "QUOTA_EXCEEDED",
	"WAF_FILTERED",
}

// The GetSdkTypes catalog of the real service.
func apigwSdkTypes() []map[string]any {
	return []map[string]any{
		{
			"id":           "android",
			"friendlyName": "Android",
			"description":  "Generated SDK for the Android platform.",
			"configurationProperties": []map[string]any{
				{"name": "groupId", "friendlyName": "Group ID", "description": "The Java package name. e.g. com.mycompany", "required": true},
				{"name": "invokerPackage", "friendlyName": "Invoker package", "description": "The Java package name for the generated client classes.", "required": true},
				{"name": "artifactId", "friendlyName": "Artifact ID", "description": "The name of the compiled jar. e.g. aws-apigateway-api-sdk", "required": true},
				{"name": "artifactVersion", "friendlyName": "Artifact version", "description": "The artifact version. e.g. 1.0.0", "required": true},
			},
		},
		{
			"id":           "java",
			"friendlyName": "Java SDK",
			"description":  "Generated SDK for the Java platform.",
			"configurationProperties": []map[string]any{
				{"name": "service.name", "friendlyName": "Service Name", "description": "The name of the service.", "required": true},
				{"name": "java.package-name", "friendlyName": "Java Package Name", "description": "The Java package the generated code will be placed in.", "required": true},
				{"name": "java.build-system", "friendlyName": "Java Build System", "description": "The Java build system to model the SDK on. Currently 'maven' and 'gradle' are supported.", "required": false},
				{"name": "java.group-id", "friendlyName": "Java Group Id", "description": "The Maven group id.", "required": false},
				{"name": "java.artifact-id", "friendlyName": "Java Artifact Id", "description": "The Maven artifact id.", "required": false},
				{"name": "java.artifact-version", "friendlyName": "Java Artifact Version", "description": "The Maven artifact version.", "required": false},
				{"name": "java.license-text", "friendlyName": "Source Code License Text", "description": "The license text to be added to the top of every generated source file.", "required": false},
			},
		},
		{
			"id":                      "javascript",
			"friendlyName":            "JavaScript",
			"description":             "Generated SDK for the JavaScript platform.",
			"configurationProperties": []map[string]any{},
		},
		{
			"id":           "ios-objectivec",
			"friendlyName": "iOS (Objective-C)",
			"description":  "Generated SDK for the iOS platform in Objective-C.",
			"configurationProperties": []map[string]any{
				{"name": "prefix", "friendlyName": "Prefix", "description": "The prefix to apply to generated class names. e.g. SVC", "required": true},
			},
		},
		{
			"id":           "ios-swift",
			"friendlyName": "iOS (Swift)",
			"description":  "Generated SDK for the iOS platform in Swift.",
			"configurationProperties": []map[string]any{
				{"name": "prefix", "friendlyName": "Prefix", "description": "The prefix to apply to generated class names. e.g. SVC", "required": true},
			},
		},
		{
			"id":           "ruby",
			"friendlyName": "Ruby SDK",
			"description":  "Generated SDK for the Ruby platform.",
			"configurationProperties": []map[string]any{
				{"name": "service.name", "friendlyName": "Service Name", "description": "The name of the service. e.g. PetStore", "required": true},
			},
		},
	}
}

func registerAPIGatewayExtras(srv *sim.Server) {
	apigwClientCertificateKeys = sim.MakeStore[string](srv.DB(), "apigw_client_certificate_keys")
	apigwClientCertificates = sim.MakeStore[APIGWClientCertificate](srv.DB(), "apigw_clientcertificates")
	apigwDocParts = sim.MakeStore[APIGWDocumentationPart](srv.DB(), "apigw_documentation_parts")
	apigwDocVersions = sim.MakeStore[APIGWDocumentationVersion](srv.DB(), "apigw_documentation_versions")
	apigwGatewayResponses = sim.MakeStore[APIGWGatewayResponse](srv.DB(), "apigw_gateway_responses")
	apigwAccount = sim.MakeStore[APIGWAccount](srv.DB(), "apigw_account")

	mux := srv.Mux()
	const src = "apigateway.amazonaws.com"
	apiResource := cloudTrailRESTResource("AWS::ApiGateway::RestApi", "restApiId")
	domainResource := cloudTrailRESTResource("AWS::ApiGateway::DomainName", "domainName")
	certResource := cloudTrailRESTResource("AWS::ApiGateway::ClientCertificate", "clientCertificateId")

	mux.HandleFunc("POST /domainnames/{domainName}/basepathmappings", cloudTrailRecordedREST("CreateBasePathMapping", src, domainResource, handleAPIGWCreateBasePathMapping))
	mux.HandleFunc("GET /domainnames/{domainName}/basepathmappings", cloudTrailRecordedREST("GetBasePathMappings", src, domainResource, handleAPIGWListBasePathMappings))
	mux.HandleFunc("GET /domainnames/{domainName}/basepathmappings/{basePath}", cloudTrailRecordedREST("GetBasePathMapping", src, domainResource, handleAPIGWGetBasePathMapping))
	mux.HandleFunc("PATCH /domainnames/{domainName}/basepathmappings/{basePath}", cloudTrailRecordedREST("UpdateBasePathMapping", src, domainResource, apigwValidated("UpdateBasePathMapping", handleAPIGWUpdateBasePathMapping)))
	mux.HandleFunc("DELETE /domainnames/{domainName}/basepathmappings/{basePath}", cloudTrailRecordedREST("DeleteBasePathMapping", src, domainResource, handleAPIGWDeleteBasePathMapping))

	mux.HandleFunc("POST /clientcertificates", cloudTrailRecordedREST("GenerateClientCertificate", src, nil, handleAPIGWGenerateClientCertificate))
	mux.HandleFunc("GET /clientcertificates", cloudTrailRecordedREST("GetClientCertificates", src, nil, handleAPIGWListClientCertificates))
	mux.HandleFunc("GET /clientcertificates/{clientCertificateId}", cloudTrailRecordedREST("GetClientCertificate", src, certResource, handleAPIGWGetClientCertificate))
	mux.HandleFunc("PATCH /clientcertificates/{clientCertificateId}", cloudTrailRecordedREST("UpdateClientCertificate", src, certResource, apigwValidated("UpdateClientCertificate", handleAPIGWUpdateClientCertificate)))
	mux.HandleFunc("DELETE /clientcertificates/{clientCertificateId}", cloudTrailRecordedREST("DeleteClientCertificate", src, certResource, handleAPIGWDeleteClientCertificate))

	mux.HandleFunc("POST /restapis/{restApiId}/documentation/parts", cloudTrailRecordedREST("CreateDocumentationPart", src, apiResource, apigwValidated("CreateDocumentationPart", handleAPIGWCreateDocumentationPart)))
	mux.HandleFunc("GET /restapis/{restApiId}/documentation/parts", cloudTrailRecordedREST("GetDocumentationParts", src, apiResource, handleAPIGWListDocumentationParts))
	mux.HandleFunc("PUT /restapis/{restApiId}/documentation/parts", cloudTrailRecordedREST("ImportDocumentationParts", src, apiResource, handleAPIGWImportDocumentationParts))
	mux.HandleFunc("GET /restapis/{restApiId}/documentation/parts/{documentationPartId}", cloudTrailRecordedREST("GetDocumentationPart", src, apiResource, handleAPIGWGetDocumentationPart))
	mux.HandleFunc("PATCH /restapis/{restApiId}/documentation/parts/{documentationPartId}", cloudTrailRecordedREST("UpdateDocumentationPart", src, apiResource, apigwValidated("UpdateDocumentationPart", handleAPIGWUpdateDocumentationPart)))
	mux.HandleFunc("DELETE /restapis/{restApiId}/documentation/parts/{documentationPartId}", cloudTrailRecordedREST("DeleteDocumentationPart", src, apiResource, handleAPIGWDeleteDocumentationPart))

	mux.HandleFunc("POST /restapis/{restApiId}/documentation/versions", cloudTrailRecordedREST("CreateDocumentationVersion", src, apiResource, handleAPIGWCreateDocumentationVersion))
	mux.HandleFunc("GET /restapis/{restApiId}/documentation/versions", cloudTrailRecordedREST("GetDocumentationVersions", src, apiResource, handleAPIGWListDocumentationVersions))
	mux.HandleFunc("GET /restapis/{restApiId}/documentation/versions/{documentationVersion}", cloudTrailRecordedREST("GetDocumentationVersion", src, apiResource, handleAPIGWGetDocumentationVersion))
	mux.HandleFunc("PATCH /restapis/{restApiId}/documentation/versions/{documentationVersion}", cloudTrailRecordedREST("UpdateDocumentationVersion", src, apiResource, apigwValidated("UpdateDocumentationVersion", handleAPIGWUpdateDocumentationVersion)))
	mux.HandleFunc("DELETE /restapis/{restApiId}/documentation/versions/{documentationVersion}", cloudTrailRecordedREST("DeleteDocumentationVersion", src, apiResource, handleAPIGWDeleteDocumentationVersion))

	mux.HandleFunc("PUT /restapis/{restApiId}/gatewayresponses/{responseType}", cloudTrailRecordedREST("PutGatewayResponse", src, apiResource, apigwValidated("PutGatewayResponse", handleAPIGWPutGatewayResponse)))
	mux.HandleFunc("GET /restapis/{restApiId}/gatewayresponses", cloudTrailRecordedREST("GetGatewayResponses", src, apiResource, handleAPIGWListGatewayResponses))
	mux.HandleFunc("GET /restapis/{restApiId}/gatewayresponses/{responseType}", cloudTrailRecordedREST("GetGatewayResponse", src, apiResource, apigwValidated("GetGatewayResponse", handleAPIGWGetGatewayResponse)))
	mux.HandleFunc("PATCH /restapis/{restApiId}/gatewayresponses/{responseType}", cloudTrailRecordedREST("UpdateGatewayResponse", src, apiResource, apigwValidated("UpdateGatewayResponse", handleAPIGWUpdateGatewayResponse)))
	mux.HandleFunc("DELETE /restapis/{restApiId}/gatewayresponses/{responseType}", cloudTrailRecordedREST("DeleteGatewayResponse", src, apiResource, apigwValidated("DeleteGatewayResponse", handleAPIGWDeleteGatewayResponse)))

	mux.HandleFunc("GET /restapis/{restApiId}/requestvalidators/{requestValidatorId}", cloudTrailRecordedREST("GetRequestValidator", src, apiResource, handleAPIGWGetRequestValidator))
	mux.HandleFunc("GET /restapis/{restApiId}/models/{modelName}/default_template", cloudTrailRecordedREST("GetModelTemplate", src, apiResource, handleAPIGWGetModelTemplate))

	mux.HandleFunc("GET /account", cloudTrailRecordedREST("GetAccount", src, nil, handleAPIGWGetAccount))
	mux.HandleFunc("PATCH /account", cloudTrailRecordedREST("UpdateAccount", src, nil, apigwValidated("UpdateAccount", handleAPIGWUpdateAccount)))

	mux.HandleFunc("GET /restapis/{restApiId}/stages/{stageName}/exports/{exportType}", cloudTrailRecordedREST("GetExport", src, apiResource, handleAPIGWGetExport))
	mux.HandleFunc("GET /restapis/{restApiId}/stages/{stageName}/sdks/{sdkType}", cloudTrailRecordedREST("GetSdk", src, apiResource, handleAPIGWGetSdk))

	mux.HandleFunc("GET /sdktypes", cloudTrailRecordedREST("GetSdkTypes", src, nil, handleAPIGWListSdkTypes))
	mux.HandleFunc("GET /sdktypes/{id}", cloudTrailRecordedREST("GetSdkType", src, nil, handleAPIGWGetSdkType))

	mux.HandleFunc("GET /usageplans/{usagePlanId}/usage", cloudTrailRecordedREST("GetUsage", src, nil, handleAPIGWGetUsage))
	tagsRoute("apigateway", "GET", cloudTrailRecordedREST("GetTags", src, nil, handleAPIGWGetTags))
}

func handleAPIGWGenerateClientCertificate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Description string            `json:"description"`
		Tags        map[string]string `json:"tags"`
	}
	if !apigwReadJSON(w, r, &req) {
		return
	}
	now := time.Now()
	id := apigwRandomLower(10)
	certPEM, keyPEM, err := apigwIssueClientCertificate(id, now)
	if err != nil {
		AWSError(w, "InternalFailure", err.Error(), http.StatusInternalServerError)
		return
	}
	c := APIGWClientCertificate{
		ClientCertificateId:   id,
		Description:           req.Description,
		PemEncodedCertificate: certPEM,
		CreatedDate:           now.Unix(),
		ExpirationDate:        now.AddDate(1, 0, 0).Unix(),
		Tags:                  req.Tags,
	}
	apigwClientCertificateKeys.Put(id, keyPEM)
	apigwClientCertificates.Put(id, c)
	sim.WriteJSON(w, http.StatusCreated, c)
}

func handleAPIGWListClientCertificates(w http.ResponseWriter, r *http.Request) {
	all := apigwClientCertificates.List()
	if all == nil {
		all = []APIGWClientCertificate{}
	}
	apigwWritePage(w, r, all, func(c APIGWClientCertificate) string { return c.ClientCertificateId })
}

func handleAPIGWGetClientCertificate(w http.ResponseWriter, r *http.Request) {
	c, ok := apigwClientCertificates.Get(sim.PathParam(r, "clientCertificateId"))
	if !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid client certificate identifier specified")
		return
	}
	sim.WriteJSON(w, http.StatusOK, c)
}

func handleAPIGWUpdateClientCertificate(w http.ResponseWriter, r *http.Request) {
	id := sim.PathParam(r, "clientCertificateId")
	c, ok := apigwClientCertificates.Get(id)
	if !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid client certificate identifier specified")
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
		if strings.TrimPrefix(op.Path, "/") == "description" {
			c.Description = op.Value
		}
	}
	apigwClientCertificates.Put(id, c)
	sim.WriteJSON(w, http.StatusOK, c)
}

func handleAPIGWDeleteClientCertificate(w http.ResponseWriter, r *http.Request) {
	id := sim.PathParam(r, "clientCertificateId")
	if !apigwClientCertificates.Delete(id) {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid client certificate identifier specified")
		return
	}
	apigwClientCertificateKeys.Delete(id)
	w.WriteHeader(http.StatusAccepted)
}

// The body is the certificate id padded into base64 lines, not a real
// certificate.
// apigwIssueClientCertificate mints the self-signed certificate API Gateway
// presents to an integration backend, valid for the year expirationDate
// reports, and returns it and its private key as PEM.
func apigwIssueClientCertificate(id string, notBefore time.Time) (certPEM, keyPEM string, err error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", "", err
	}
	tmpl := &x509.Certificate{
		Subject:     pkix.Name{CommonName: id},
		NotBefore:   notBefore,
		NotAfter:    notBefore.AddDate(1, 0, 0),
		KeyUsage:    x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	cert, err := simca.SelfSign(tmpl, key)
	if err != nil {
		return "", "", err
	}
	keyPEM, err = simca.PrivateKeyPEM(key)
	if err != nil {
		return "", "", err
	}
	return cert.PEM(), keyPEM, nil
}

func apigwRequireRestAPI(w http.ResponseWriter, id string) bool {
	if _, ok := apigwRestApis.Get(id); !ok {
		apigwMissingApi(w, id)
		return false
	}
	return true
}

func handleAPIGWListDocumentationParts(w http.ResponseWriter, r *http.Request) {
	apigwWriteApiPage(w, r, apigwDocParts, func(p APIGWDocumentationPart) string { return p.Id })
}

func handleAPIGWGetDocumentationPart(w http.ResponseWriter, r *http.Request) {
	restApiId := sim.PathParam(r, "restApiId")
	p, ok := apigwDocParts.Get(restApiId + "/" + sim.PathParam(r, "documentationPartId"))
	if !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid Documentation part identifier specified")
		return
	}
	sim.WriteJSON(w, http.StatusOK, p)
}

func handleAPIGWUpdateDocumentationPart(w http.ResponseWriter, r *http.Request) {
	restApiId := sim.PathParam(r, "restApiId")
	key := restApiId + "/" + sim.PathParam(r, "documentationPartId")
	item, ok := apigwDocParts.Get(key)
	if !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid Documentation part identifier specified")
		return
	}
	if !apigwPatchString(w, r, "properties", &item.Properties) {
		return
	}
	apigwDocParts.Put(key, item)
	sim.WriteJSON(w, http.StatusOK, item)
}

func handleAPIGWDeleteDocumentationPart(w http.ResponseWriter, r *http.Request) {
	restApiId := sim.PathParam(r, "restApiId")
	if !apigwRequireRestAPI(w, restApiId) {
		return
	}
	if !apigwDocParts.Delete(restApiId + "/" + sim.PathParam(r, "documentationPartId")) {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid Documentation part identifier specified")
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

func handleAPIGWListDocumentationVersions(w http.ResponseWriter, r *http.Request) {
	apigwWriteApiPage(w, r, apigwDocVersions, func(v APIGWDocumentationVersion) string { return v.Version })
}

func handleAPIGWGetDocumentationVersion(w http.ResponseWriter, r *http.Request) {
	restApiId := sim.PathParam(r, "restApiId")
	v, ok := apigwDocVersions.Get(restApiId + "/" + sim.PathParam(r, "documentationVersion"))
	if !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid documentation version specified")
		return
	}
	sim.WriteJSON(w, http.StatusOK, v)
}

func handleAPIGWUpdateDocumentationVersion(w http.ResponseWriter, r *http.Request) {
	restApiId := sim.PathParam(r, "restApiId")
	key := restApiId + "/" + sim.PathParam(r, "documentationVersion")
	item, ok := apigwDocVersions.Get(key)
	if !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid documentation version specified")
		return
	}
	if !apigwPatchString(w, r, "description", &item.Description) {
		return
	}
	apigwDocVersions.Put(key, item)
	sim.WriteJSON(w, http.StatusOK, item)
}

func handleAPIGWDeleteDocumentationVersion(w http.ResponseWriter, r *http.Request) {
	restApiId := sim.PathParam(r, "restApiId")
	if !apigwDocVersions.Delete(restApiId + "/" + sim.PathParam(r, "documentationVersion")) {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid documentation version specified")
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

func handleAPIGWPutGatewayResponse(w http.ResponseWriter, r *http.Request) {
	restApiId := sim.PathParam(r, "restApiId")
	if !apigwRequireRestAPI(w, restApiId) {
		return
	}
	responseType := sim.PathParam(r, "responseType")
	var req struct {
		StatusCode         string            `json:"statusCode"`
		ResponseParameters map[string]string `json:"responseParameters"`
		ResponseTemplates  map[string]string `json:"responseTemplates"`
	}
	if !apigwReadJSON(w, r, &req) {
		return
	}
	gr := APIGWGatewayResponse{
		ResponseType:       responseType,
		StatusCode:         req.StatusCode,
		ResponseParameters: req.ResponseParameters,
		ResponseTemplates:  req.ResponseTemplates,
		DefaultResponse:    false,
		RestApiId:          restApiId,
	}
	apigwGatewayResponses.Put(restApiId+"/"+responseType, gr)
	sim.WriteJSON(w, http.StatusCreated, gr)
}

func handleAPIGWListGatewayResponses(w http.ResponseWriter, r *http.Request) {
	restApiId := sim.PathParam(r, "restApiId")
	if !apigwRequireRestAPI(w, restApiId) {
		return
	}
	overrides := map[string]APIGWGatewayResponse{}
	for _, gr := range apigwGatewayResponses.List() {
		if gr.RestApiId == restApiId {
			overrides[gr.ResponseType] = gr
		}
	}
	out := []APIGWGatewayResponse{}
	for _, rt := range apigwDefaultGatewayResponseTypes {
		if gr, ok := overrides[rt]; ok {
			out = append(out, gr)
			continue
		}
		out = append(out, APIGWGatewayResponse{
			ResponseType:    rt,
			StatusCode:      apigwDefaultStatusCode(rt),
			DefaultResponse: true,
			RestApiId:       restApiId,
		})
	}
	apigwWritePage(w, r, out, func(g APIGWGatewayResponse) string { return g.ResponseType })
}

func handleAPIGWGetGatewayResponse(w http.ResponseWriter, r *http.Request) {
	restApiId := sim.PathParam(r, "restApiId")
	if !apigwRequireRestAPI(w, restApiId) {
		return
	}
	responseType := sim.PathParam(r, "responseType")
	if gr, ok := apigwGatewayResponses.Get(restApiId + "/" + responseType); ok {
		sim.WriteJSON(w, http.StatusOK, gr)
		return
	}
	if !apigwIsDefaultGatewayResponseType(responseType) {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid gateway response type specified")
		return
	}
	sim.WriteJSON(w, http.StatusOK, APIGWGatewayResponse{
		ResponseType:    responseType,
		StatusCode:      apigwDefaultStatusCode(responseType),
		DefaultResponse: true,
		RestApiId:       restApiId,
	})
}

func handleAPIGWUpdateGatewayResponse(w http.ResponseWriter, r *http.Request) {
	restApiId := sim.PathParam(r, "restApiId")
	if !apigwRequireRestAPI(w, restApiId) {
		return
	}
	responseType := sim.PathParam(r, "responseType")
	if !apigwIsDefaultGatewayResponseType(responseType) {
		if _, ok := apigwGatewayResponses.Get(restApiId + "/" + responseType); !ok {
			AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid gateway response type specified")
			return
		}
	}
	gr, ok := apigwGatewayResponses.Get(restApiId + "/" + responseType)
	if !ok {
		gr = APIGWGatewayResponse{
			ResponseType: responseType,
			StatusCode:   apigwDefaultStatusCode(responseType),
			RestApiId:    restApiId,
		}
	}
	ops, ok := apigwReadPatches(w, r)
	if !ok {
		return
	}
	for _, op := range ops {
		if refusal := apigwPatchGatewayResponse(&gr, op); refusal != nil {
			AWSError(w, refusal.Code, refusal.Message, refusal.Status)
			return
		}
	}
	gr.DefaultResponse = false
	apigwGatewayResponses.Put(restApiId+"/"+responseType, gr)
	sim.WriteJSON(w, http.StatusOK, gr)
}

func apigwPatchGatewayResponse(gr *APIGWGatewayResponse, op apigwPatchOp) *apigwRefusal {
	member, key, entry := apigwPatchEntry(op.Path)
	switch {
	case op.Path == "/statusCode" && op.Op == "replace":
		gr.StatusCode = op.Value
		return nil
	case entry && (member == "responseParameters" || member == "responseTemplates"):
		if op.Value == "" && (op.Op == "add" || op.Op == "replace") {
			return &apigwRefusal{Code: "BadRequestException", Status: http.StatusBadRequest, Message: "Invalid null or empty value in " + member}
		}
		if member == "responseParameters" {
			return apigwPatchHeldEntry(&gr.ResponseParameters, key, op, apigwParseString, "Invalid parameter name specified")
		}
		return apigwPatchHeldEntry(&gr.ResponseTemplates, key, op, apigwParseString, "Content-Type specified was not found")
	}
	return &apigwRefusal{Code: "BadRequestException", Status: http.StatusBadRequest, Message: apigwUnsupportedPatch(op)}
}

func handleAPIGWDeleteGatewayResponse(w http.ResponseWriter, r *http.Request) {
	restApiId := sim.PathParam(r, "restApiId")
	if !apigwRequireRestAPI(w, restApiId) {
		return
	}
	if !apigwGatewayResponses.Delete(restApiId + "/" + sim.PathParam(r, "responseType")) {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Gateway response type not defined on api")
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

func apigwIsDefaultGatewayResponseType(rt string) bool {
	for _, t := range apigwDefaultGatewayResponseTypes {
		if t == rt {
			return true
		}
	}
	return false
}

func apigwDefaultStatusCode(rt string) string {
	switch rt {
	case "DEFAULT_5XX", "API_CONFIGURATION_ERROR", "AUTHORIZER_CONFIGURATION_ERROR",
		"AUTHORIZER_FAILURE", "INTEGRATION_FAILURE":
		return "500"
	case "INTEGRATION_TIMEOUT":
		return "504"
	case "RESOURCE_NOT_FOUND", "MISSING_AUTHENTICATION_TOKEN":
		return "404"
	case "UNAUTHORIZED", "EXPIRED_TOKEN", "INVALID_SIGNATURE", "ACCESS_DENIED":
		return "403"
	case "INVALID_API_KEY":
		return "403"
	case "QUOTA_EXCEEDED", "THROTTLED":
		return "429"
	case "REQUEST_TOO_LARGE":
		return "413"
	case "UNSUPPORTED_MEDIA_TYPE":
		return "415"
	default:
		return "400"
	}
}

func handleAPIGWGetRequestValidator(w http.ResponseWriter, r *http.Request) {
	restApiId := sim.PathParam(r, "restApiId")
	rv, ok := apigwRequestValidators.Get(restApiId + "/" + sim.PathParam(r, "requestValidatorId"))
	if !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid Request Validator identifier specified")
		return
	}
	sim.WriteJSON(w, http.StatusOK, rv)
}

func handleAPIGWGetModelTemplate(w http.ResponseWriter, r *http.Request) {
	restApiId := sim.PathParam(r, "restApiId")
	modelName := sim.PathParam(r, "modelName")
	m, ok := apigwModels.Get(restApiId + "/" + modelName)
	if !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid Model name specified")
		return
	}
	// GetModelTemplate derives a sample body from the model's JSON schema.
	tmpl := fmt.Sprintf("#set($inputRoot = $input.path('$'))\n{\n  \"_model\": \"%s\",\n  \"_schema\": %s\n}", m.Name, strconv.Quote(m.Schema))
	sim.WriteJSON(w, http.StatusOK, map[string]any{"value": tmpl})
}

func apigwLoadAccount() APIGWAccount {
	if acct, ok := apigwAccount.Get("account"); ok {
		return acct
	}
	return APIGWAccount{
		ThrottleSettings: &APIGWThrottleSettings{BurstLimit: 5000, RateLimit: 10000},
		Features:         []string{"UsagePlans"},
		ApiKeyVersion:    "4",
	}
}

func handleAPIGWGetAccount(w http.ResponseWriter, r *http.Request) {
	sim.WriteJSON(w, http.StatusOK, apigwLoadAccount())
}

func handleAPIGWUpdateAccount(w http.ResponseWriter, r *http.Request) {
	acct := apigwLoadAccount()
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
		if strings.TrimPrefix(op.Path, "/") == "cloudwatchRoleArn" {
			acct.CloudwatchRoleArn = op.Value
		}
	}
	apigwAccount.Put("account", acct)
	sim.WriteJSON(w, http.StatusOK, acct)
}

func handleAPIGWGetSdk(w http.ResponseWriter, r *http.Request) {
	restApiId := sim.PathParam(r, "restApiId")
	stageName := sim.PathParam(r, "stageName")
	sdkType := sim.PathParam(r, "sdkType")
	if _, ok := apigwRestApis.Get(restApiId); !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid REST API identifier specified")
		return
	}
	if _, ok := apigwStages.Get(restApiId + "/" + stageName); !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid stage identifier specified")
		return
	}
	if !apigwSdkTypeExists(sdkType) {
		AWSError(w, "NotFoundException", "No SDK type called "+sdkType+" exists", http.StatusNotFound)
		return
	}
	// The real GetSdk streams a zip of generated sources; this zip carries only a
	// manifest line naming the target.
	body := apigwSdkZip(restApiId, stageName, sdkType)
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%s_%s_%s.zip", restApiId, stageName, sdkType))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

func apigwSdkZip(restApiId, stageName, sdkType string) []byte {
	manifest := fmt.Sprintf("sdk=%s api=%s stage=%s", sdkType, restApiId, stageName)
	return append([]byte("PK\x03\x04"), []byte(manifest)...)
}

func handleAPIGWListSdkTypes(w http.ResponseWriter, r *http.Request) {
	apigwWritePage(w, r, apigwSdkTypes(), func(t map[string]any) string { return fmt.Sprint(t["id"]) })
}

func handleAPIGWGetSdkType(w http.ResponseWriter, r *http.Request) {
	id := sim.PathParam(r, "id")
	for _, t := range apigwSdkTypes() {
		if t["id"] == id {
			sim.WriteJSON(w, http.StatusOK, t)
			return
		}
	}
	AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid SDK type specified")
}

func apigwSdkTypeExists(id string) bool {
	for _, t := range apigwSdkTypes() {
		if t["id"] == id {
			return true
		}
	}
	return false
}

func handleAPIGWGetTags(w http.ResponseWriter, r *http.Request) {
	arn := sim.PathParam(r, "resourceArn")
	tags, ok := apigwTagsForARN(arn)
	if !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid resource ARN specified")
		return
	}
	if tags == nil {
		tags = map[string]string{}
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{"tags": tags})
}

func apigwPatchString(w http.ResponseWriter, r *http.Request, path string, value *string) bool {
	ops, ok := apigwReadPatches(w, r)
	if !ok {
		return false
	}
	for _, op := range ops {
		if msg := apigwReplaceOnlyPatch(op, "/"+path); msg != "" {
			AWSError(w, "BadRequestException", msg, http.StatusBadRequest)
			return false
		}
		*value = op.Value
	}
	return true
}
