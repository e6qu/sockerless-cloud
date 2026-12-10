package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
)

// apigwDocLocationFields lists, per documentation part type, the location
// fields the type takes beyond type itself, and those it requires.
var apigwDocLocationFields = map[string]struct{ valid, required []string }{
	"API":             {},
	"AUTHORIZER":      {valid: []string{"name"}},
	"MODEL":           {valid: []string{"name"}},
	"RESOURCE":        {valid: []string{"path"}},
	"METHOD":          {valid: []string{"path", "method"}},
	"QUERY_PARAMETER": {valid: []string{"path", "method", "name"}},
	"REQUEST_BODY":    {valid: []string{"path", "method"}},
	"REQUEST_HEADER":  {valid: []string{"path", "method", "name"}, required: []string{"name"}},
	"PATH_PARAMETER":  {valid: []string{"path", "method", "name"}, required: []string{"name"}},
	"RESPONSE":        {valid: []string{"path", "method", "statusCode"}},
	"RESPONSE_HEADER": {valid: []string{"path", "method", "statusCode", "name"}, required: []string{"name"}},
	"RESPONSE_BODY":   {valid: []string{"path", "method", "statusCode"}},
}

// apigwNormalizeDocLocation checks a location against its type and fills the
// defaults the type gives an omitted field: path /, method and status code *.
// A non-empty refusal is the message that rejects the location.
func apigwNormalizeDocLocation(loc APIGWDocumentationPartLocation) (APIGWDocumentationPartLocation, string) {
	fields, ok := apigwDocLocationFields[loc.Type]
	if !ok {
		return loc, "Invalid documentation part location type: " + loc.Type
	}
	given := map[string]*string{"path": &loc.Path, "method": &loc.Method, "statusCode": &loc.StatusCode, "name": &loc.Name}
	for _, field := range []string{"path", "method", "statusCode", "name"} {
		if *given[field] != "" && !slices.Contains(fields.valid, field) {
			return loc, fmt.Sprintf("Invalid location field %s for documentation part type %s", field, loc.Type)
		}
	}
	for _, field := range fields.required {
		if *given[field] == "" {
			return loc, fmt.Sprintf("Location field %s is required for documentation part type %s", field, loc.Type)
		}
	}
	defaults := map[string]string{"path": "/", "method": "*", "statusCode": "*"}
	for field, def := range defaults {
		if slices.Contains(fields.valid, field) && *given[field] == "" {
			*given[field] = def
		}
	}
	return loc, ""
}

func apigwDocPartAt(apiId string, loc APIGWDocumentationPartLocation) (APIGWDocumentationPart, bool) {
	for _, p := range apigwListItems(apigwDocParts, apiId) {
		if p.Location == loc {
			return p, true
		}
	}
	return APIGWDocumentationPart{}, false
}

type oasDocumentationPart struct {
	Location   APIGWDocumentationPartLocation `json:"location"`
	Properties json.RawMessage                `json:"properties"`
}

type oasDocumentation struct {
	Version            string                 `json:"version"`
	DocumentationParts []oasDocumentationPart `json:"documentationParts"`
}

// apigwMergeDocProperties lays the imported attributes over the existing
// ones: an imported attribute replaces its namesake, and the rest stay.
func apigwMergeDocProperties(existing string, imported json.RawMessage) string {
	var base, over map[string]json.RawMessage
	if json.Unmarshal([]byte(existing), &base) != nil || json.Unmarshal(imported, &over) != nil {
		return string(imported)
	}
	for k, v := range over {
		base[k] = v
	}
	out, err := json.Marshal(base)
	if err != nil {
		return string(imported)
	}
	return string(out)
}

// apigwImportDocParts applies an x-amazon-apigateway-documentation object to
// the API's documentation parts. Overwrite replaces the collection; merge adds
// new parts and merges the attributes of parts already at a location.
func apigwImportDocParts(apiId string, doc *oasDocumentation, overwrite bool) ([]string, []string) {
	var parts []APIGWDocumentationPart
	var errs []string
	for i, in := range doc.DocumentationParts {
		loc, refusal := apigwNormalizeDocLocation(in.Location)
		if refusal != "" {
			errs = append(errs, fmt.Sprintf("Documentation part %d: %s", i, refusal))
			continue
		}
		if !json.Valid(in.Properties) {
			errs = append(errs, fmt.Sprintf("Documentation part %d: properties must be a JSON value", i))
			continue
		}
		parts = append(parts, APIGWDocumentationPart{Location: loc, Properties: string(in.Properties), RestApiId: apiId})
	}
	if len(errs) > 0 {
		return nil, errs
	}
	if overwrite {
		apigwDropKeyed(apigwDocParts, apiId)
	}
	ids := []string{}
	for _, p := range parts {
		if existing, ok := apigwDocPartAt(apiId, p.Location); ok {
			existing.Properties = apigwMergeDocProperties(existing.Properties, json.RawMessage(p.Properties))
			apigwDocParts.Put(apiId+"/"+existing.Id, existing)
			ids = append(ids, existing.Id)
			continue
		}
		p.Id = apigwRandomLower(10)
		apigwDocParts.Put(apiId+"/"+p.Id, p)
		ids = append(ids, p.Id)
	}
	return ids, nil
}

