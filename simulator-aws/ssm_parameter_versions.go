package main

import (
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/listq"
	"github.com/e6qu/sockerless-cloud/sim/secretver"
)

// Parameter Store keeps the versions PutParameter writes and the labels that
// name them (ssm-parameter-versions.md.gz, ssm-parameter-labels.md.gz).
// GetParameter, GetParameters and GetParameterHistory read a version by a
// name:version or name:label selector.

// SSMParameterVersionRow is one version of a parameter and the labels on it,
// oldest first in the parameter's row of ssmParamVersions.
type SSMParameterVersionRow struct {
	Name             string   `json:"Name"`
	Type             string   `json:"Type"`
	Value            string   `json:"Value"`
	Version          int64    `json:"Version"`
	LastModifiedDate float64  `json:"LastModifiedDate"`
	Description      string   `json:"Description,omitempty"`
	KeyId            string   `json:"KeyId,omitempty"`
	AllowedPattern   string   `json:"AllowedPattern,omitempty"`
	Tier             string   `json:"Tier,omitempty"`
	DataType         string   `json:"DataType,omitempty"`
	Labels           []string `json:"Labels,omitempty"`

	Policies []SSMParameterPolicy `json:"Policies,omitempty"`
}

func (v *SSMParameterVersionRow) VersionID() string           { return strconv.FormatInt(v.Version, 10) }
func (v *SSMParameterVersionRow) VersionLabels() []string     { return v.Labels }
func (v *SSMParameterVersionRow) SetVersionLabels(l []string) { v.Labels = l }
func (v *SSMParameterVersionRow) VersionCreated() time.Time {
	return time.Unix(0, int64(v.LastModifiedDate*float64(time.Second)))
}

// parameter is the parameter as this version left it.
func (v SSMParameterVersionRow) parameter(latest SSMParameter) SSMParameter {
	return SSMParameter{
		Name: latest.Name, Type: v.Type, Value: v.Value, Version: v.Version,
		LastModifiedDate: v.LastModifiedDate, ARN: latest.ARN, DataType: v.DataType,
		Description: v.Description, Tier: v.Tier, KeyId: v.KeyId, AllowedPattern: v.AllowedPattern,
		Policies: v.Policies,
	}
}

const (
	ssmMaxParameterVersions = 100
	ssmMaxVersionLabels     = 10
)

var ssmParamVersions sim.Store[[]SSMParameterVersionRow]

// ssmWriteParameterVersion stores p as the parameter's next version, numbering
// it and dropping the oldest of 100 versions, or returns the refusal: a
// parameter that exists without overwrite, a value or policy its tier does
// not hold, or an oldest version a label holds. Without policiesSet, p keeps
// the policies of the version it replaces.
func ssmWriteParameterVersion(p *SSMParameter, overwrite, policiesSet bool) (code, message string) {
	ssmParamVersions.Upsert(p.Name, func(rows *[]SSMParameterVersionRow) {
		existing, exists := ssmParams.Get(p.Name)
		if exists && !overwrite {
			code, message = "ParameterAlreadyExists",
				"The parameter already exists. To overwrite this value, set the overwrite option in the request to true."
			return
		}
		if code, message = ssmCarryForward(p, existing, exists); code != "" {
			return
		}
		if exists && !policiesSet {
			p.Policies = ssmRearmPolicies(existing.Policies)
		}
		if code, message = ssmSettleTier(p, existing, exists); code != "" {
			return
		}
		if code, message = ssmSealSecureString(p); code != "" {
			return
		}
		if len(*rows) >= ssmMaxParameterVersions && len((*rows)[0].Labels) > 0 {
			code, message = "ParameterMaxVersionLimitExceeded", fmt.Sprintf("You attempted to create a new version of %s by "+
				"calling the PutParameter API with the overwrite flag. Version %d, the oldest version, can't be deleted "+
				"because it has a label associated with it. Move the label to another version of the parameter, and try again.",
				p.Name, (*rows)[0].Version)
			return
		}
		*rows = append(*rows, SSMParameterVersionRow{
			Name: p.Name, Type: p.Type, Value: p.Value, Version: p.Version, LastModifiedDate: p.LastModifiedDate,
			Description: p.Description, KeyId: p.KeyId, AllowedPattern: p.AllowedPattern, Tier: p.Tier, DataType: p.DataType,
			Policies: p.Policies,
		})
		*rows = secretver.Prune(*rows, ssmMaxParameterVersions, 0, time.Now())
		ssmParams.Put(p.Name, *p)
	})
	return code, message
}

