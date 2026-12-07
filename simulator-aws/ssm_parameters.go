package main

import (
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
)

// SSMParameter is an AWS Systems Manager Parameter Store parameter of type
// String, StringList or SecureString. A SecureString's Value holds its
// ciphertext (ssm_securestring.go).
type SSMParameter struct {
	Name             string  `json:"Name"`
	Type             string  `json:"Type"`
	Value            string  `json:"Value"`
	Version          int64   `json:"Version"`
	LastModifiedDate float64 `json:"LastModifiedDate"`
	ARN              string  `json:"ARN"`
	DataType         string  `json:"DataType,omitempty"`
	Description      string  `json:"Description,omitempty"`
	Tier             string  `json:"Tier,omitempty"`
	KeyId            string  `json:"KeyId,omitempty"`
	AllowedPattern   string  `json:"AllowedPattern,omitempty"`

	Policies []SSMParameterPolicy `json:"Policies,omitempty"`
}

// SSMTag is a tag on a Systems Manager resource, keyed by the (ResourceType,
// ResourceId) pair.
type SSMTag struct {
	Key   string `json:"Key"`
	Value string `json:"Value"`
}

var ssmParams sim.Store[SSMParameter]

// ssmResourceTags maps "<ResourceType>/<ResourceId>" to its tags, held apart from
// the resource as Systems Manager holds them, so tagging never rewrites the
// resource row.
var ssmResourceTags sim.Store[[]SSMTag]

func ssmTagKey(resourceType, resourceID string) string {
	return resourceType + "/" + resourceID
}

// ssmTaggedARNTypes maps the resource segment of a Systems Manager ARN to the
// ResourceTypeForTagging the tagging operations name it by.
var ssmTaggedARNTypes = map[string]string{
	"association":          "Association",
	"automation-execution": "Automation",
	"cloud-connector":      "CloudConnector",
	"document":             "Document",
	"maintenancewindow":    "MaintenanceWindow",
	"managed-instance":     "ManagedInstance",
	"opsitem":              "OpsItem",
	"opsmetadata":          "OpsMetadata",
	"parameter":            "Parameter",
	"patchbaseline":        "PatchBaseline",
}

// ssmTagsForARN returns the tags of the Systems Manager resource an ARN names.
// A parameter's ARN drops the name's leading slash, which the tagging call
// that stored its tags may have carried.
func ssmTagsForARN(arn string) (map[string]string, bool) {
	fields := strings.SplitN(arn, ":", 6)
	if len(fields) < 6 || fields[2] != "ssm" {
		return nil, false
	}
	segment, id, ok := strings.Cut(fields[5], "/")
	resourceType, tagged := ssmTaggedARNTypes[segment]
	if !ok || !tagged {
		return nil, false
	}
	ids := []string{id}
	if resourceType == "Parameter" {
		ids = append(ids, "/"+id)
	}
	for _, candidate := range ids {
		tags, found := ssmResourceTags.Get(ssmTagKey(resourceType, candidate))
		if !found || len(tags) == 0 {
			continue
		}
		out := make(map[string]string, len(tags))
		for _, t := range tags {
			out[t.Key] = t.Value
		}
		return out, true
	}
	return nil, false
}

// ssmTagOnCreate stores the tags a create carries where the tagging
// operations read and write them.
func ssmTagOnCreate(resourceType, resourceID string, tags []SSMTag) {
	if len(tags) == 0 {
		return
	}
	ssmResourceTags.Put(ssmTagKey(resourceType, resourceID), tags)
}

func ssmParamArn(name string) string {
	// The ARN path keeps the parameter name's leading slash.
	return "arn:aws:ssm:" + awsRegion() + ":" + awsAccountID() + ":parameter" + ensureLeadingSlash(name)
}

func ensureLeadingSlash(s string) string {
	if !strings.HasPrefix(s, "/") {
		return "/" + s
	}
	return s
}

var ssmNamePattern = regexp.MustCompile(`^[a-zA-Z0-9_./-]+$`)

const ssmMaxHierarchyLevels = 15

