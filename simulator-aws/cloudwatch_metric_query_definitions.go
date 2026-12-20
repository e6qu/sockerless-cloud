package main

import (
	"encoding/base64"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/e6qu/sockerless-cloud/sim"
)

// A saved query that CloudWatch keys by a service-assigned Id and addresses by
// a Path unique in the account and Region.
type CWMetricQueryDefinition struct {
	Id         string            `json:"Id"`
	Arn        string            `json:"Arn"`
	Path       string            `json:"Path"`
	Expression string            `json:"Expression"`
	Type       string            `json:"Type"`
	CreatedAt  int64             `json:"CreatedAt"`
	UpdatedAt  int64             `json:"UpdatedAt"`
	Tags       map[string]string `json:"Tags,omitempty"`
}

var cwMetricQueryDefinitions sim.Store[CWMetricQueryDefinition]

// The model caps definitions at 1,000 per Region.
const cwMetricQueryDefinitionLimit = 1000

type cwMetricQueryDefinitionFailure struct {
	code, message string
	status        int
}

func cwMetricQueryDefinitionArn(id string) string {
	return awsRegionalARN("cloudwatch", "metric-query-definition/"+id)
}

func cwMetricQueryDefinitionByArn(arn string) (CWMetricQueryDefinition, bool) {
	for _, d := range cwMetricQueryDefinitions.List() {
		if d.Arn == arn {
			return d, true
		}
	}
	return CWMetricQueryDefinition{}, false
}

func cwValidateMetricQueryDefinition(path, expression, queryType string) *cwMetricQueryDefinitionFailure {
	invalid := func(msg string) *cwMetricQueryDefinitionFailure {
		return &cwMetricQueryDefinitionFailure{code: "InvalidParameterValue", message: msg, status: http.StatusBadRequest}
	}
	switch {
	case path == "":
		return &cwMetricQueryDefinitionFailure{code: "MissingParameter", message: "The parameter Path is required.", status: http.StatusBadRequest}
	case expression == "":
		return &cwMetricQueryDefinitionFailure{code: "MissingParameter", message: "The parameter Expression is required.", status: http.StatusBadRequest}
	case queryType == "":
		return &cwMetricQueryDefinitionFailure{code: "MissingParameter", message: "The parameter Type is required.", status: http.StatusBadRequest}
	case utf8.RuneCountInString(path) > 1024 || len(path) > 1015:
		return invalid("The parameter Path must be at most 1,015 bytes in UTF-8.")
	case strings.HasPrefix(path, "/") || strings.HasSuffix(path, "/"):
		return invalid("The parameter Path cannot start or end with a slash.")
	case strings.Contains(path, "//"):
		return invalid("The parameter Path cannot contain consecutive slashes.")
	case utf8.RuneCountInString(expression) > 65536:
		return invalid("The parameter Expression must be at most 65,536 characters.")
	}
	switch queryType {
	case "PROMQL", "SQL", "METRIC_MATH":
		return nil
	}
	return invalid("The parameter Type must be one of PROMQL, SQL or METRIC_MATH.")
}

// An Id names a definition to replace; without one, Put creates. Tags apply
// only on create.
func cwPutMetricQueryDefinition(id, path, expression, queryType string, tags []cwTagKV) (CWMetricQueryDefinition, *cwMetricQueryDefinitionFailure) {
	if f := cwValidateMetricQueryDefinition(path, expression, queryType); f != nil {
		return CWMetricQueryDefinition{}, f
	}
	var existing CWMetricQueryDefinition
	if id != "" {
		d, ok := cwMetricQueryDefinitions.Get(id)
		if !ok {
			return CWMetricQueryDefinition{}, &cwMetricQueryDefinitionFailure{code: "ResourceNotFoundException",
				message: "Metric data query definition " + id + " does not exist", status: http.StatusNotFound}
		}
		existing = d
	}
	all := cwMetricQueryDefinitions.List()
	for _, d := range all {
		if d.Path == path && d.Id != id {
			return CWMetricQueryDefinition{}, &cwMetricQueryDefinitionFailure{code: "ConflictException",
				message: "A metric data query definition with path " + path + " already exists", status: http.StatusConflict}
		}
	}
	now := time.Now().UTC().UnixMilli()
	if id == "" {
		if len(all) >= cwMetricQueryDefinitionLimit {
			return CWMetricQueryDefinition{}, &cwMetricQueryDefinitionFailure{code: "LimitExceededException",
				message: "The account already has 1000 metric data query definitions in this Region", status: http.StatusBadRequest}
		}
		id = sim.NewUUID()
		existing = CWMetricQueryDefinition{Id: id, Arn: cwMetricQueryDefinitionArn(id), CreatedAt: now}
		if len(tags) > 0 {
			existing.Tags = map[string]string{}
			for _, t := range tags {
				existing.Tags[t.Key] = t.Value
			}
		}
	}
	existing.Path, existing.Expression, existing.Type, existing.UpdatedAt = path, expression, queryType, now
	cwMetricQueryDefinitions.Put(id, existing)
	return existing, nil
}