func handleAPIGWImportDocumentationParts(w http.ResponseWriter, r *http.Request) {
	restApiId := sim.PathParam(r, "restApiId")
	if !apigwRequireRestAPI(w, restApiId) {
		return
	}
	mode := strings.ToLower(r.URL.Query().Get("mode"))
	if mode == "" {
		mode = "merge"
	}
	if mode != "merge" && mode != "overwrite" {
		AWSError(w, "BadRequestException", "Invalid mode specified: "+mode, http.StatusBadRequest)
		return
	}
	doc, err := apigwParseOpenAPI(apigwReadRawBody(r))
	if err != nil {
		AWSError(w, "BadRequestException", "Invalid OpenAPI input: "+err.Error(), http.StatusBadRequest)
		return
	}
	documentation := doc.Documentation
	if documentation == nil {
		documentation = &oasDocumentation{}
	}
	ids, errs := apigwImportDocParts(restApiId, documentation, mode == "overwrite")
	if len(errs) > 0 {
		AWSError(w, "BadRequestException", "Errors found during import:\n\t"+strings.Join(errs, "\n\t"), http.StatusBadRequest)
		return
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{"ids": ids, "warnings": []string{}})
}

func handleAPIGWCreateDocumentationPart(w http.ResponseWriter, r *http.Request) {
	restApiId := sim.PathParam(r, "restApiId")
	if !apigwRequireRestAPI(w, restApiId) {
		return
	}
	var req struct {
		Location   APIGWDocumentationPartLocation `json:"location"`
		Properties string                         `json:"properties"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "BadRequestException", err.Error(), http.StatusBadRequest)
		return
	}
	loc, refusal := apigwNormalizeDocLocation(req.Location)
	if refusal != "" {
		AWSError(w, "BadRequestException", refusal, http.StatusBadRequest)
		return
	}
	if !json.Valid([]byte(req.Properties)) {
		AWSError(w, "BadRequestException", "Documentation part properties must be a JSON string", http.StatusBadRequest)
		return
	}
	if _, exists := apigwDocPartAt(restApiId, loc); exists {
		AWSError(w, "ConflictException", "Documentation part already exists for the specified location", http.StatusConflict)
		return
	}
	p := APIGWDocumentationPart{Id: apigwRandomLower(10), Location: loc, Properties: req.Properties, RestApiId: restApiId}
	apigwDocParts.Put(restApiId+"/"+p.Id, p)
	sim.WriteJSON(w, http.StatusCreated, p)
}

// handleAPIGWCreateDocumentationVersion snapshots the API's documentation
// parts under the version and, given a stage, associates the stage with it.
func handleAPIGWCreateDocumentationVersion(w http.ResponseWriter, r *http.Request) {
	restApiId := sim.PathParam(r, "restApiId")
	if !apigwRequireRestAPI(w, restApiId) {
		return
	}
	var req struct {
		DocumentationVersion string `json:"documentationVersion"`
		StageName            string `json:"stageName"`
		Description          string `json:"description"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "BadRequestException", err.Error(), http.StatusBadRequest)
		return
	}
	if req.DocumentationVersion == "" {
		AWSError(w, "BadRequestException", "Documentation version identifier must be specified", http.StatusBadRequest)
		return
	}
	key := restApiId + "/" + req.DocumentationVersion
	if _, exists := apigwDocVersions.Get(key); exists {
		AWSError(w, "ConflictException", "Documentation version already exists", http.StatusConflict)
		return
	}
	if req.StageName != "" {
		stage, ok := apigwStages.Get(apigwStageKey(restApiId, req.StageName))
		if !ok {
			AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid stage identifier specified")
			return
		}
		stage.DocumentationVersion = req.DocumentationVersion
		apigwStages.Put(apigwStageKey(restApiId, req.StageName), stage)
	}
	v := APIGWDocumentationVersion{
		Version:     req.DocumentationVersion,
		CreatedDate: time.Now().Unix(),
		Description: req.Description,
		RestApiId:   restApiId,
		Parts:       apigwListItems(apigwDocParts, restApiId),
	}
	apigwDocVersions.Put(key, v)
	sim.WriteJSON(w, http.StatusCreated, v)
}

// apigwExportDocumentation renders the documentation version a stage is
// associated with as the x-amazon-apigateway-documentation object.
func apigwExportDocumentation(stage APIGWStage) (map[string]any, bool) {
	if stage.DocumentationVersion == "" {
		return nil, false
	}
	v, ok := apigwDocVersions.Get(stage.RestApiId + "/" + stage.DocumentationVersion)
	if !ok {
		return nil, false
	}
	parts := []any{}
	for _, p := range v.Parts {
		var props any
		if json.Unmarshal([]byte(p.Properties), &props) != nil {
			props = p.Properties
		}
		parts = append(parts, map[string]any{"location": p.Location, "properties": props})
	}
	return map[string]any{"version": v.Version, "documentationParts": parts}, true
}