// ssmNameRefusal holds a parameter name to the PutParameter reference: letters,
// numbers, _ . - and the / between levels, no spaces, at most 15 levels, and
// no "aws" or "ssm" prefix in any case.
func ssmNameRefusal(name string) (code, message string) {
	if strings.ContainsAny(name, " \t") {
		return "ValidationException", "Parameter name: can't contain spaces."
	}
	bare := strings.ToLower(strings.TrimPrefix(name, "/"))
	if !ssmNamePattern.MatchString(name) || strings.HasPrefix(bare, "aws") || strings.HasPrefix(bare, "ssm") {
		return "ParameterPatternMismatchException", "The parameter name isn't valid."
	}
	if strings.Count(ensureLeadingSlash(name), "/") > ssmMaxHierarchyLevels {
		return "HierarchyLevelLimitExceededException", "A hierarchy can have a maximum of 15 levels. For more information, " +
			"see Requirements and constraints for parameter names in the Amazon Web Services Systems Manager User Guide."
	}
	return "", ""
}

// ssmResolveName returns the name of the parameter a name or ARN names. An
// ARN's path keeps a leading slash whether or not the name has one, so it
// names /name when that parameter exists and name otherwise.
func ssmResolveName(nameOrARN string) string {
	_, path, ok := strings.Cut(nameOrARN, ":parameter/")
	if !ok || !strings.HasPrefix(nameOrARN, "arn:") {
		return nameOrARN
	}
	if _, found := ssmParams.Get("/" + path); found {
		return "/" + path
	}
	return path
}

func ssmParameterExists(resourceID string) bool {
	if _, ok := ssmParams.Get(resourceID); ok {
		return true
	}
	_, ok := ssmParams.Get(ensureLeadingSlash(resourceID))
	return ok
}

func registerSSMParameterStore(r *AWSRouter, srv *sim.Server) {
	ssmParams = sim.MakeStore[SSMParameter](srv.DB(), "ssm_parameters")
	ssmResourceTags = sim.MakeStore[[]SSMTag](srv.DB(), "ssm_resource_tags")
	ssmParamVersions = sim.MakeStore[[]SSMParameterVersionRow](srv.DB(), "ssm_param_versions")
	registerSSMParameterPolicies(srv)

	r.Register("AmazonSSM.PutParameter", handleSSMPutParameter)
	r.Register("AmazonSSM.GetParameter", handleSSMGetParameter)
	r.Register("AmazonSSM.GetParameters", handleSSMGetParameters)
	r.Register("AmazonSSM.GetParametersByPath", handleSSMGetParametersByPath)
	r.Register("AmazonSSM.DescribeParameters", handleSSMDescribeParameters)
	r.Register("AmazonSSM.DeleteParameter", handleSSMDeleteParameter)
	r.Register("AmazonSSM.DeleteParameters", handleSSMDeleteParameters)
	r.Register("AmazonSSM.AddTagsToResource", handleSSMAddTagsToResource)
	r.Register("AmazonSSM.RemoveTagsFromResource", handleSSMRemoveTagsFromResource)
	r.Register("AmazonSSM.ListTagsForResource", handleSSMListTagsForResource)
	r.Register("AmazonSSM.GetParameterHistory", handleSSMGetParameterHistory)
	r.Register("AmazonSSM.LabelParameterVersion", handleSSMLabelParameterVersion)
	r.Register("AmazonSSM.UnlabelParameterVersion", handleSSMUnlabelParameterVersion)
}

// handleSSMAddTagsToResource merges tags onto a resource; a repeated key replaces
// its value. It checks that the resource exists only for a Parameter.
func handleSSMAddTagsToResource(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ResourceType string   `json:"ResourceType"`
		ResourceId   string   `json:"ResourceId"`
		Tags         []SSMTag `json:"Tags"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidRequest", "Invalid request body", http.StatusBadRequest)
		return
	}
	if req.ResourceType == "" || req.ResourceId == "" {
		AWSError(w, "InvalidResourceId", "ResourceType and ResourceId are required", http.StatusBadRequest)
		return
	}
	if req.ResourceType == "Parameter" {
		if !ssmParameterExists(req.ResourceId) {
			AWSErrorf(w, "InvalidResourceId", http.StatusBadRequest,
				"The Parameter %q does not exist", req.ResourceId)
			return
		}
	}
	key := ssmTagKey(req.ResourceType, req.ResourceId)
	existing, _ := ssmResourceTags.Get(key)
	merged := make([]SSMTag, 0, len(existing)+len(req.Tags))
	override := map[string]string{}
	for _, t := range req.Tags {
		override[t.Key] = t.Value
	}
	for _, t := range existing {
		if _, replaced := override[t.Key]; !replaced {
			merged = append(merged, t)
		}
	}
	merged = append(merged, req.Tags...)
	ssmResourceTags.Put(key, merged)
	sim.WriteJSON(w, http.StatusOK, map[string]any{})
}

// handleSSMRemoveTagsFromResource removes tag keys; Systems Manager ignores keys the resource lacks.
func handleSSMRemoveTagsFromResource(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ResourceType string   `json:"ResourceType"`
		ResourceId   string   `json:"ResourceId"`
		TagKeys      []string `json:"TagKeys"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidRequest", "Invalid request body", http.StatusBadRequest)
		return
	}
	if req.ResourceType == "" || req.ResourceId == "" {
		AWSError(w, "InvalidResourceId", "ResourceType and ResourceId are required", http.StatusBadRequest)
		return
	}
	key := ssmTagKey(req.ResourceType, req.ResourceId)
	existing, _ := ssmResourceTags.Get(key)
	remove := map[string]bool{}
	for _, k := range req.TagKeys {
		remove[k] = true
	}
	filtered := existing[:0]
	for _, t := range existing {
		if !remove[t.Key] {
			filtered = append(filtered, t)
		}
	}
	ssmResourceTags.Put(key, filtered)
	sim.WriteJSON(w, http.StatusOK, map[string]any{})
}