// Page in Path order; the token carries the last Path served, so deletes
// between pages neither skip nor repeat a definition.
func cwListMetricQueryDefinitions(maxResults int, nextToken string) ([]CWMetricQueryDefinition, string, *cwMetricQueryDefinitionFailure) {
	if maxResults == 0 {
		maxResults = 100
	}
	if maxResults < 1 || maxResults > 100 {
		return nil, "", &cwMetricQueryDefinitionFailure{code: "InvalidParameterValue",
			message: "The parameter MaxResults must be between 1 and 100.", status: http.StatusBadRequest}
	}
	after := ""
	if nextToken != "" {
		b, err := base64.RawURLEncoding.DecodeString(nextToken)
		if err != nil || len(b) == 0 {
			return nil, "", &cwMetricQueryDefinitionFailure{code: "InvalidNextToken",
				message: "The service returned an invalid NextToken.", status: http.StatusBadRequest}
		}
		after = string(b)
	}
	all := cwMetricQueryDefinitions.List()
	sort.Slice(all, func(i, j int) bool { return all[i].Path < all[j].Path })
	page := make([]CWMetricQueryDefinition, 0, maxResults)
	for _, d := range all {
		if after != "" && d.Path <= after {
			continue
		}
		if len(page) == maxResults {
			return page, base64.RawURLEncoding.EncodeToString([]byte(page[len(page)-1].Path)), nil
		}
		page = append(page, d)
	}
	return page, "", nil
}

func cwMetricQueryDefinitionJSON(d CWMetricQueryDefinition) map[string]any {
	return map[string]any{
		"Id": d.Id, "Arn": d.Arn, "Path": d.Path, "Expression": d.Expression, "Type": d.Type,
		"CreatedAt": float64(d.CreatedAt) / 1000, "UpdatedAt": float64(d.UpdatedAt) / 1000,
	}
}

func registerCloudWatchMetricQueryDefinitionsJSON(r *AWSRouter) {
	r.Register("GraniteServiceVersion20100801.PutMetricDataQueryDefinition", handleCWJSONPutMetricDataQueryDefinition)
	r.Register("GraniteServiceVersion20100801.GetMetricDataQueryDefinition", handleCWJSONGetMetricDataQueryDefinition)
	r.Register("GraniteServiceVersion20100801.ListMetricDataQueryDefinitions", handleCWJSONListMetricDataQueryDefinitions)
	r.Register("GraniteServiceVersion20100801.DeleteMetricDataQueryDefinition", handleCWJSONDeleteMetricDataQueryDefinition)
}

func handleCWJSONPutMetricDataQueryDefinition(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Id         string    `json:"Id"`
		Path       string    `json:"Path"`
		Expression string    `json:"Expression"`
		Type       string    `json:"Type"`
		Tags       []cwTagKV `json:"Tags"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidParameterValue", "invalid request body", http.StatusBadRequest)
		return
	}
	d, f := cwPutMetricQueryDefinition(req.Id, req.Path, req.Expression, req.Type, req.Tags)
	if f != nil {
		AWSError(w, f.code, f.message, f.status)
		return
	}
	sim.WriteJSON(w, http.StatusOK, cwMetricQueryDefinitionJSON(d))
}

func handleCWJSONGetMetricDataQueryDefinition(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Id string `json:"Id"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidParameterValue", "invalid request body", http.StatusBadRequest)
		return
	}
	d, ok := cwMetricQueryDefinitions.Get(req.Id)
	if !ok {
		AWSErrorf(w, "ResourceNotFoundException", http.StatusNotFound, "Metric data query definition %s does not exist", req.Id)
		return
	}
	sim.WriteJSON(w, http.StatusOK, cwMetricQueryDefinitionJSON(d))
}

func handleCWJSONListMetricDataQueryDefinitions(w http.ResponseWriter, r *http.Request) {
	var req struct {
		MaxResults int    `json:"MaxResults"`
		NextToken  string `json:"NextToken"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidParameterValue", "invalid request body", http.StatusBadRequest)
		return
	}
	page, next, f := cwListMetricQueryDefinitions(req.MaxResults, req.NextToken)
	if f != nil {
		AWSError(w, f.code, f.message, f.status)
		return
	}
	items := make([]map[string]any, 0, len(page))
	for _, d := range page {
		items = append(items, map[string]any{"Id": d.Id, "Path": d.Path, "Type": d.Type, "UpdatedAt": float64(d.UpdatedAt) / 1000})
	}
	out := map[string]any{"Items": items}
	if next != "" {
		out["NextToken"] = next
	}
	sim.WriteJSON(w, http.StatusOK, out)
}

// Deleting an absent definition succeeds: the operation is idempotent.
func handleCWJSONDeleteMetricDataQueryDefinition(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Id string `json:"Id"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidParameterValue", "invalid request body", http.StatusBadRequest)
		return
	}
	cwMetricQueryDefinitions.Delete(req.Id)
	sim.WriteJSON(w, http.StatusOK, map[string]any{})
}