// ssmCarryForward numbers p after the version it replaces and fills what the
// request left out: an update keeps the parameter's type, data type and
// key, and refuses a change of type; a create must name its type, and a
// SecureString without a key takes the account's default key alias/aws/ssm.
func ssmCarryForward(p *SSMParameter, existing SSMParameter, exists bool) (code, message string) {
	if exists {
		p.Version = existing.Version + 1
		if p.Type == "" {
			p.Type = existing.Type
		}
		if p.Type != existing.Type {
			return "HierarchyTypeMismatchException", "Parameter Store doesn't support changing a parameter type in a hierarchy. " +
				"For example, you can't change a parameter from a String type to a SecureString type. You must create a new, unique parameter."
		}
		if p.DataType == "" {
			p.DataType = existing.DataType
		}
		if p.KeyId == "" {
			p.KeyId = existing.KeyId
		}
		return "", ""
	}
	if p.Type == "" {
		return "ValidationException", "A parameter type is required when you create a parameter."
	}
	if p.DataType == "" {
		p.DataType = "text"
	}
	if p.Type == "SecureString" && p.KeyId == "" {
		p.KeyId = "alias/aws/ssm"
	}
	return "", ""
}

// ssmSelectParameter resolves a parameter name, with an optional :version or
// :label selector, to the version it names and the selector to report.
// Parameter names cannot hold a colon, so the last colon after an ARN's
// parameter/ starts the selector.
func ssmSelectParameter(name string) (p SSMParameter, selector, code, message string) {
	base, sel := name, ""
	from := 0
	if strings.HasPrefix(name, "arn:") {
		if at := strings.Index(name, ":parameter/"); at >= 0 {
			from = at + len(":parameter/")
		}
	}
	i := strings.LastIndex(name[from:], ":")
	hasSelector := i >= 0
	if hasSelector {
		base, sel = name[:from+i], name[from+i+1:]
	}
	base = ssmResolveName(base)
	latest, ok := ssmParams.Get(base)
	if !ok {
		return p, "", "ParameterNotFound", fmt.Sprintf("Parameter %s not found.", name)
	}
	if !hasSelector {
		return latest, "", "", ""
	}
	rows, _ := ssmParamVersions.Get(base)
	if version, err := strconv.ParseInt(sel, 10, 64); err == nil {
		i := slices.IndexFunc(rows, func(row SSMParameterVersionRow) bool { return row.Version == version })
		if i < 0 {
			return p, "", "ParameterVersionNotFound", fmt.Sprintf("Systems Manager could not find version %d of %s. "+
				"Verify the version and try again.", version, base)
		}
		return rows[i].parameter(latest), ":" + sel, "", ""
	}
	if i = secretver.Holder(rows, sel); i < 0 {
		return p, "", "ParameterNotFound", fmt.Sprintf("Parameter %s not found.", name)
	}
	return rows[i].parameter(latest), ":" + sel, "", ""
}

func ssmSelectedWire(p SSMParameter, selector string) map[string]any {
	out := ssmParameterWire(p)
	if selector != "" {
		out["Selector"] = selector
	}
	return out
}