// handleSSMListTagsForResource returns a resource's tags, an empty TagList when it has none.
func handleSSMListTagsForResource(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ResourceType string `json:"ResourceType"`
		ResourceId   string `json:"ResourceId"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidRequest", "Invalid request body", http.StatusBadRequest)
		return
	}
	if req.ResourceType == "" || req.ResourceId == "" {
		AWSError(w, "InvalidResourceId", "ResourceType and ResourceId are required", http.StatusBadRequest)
		return
	}
	if req.ResourceType == "Parameter" {
		if !ssmParameterExists(req.ResourceId) {
			AWSErrorf(w, "InvalidResourceId", http.StatusBadRequest,
				"The Parameter %q does not exist", req.ResourceId)
			return
		}
	}
	tags, _ := ssmResourceTags.Get(ssmTagKey(req.ResourceType, req.ResourceId))
	if tags == nil {
		tags = []SSMTag{}
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"TagList": tags,
	})
}

func handleSSMPutParameter(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name           string   `json:"Name"`
		Type           string   `json:"Type"`
		Value          string   `json:"Value"`
		Description    string   `json:"Description"`
		Overwrite      bool     `json:"Overwrite"`
		KeyId          string   `json:"KeyId"`
		AllowedPattern string   `json:"AllowedPattern"`
		Tier           string   `json:"Tier"`
		DataType       string   `json:"DataType"`
		Policies       string   `json:"Policies"`
		Tags           []SSMTag `json:"Tags"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidRequest", "Invalid request body", http.StatusBadRequest)
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || req.Value == "" {
		AWSError(w, "ValidationException", "Name and Value are required", http.StatusBadRequest)
		return
	}
	if code, message := ssmNameRefusal(req.Name); code != "" {
		AWSError(w, code, message, http.StatusBadRequest)
		return
	}
	if code, message := ssmValueRefusal(req.Value); code != "" {
		AWSError(w, code, message, http.StatusBadRequest)
		return
	}
	switch req.Type {
	case "", "String", "StringList", "SecureString":
	default:
		AWSError(w, "UnsupportedParameterType", "The parameter type isn't supported.", http.StatusBadRequest)
		return
	}
	if req.AllowedPattern != "" {
		pattern, err := regexp.Compile(req.AllowedPattern)
		if err != nil || !pattern.MatchString(req.Value) {
			AWSError(w, "InvalidAllowedPatternException", "The request doesn't meet the regular expression requirement.", http.StatusBadRequest)
			return
		}
	}
	// The PutParameter reference: Tags cannot be used with Overwrite, which
	// changes a parameter whose tags only the tagging operations may change.
	if req.Overwrite && len(req.Tags) > 0 {
		AWSError(w, "ValidationException", "Invalid request: tags and overwrite can't be used together. "+
			"To create a parameter with tags, please remove overwrite flag. To update tags for an existing "+
			"parameter, please use AddTagsToResource or RemoveTagsFromResource.", http.StatusBadRequest)
		return
	}
	var policies []SSMParameterPolicy
	if req.Policies != "" {
		var code, message string
		if policies, code, message = ssmParsePolicies(req.Policies); code != "" {
			AWSError(w, code, message, http.StatusBadRequest)
			return
		}
	}
	param := SSMParameter{
		Policies:         policies,
		Name:             req.Name,
		Type:             req.Type,
		Value:            req.Value,
		Version:          1,
		LastModifiedDate: float64(time.Now().Unix()),
		ARN:              ssmParamArn(req.Name),
		DataType:         req.DataType,
		Description:      req.Description,
		Tier:             req.Tier,
		KeyId:            req.KeyId,
		AllowedPattern:   req.AllowedPattern,
	}
	if code, message := ssmWriteParameterVersion(&param, req.Overwrite, req.Policies != ""); code != "" {
		AWSError(w, code, message, http.StatusBadRequest)
		return
	}
	operation := "Create"
	if param.Version > 1 {
		operation = "Update"
	}
	ssmTagOnCreate("Parameter", req.Name, req.Tags)
	ssmPutParameterChangeEvent(operation, param)
	ssmSchedulePolicies(param)

	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"Version": param.Version,
		"Tier":    param.Tier,
	})
}