func registerCloudWatchMetricQueryDefinitionsQuery(r *AWSQueryRouter) {
	r.Register("PutMetricDataQueryDefinition", handleCWQueryPutMetricDataQueryDefinition)
	r.Register("GetMetricDataQueryDefinition", handleCWQueryGetMetricDataQueryDefinition)
	r.Register("ListMetricDataQueryDefinitions", handleCWQueryListMetricDataQueryDefinitions)
	r.Register("DeleteMetricDataQueryDefinition", handleCWQueryDeleteMetricDataQueryDefinition)
}

func cwQueryMetricQueryDefinitionFail(w http.ResponseWriter, f *cwMetricQueryDefinitionFailure) {
	awsWriteError(w, awsErrorEnvelope{Protocol: awsQuery, Namespace: cwQueryNamespace}, f.status, f.code, f.message, "")
}

func cwMetricQueryDefinitionXML(d CWMetricQueryDefinition) string {
	var b []byte
	b = cwQueryAppendf(b, "<Id>%s</Id><Arn>%s</Arn><Path>%s</Path>", xmlEscape(d.Id), xmlEscape(d.Arn), xmlEscape(d.Path))
	b = cwQueryAppendf(b, "<Expression>%s</Expression><Type>%s</Type>", xmlEscape(d.Expression), d.Type)
	b = cwQueryAppendf(b, "<CreatedAt>%s</CreatedAt><UpdatedAt>%s</UpdatedAt>",
		time.UnixMilli(d.CreatedAt).UTC().Format(time.RFC3339Nano), time.UnixMilli(d.UpdatedAt).UTC().Format(time.RFC3339Nano))
	return string(b)
}

func handleCWQueryPutMetricDataQueryDefinition(w http.ResponseWriter, r *http.Request) {
	var tags []cwTagKV
	for i := 1; ; i++ {
		key := r.FormValue("Tags.member." + strconv.Itoa(i) + ".Key")
		if key == "" {
			break
		}
		tags = append(tags, cwTagKV{Key: key, Value: r.FormValue("Tags.member." + strconv.Itoa(i) + ".Value")})
	}
	d, f := cwPutMetricQueryDefinition(r.FormValue("Id"), r.FormValue("Path"), r.FormValue("Expression"), r.FormValue("Type"), tags)
	if f != nil {
		cwQueryMetricQueryDefinitionFail(w, f)
		return
	}
	cwQueryResult(w, "PutMetricDataQueryDefinition", cwMetricQueryDefinitionXML(d))
}

func handleCWQueryGetMetricDataQueryDefinition(w http.ResponseWriter, r *http.Request) {
	d, ok := cwMetricQueryDefinitions.Get(r.FormValue("Id"))
	if !ok {
		cwQueryNotFound(w, "Metric data query definition "+r.FormValue("Id")+" does not exist")
		return
	}
	cwQueryResult(w, "GetMetricDataQueryDefinition", cwMetricQueryDefinitionXML(d))
}

func handleCWQueryListMetricDataQueryDefinitions(w http.ResponseWriter, r *http.Request) {
	maxResults := 0
	if v := r.FormValue("MaxResults"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			cwQueryError(w, "InvalidParameterValue", "The parameter MaxResults must be an integer.")
			return
		}
		maxResults = n
	}
	page, next, f := cwListMetricQueryDefinitions(maxResults, r.FormValue("NextToken"))
	if f != nil {
		cwQueryMetricQueryDefinitionFail(w, f)
		return
	}
	var b []byte
	b = append(b, "<Items>"...)
	for _, d := range page {
		b = cwQueryAppendf(b, "<member><Id>%s</Id><Path>%s</Path><Type>%s</Type><UpdatedAt>%s</UpdatedAt></member>",
			xmlEscape(d.Id), xmlEscape(d.Path), d.Type, time.UnixMilli(d.UpdatedAt).UTC().Format(time.RFC3339Nano))
	}
	b = append(b, "</Items>"...)
	if next != "" {
		b = cwQueryAppendf(b, "<NextToken>%s</NextToken>", next)
	}
	cwQueryResult(w, "ListMetricDataQueryDefinitions", string(b))
}

func handleCWQueryDeleteMetricDataQueryDefinition(w http.ResponseWriter, r *http.Request) {
	cwMetricQueryDefinitions.Delete(r.FormValue("Id"))
	cwQueryEmptyResponse(w, "DeleteMetricDataQueryDefinition")
}