func handleSSMGetParameterHistory(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name           string `json:"Name"`
		MaxResults     int    `json:"MaxResults"`
		NextToken      string `json:"NextToken"`
		WithDecryption bool   `json:"WithDecryption"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidRequest", "Invalid request body", http.StatusBadRequest)
		return
	}
	if req.Name == "" {
		AWSError(w, "ValidationException", "Name is required", http.StatusBadRequest)
		return
	}
	name := ssmResolveName(req.Name)
	latest, ok := ssmParams.Get(name)
	if !ok {
		AWSErrorf(w, "ParameterNotFound", http.StatusBadRequest, "Parameter %s not found.", req.Name)
		return
	}
	rows, _ := ssmParamVersions.Get(name)
	page, next, pageOK := awsKeyPage(w, ssmBadToken, rows, func(it SSMParameterVersionRow) string { return listq.IntKey(it.Version) }, req.NextToken, req.MaxResults, 50)
	if !pageOK {
		return
	}
	out := make([]map[string]any, 0, len(page))
	for _, row := range page {
		read, code, message := ssmReadValue(row.parameter(latest), req.WithDecryption)
		if code != "" {
			AWSError(w, code, message, http.StatusBadRequest)
			return
		}
		entry := map[string]any{
			"Name":             row.Name,
			"Type":             row.Type,
			"Value":            read.Value,
			"Version":          row.Version,
			"LastModifiedDate": row.LastModifiedDate,
			"Labels":           append([]string{}, row.Labels...),
			"Policies":         ssmPoliciesWire(row.Policies),
		}
		for field, value := range map[string]string{
			"Description": row.Description, "KeyId": row.KeyId, "AllowedPattern": row.AllowedPattern,
			"Tier": row.Tier, "DataType": row.DataType,
		} {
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

var ssmLabelPattern = regexp.MustCompile(`^[a-zA-Z0-9._-]{1,100}$`)

// ssmValidLabel holds a label to the LabelParameterVersion reference: at most
// 100 letters, numbers, periods, hyphens or underscores, not beginning with a
// number, "aws" or "ssm" in any case.
func ssmValidLabel(label string) bool {
	if !ssmLabelPattern.MatchString(label) || (label[0] >= '0' && label[0] <= '9') {
		return false
	}
	lower := strings.ToLower(label)
	return !strings.HasPrefix(lower, "aws") && !strings.HasPrefix(lower, "ssm")
}

func ssmVersionNotFound(w http.ResponseWriter, name string, version int64) {
	AWSErrorf(w, "ParameterVersionNotFound", http.StatusBadRequest,
		"Systems Manager could not find version %d of %s. Verify the version and try again.", version, name)
}

func handleSSMLabelParameterVersion(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name             string   `json:"Name"`
		ParameterVersion *int64   `json:"ParameterVersion"`
		Labels           []string `json:"Labels"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidRequest", "Invalid request body", http.StatusBadRequest)
		return
	}
	if req.Name == "" {
		AWSError(w, "ValidationException", "Name is required", http.StatusBadRequest)
		return
	}
	invalid, valid := []string{}, []string{}
	for _, label := range req.Labels {
		if ssmValidLabel(label) {
			valid = append(valid, label)
		} else {
			invalid = append(invalid, label)
		}
	}
	var version int64
	found, overLimit := false, false
	exists := ssmParamVersions.Update(req.Name, func(rows *[]SSMParameterVersionRow) {
		if len(*rows) == 0 {
			return
		}
		version = (*rows)[len(*rows)-1].Version
		if req.ParameterVersion != nil {
			version = *req.ParameterVersion
		}
		id := strconv.FormatInt(version, 10)
		i := secretver.Find(*rows, id)
		if i < 0 {
			return
		}
		found = true
		labels := slices.Clone((*rows)[i].Labels)
		for _, label := range valid {
			if !slices.Contains(labels, label) {
				labels = append(labels, label)
			}
		}
		if len(labels) > ssmMaxVersionLabels {
			overLimit = true
			return
		}
		for _, label := range valid {
			secretver.Attach(*rows, label, id)
		}
	})
	switch {
	case !exists:
		AWSErrorf(w, "ParameterNotFound", http.StatusBadRequest, "Parameter %s not found.", req.Name)
	case !found:
		ssmVersionNotFound(w, req.Name, version)
	case overLimit:
		AWSError(w, "ParameterVersionLabelLimitExceeded", "A parameter version can have a maximum of ten labels.", http.StatusBadRequest)
	default:
		if param, ok := ssmParams.Get(req.Name); ok && len(valid) > 0 {
			ssmPutParameterChangeEvent("LabelParameterVersion", param)
		}
		sim.WriteJSON(w, http.StatusOK, map[string]any{"InvalidLabels": invalid, "ParameterVersion": version})
	}
}

func handleSSMUnlabelParameterVersion(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name             string   `json:"Name"`
		ParameterVersion *int64   `json:"ParameterVersion"`
		Labels           []string `json:"Labels"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidRequest", "Invalid request body", http.StatusBadRequest)
		return
	}
	if req.Name == "" || req.ParameterVersion == nil {
		AWSError(w, "ValidationException", "Name and ParameterVersion are required", http.StatusBadRequest)
		return
	}
	id := strconv.FormatInt(*req.ParameterVersion, 10)
	removed, invalid := []string{}, []string{}
	found := false
	exists := ssmParamVersions.Update(req.Name, func(rows *[]SSMParameterVersionRow) {
		if found = secretver.Find(*rows, id) >= 0; !found {
			return
		}
		for _, label := range req.Labels {
			if secretver.Detach(*rows, label, id) {
				removed = append(removed, label)
			} else {
				invalid = append(invalid, label)
			}
		}
	})
	switch {
	case !exists:
		AWSErrorf(w, "ParameterNotFound", http.StatusBadRequest, "Parameter %s not found.", req.Name)
	case !found:
		ssmVersionNotFound(w, req.Name, *req.ParameterVersion)
	default:
		sim.WriteJSON(w, http.StatusOK, map[string]any{"RemovedLabels": removed, "InvalidLabels": invalid})
	}
}