// ssmParameterWire projects a stored parameter onto the wire Parameter
// shape (GetParameter / GetParameters / GetParametersByPath). Tier,
// Description, KeyId, and AllowedPattern are ParameterMetadata members
// (DescribeParameters) kept in the store but absent from Parameter.
func ssmParameterWire(p SSMParameter) map[string]any {
	out := map[string]any{
		"Name":             p.Name,
		"Type":             p.Type,
		"Value":            p.Value,
		"Version":          p.Version,
		"LastModifiedDate": p.LastModifiedDate,
		"ARN":              p.ARN,
	}
	if p.DataType != "" {
		out["DataType"] = p.DataType
	}
	return out
}

func ssmParametersWire(params []SSMParameter) []map[string]any {
	out := make([]map[string]any, 0, len(params))
	for _, p := range params {
		out = append(out, ssmParameterWire(p))
	}
	return out
}

func handleSSMGetParameter(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name           string `json:"Name"`
		WithDecryption bool   `json:"WithDecryption"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidRequest", "Invalid request body", http.StatusBadRequest)
		return
	}
	param, selector, code, message := ssmSelectParameter(req.Name)
	if code == "" {
		param, code, message = ssmReadValue(param, req.WithDecryption)
	}
	if code != "" {
		AWSError(w, code, message, http.StatusBadRequest)
		return
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"Parameter": ssmSelectedWire(param, selector),
	})
}

func handleSSMGetParameters(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Names          []string `json:"Names"`
		WithDecryption bool     `json:"WithDecryption"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidRequest", "Invalid request body", http.StatusBadRequest)
		return
	}
	type selected struct {
		param    SSMParameter
		selector string
	}
	var found []selected
	invalid := []string{}
	for _, n := range req.Names {
		if p, selector, code, _ := ssmSelectParameter(n); code == "" {
			found = append(found, selected{p, selector})
		} else {
			invalid = append(invalid, n)
		}
	}
	// The GetParameters reference lists the results in alphabetical order.
	slices.SortStableFunc(found, func(a, b selected) int { return strings.Compare(a.param.Name, b.param.Name) })
	out := make([]map[string]any, 0, len(found))
	for _, f := range found {
		p, code, message := ssmReadValue(f.param, req.WithDecryption)
		if code != "" {
			AWSError(w, code, message, http.StatusBadRequest)
			return
		}
		out = append(out, ssmSelectedWire(p, f.selector))
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"Parameters":        out,
		"InvalidParameters": invalid,
	})
}

func handleSSMGetParametersByPath(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path             string               `json:"Path"`
		Recursive        bool                 `json:"Recursive"`
		WithDecryption   bool                 `json:"WithDecryption"`
		MaxResults       int                  `json:"MaxResults"`
		NextToken        string               `json:"NextToken"`
		ParameterFilters []ssmParameterFilter `json:"ParameterFilters"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidRequest", "Invalid request body", http.StatusBadRequest)
		return
	}
	if code, message := ssmPathFilterRefusal(req.ParameterFilters); code != "" {
		AWSError(w, code, message, http.StatusBadRequest)
		return
	}
	prefix := ensureLeadingSlash(req.Path)
	if !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	inPath := ssmParams.Filter(func(p SSMParameter) bool {
		paramName := ensureLeadingSlash(p.Name)
		if !strings.HasPrefix(paramName, prefix) {
			return false
		}
		return req.Recursive || !strings.Contains(paramName[len(prefix):], "/")
	})
	var all []SSMParameter
	for _, p := range inPath {
		if view, ok := ssmFilterByPath(p, req.ParameterFilters); ok {
			all = append(all, view)
		}
	}
	page, next, pageOK := awsKeyPage(w, ssmBadToken, all, func(it SSMParameter) string { return it.Name }, req.NextToken, req.MaxResults, 10)
	if !pageOK {
		return
	}
	for i := range page {
		var code, message string
		if page[i], code, message = ssmReadValue(page[i], req.WithDecryption); code != "" {
			AWSError(w, code, message, http.StatusBadRequest)
			return
		}
	}
	resp := map[string]any{"Parameters": ssmParametersWire(page)}
	if next != "" {
		resp["NextToken"] = next
	}
	sim.WriteJSON(w, http.StatusOK, resp)
}

type ssmParameterFilter struct {
	Key    string   `json:"Key"`
	Option string   `json:"Option"`
	Values []string `json:"Values"`
}

// ssmPathFilterRefusal holds GetParametersByPath to the filters its reference
// admits: Type and KeyId with Equals or BeginsWith, and Label with Equals.
func ssmPathFilterRefusal(filters []ssmParameterFilter) (string, string) {
	for _, f := range filters {
		switch f.Key {
		case "Type", "KeyId":
			if f.Option != "" && f.Option != "Equals" && f.Option != "BeginsWith" {
				return "InvalidFilterOption", ssmInvalidFilterOptionMessage
			}
		case "Label":
			if f.Option != "" && f.Option != "Equals" {
				return "InvalidFilterOption", ssmInvalidFilterOptionMessage
			}
		default:
			return "InvalidFilterKey", "The specified key isn't valid."
		}
	}
	return "", ""
}

const ssmInvalidFilterOptionMessage = "The specified filter option isn't valid. Valid options are Equals and BeginsWith. For Path filter, valid options are Recursive and OneLevel."

// ssmFilterByPath applies GetParametersByPath's filters to p. A Label filter
// selects the version that label names, so the result carries that version.
func ssmFilterByPath(p SSMParameter, filters []ssmParameterFilter) (SSMParameter, bool) {
	view, selected := p, int64(0)
	for _, f := range filters {
		if f.Key != "Label" {
			continue
		}
		rows, _ := ssmParamVersions.Get(p.Name)
		i := slices.IndexFunc(rows, func(row SSMParameterVersionRow) bool {
			return slices.ContainsFunc(f.Values, func(label string) bool { return slices.Contains(row.Labels, label) })
		})
		if i < 0 {
			return p, false
		}
		if selected != 0 && rows[i].Version != selected {
			return p, false
		}
		selected, view = rows[i].Version, rows[i].parameter(p)
	}
	for _, f := range filters {
		var field string
		switch f.Key {
		case "Type":
			field = view.Type
		case "KeyId":
			field = view.KeyId
		default:
			continue
		}
		if !slices.ContainsFunc(f.Values, func(v string) bool {
			if f.Option == "BeginsWith" {
				return strings.HasPrefix(field, v)
			}
			return field == v
		}) {
			return p, false
		}
	}
	return view, true
}

func handleSSMDescribeParameters(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Filters          []ssmParameterFilter `json:"Filters"`
		ParameterFilters []ssmParameterFilter `json:"ParameterFilters"`
		NextToken        string               `json:"NextToken"`
		MaxResults       int                  `json:"MaxResults"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidParameterException", "Invalid request body", http.StatusBadRequest)
		return
	}
	if code, message := ssmDescribeFilterRefusal(req.ParameterFilters); code != "" {
		AWSError(w, code, message, http.StatusBadRequest)
		return
	}
	for _, f := range req.Filters {
		if f.Key != "Name" && f.Key != "Type" && f.Key != "KeyId" {
			AWSError(w, "InvalidFilterKey", "The specified key isn't valid.", http.StatusBadRequest)
			return
		}
	}
	all := ssmParams.Filter(func(p SSMParameter) bool {
		for _, f := range req.Filters {
			if !slices.Contains(f.Values, ssmFilterField(p, f.Key)) {
				return false
			}
		}
		for _, f := range req.ParameterFilters {
			if !ssmDescribeFilterMatches(p, f) {
				return false
			}
		}
		return true
	})
	page, next, pageOK := awsKeyPage(w, ssmBadToken, all, func(it SSMParameter) string { return it.Name }, req.NextToken, req.MaxResults, 50)
	if !pageOK {
		return
	}
	out := make([]map[string]any, 0, len(page))
	for _, p := range page {
		entry := map[string]any{
			"Name":             p.Name,
			"ARN":              p.ARN,
			"Type":             p.Type,
			"Version":          p.Version,
			"LastModifiedDate": p.LastModifiedDate,
			"Tier":             p.Tier,
			"DataType":         p.DataType,
			"Policies":         ssmPoliciesWire(p.Policies),
		}
		for field, value := range map[string]string{"Description": p.Description, "KeyId": p.KeyId, "AllowedPattern": p.AllowedPattern} {
			if value != "" {
				entry[field] = value
			}
		}
		out = append(out, entry)
	}
	resp := map[string]any{"Parameters": out}
	if next != "" {
		resp["NextToken"] = next
	}
	sim.WriteJSON(w, http.StatusOK, resp)
}

func ssmFilterField(p SSMParameter, key string) string {
	switch key {
	case "Name":
		return p.Name
	case "Type":
		return p.Type
	case "KeyId":
		return p.KeyId
	case "Tier":
		return p.Tier
	case "DataType":
		return p.DataType
	}
	return ""
}

// ssmDescribeFilterRefusal holds DescribeParameters to the filters its
// reference admits: every key but Label, Equals and BeginsWith, Contains for
// Name too, and Recursive or OneLevel for Path.
func ssmDescribeFilterRefusal(filters []ssmParameterFilter) (string, string) {
	for _, f := range filters {
		options := []string{"", "Equals", "BeginsWith"}
		switch {
		case f.Key == "Name":
			options = append(options, "Contains")
		case f.Key == "Path":
			options = []string{"", "Recursive", "OneLevel"}
		case f.Key == "Type", f.Key == "KeyId", f.Key == "Tier", f.Key == "DataType":
		case strings.HasPrefix(f.Key, "tag:") && len(f.Key) > len("tag:"):
		default:
			return "InvalidFilterKey", "The specified key isn't valid."
		}
		if !slices.Contains(options, f.Option) {
			return "InvalidFilterOption", ssmInvalidFilterOptionMessage
		}
	}
	return "", ""
}

func ssmDescribeFilterMatches(p SSMParameter, f ssmParameterFilter) bool {
	if f.Key == "Path" {
		name := ensureLeadingSlash(p.Name)
		return slices.ContainsFunc(f.Values, func(path string) bool {
			prefix := strings.TrimSuffix(ensureLeadingSlash(path), "/") + "/"
			if !strings.HasPrefix(name, prefix) {
				return false
			}
			return f.Option == "Recursive" || !strings.Contains(name[len(prefix):], "/")
		})
	}
	var fields []string
	if tagKey, isTag := strings.CutPrefix(f.Key, "tag:"); isTag {
		tags, _ := ssmResourceTags.Get(ssmTagKey("Parameter", p.Name))
		for _, tag := range tags {
			if tag.Key == tagKey {
				fields = append(fields, tag.Value)
			}
		}
	} else {
		fields = []string{ssmFilterField(p, f.Key)}
	}
	return slices.ContainsFunc(fields, func(field string) bool {
		return slices.ContainsFunc(f.Values, func(v string) bool {
			switch f.Option {
			case "BeginsWith":
				return strings.HasPrefix(field, v)
			case "Contains":
				return strings.Contains(field, v)
			}
			return field == v
		})
	})
}

func handleSSMDeleteParameter(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"Name"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidRequest", "Invalid request body", http.StatusBadRequest)
		return
	}
	param, ok := ssmParams.Get(req.Name)
	if !ok {
		AWSErrorf(w, "ParameterNotFound", http.StatusBadRequest,
			"Parameter %s not found.", req.Name)
		return
	}
	ssmRemoveParameter(req.Name)
	ssmPutParameterChangeEvent("Delete", param)
	w.WriteHeader(http.StatusOK)
}

func handleSSMDeleteParameters(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Names []string `json:"Names"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidRequest", "Invalid request body", http.StatusBadRequest)
		return
	}
	var deleted, invalid []string
	for _, n := range req.Names {
		if param, ok := ssmParams.Get(n); ok {
			ssmRemoveParameter(n)
			ssmPutParameterChangeEvent("Delete", param)
			deleted = append(deleted, n)
		} else {
			invalid = append(invalid, n)
		}
	}
	if deleted == nil {
		deleted = []string{}
	}
	if invalid == nil {
		invalid = []string{}
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"DeletedParameters": deleted,
		"InvalidParameters": invalid,
	})
}
