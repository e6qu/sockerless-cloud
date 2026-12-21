package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	sim "github.com/e6qu/sockerless-cloud/sim"
)

const xraySource = "xray.amazonaws.com"

// gr-quotas-xray sets these.
const (
	xrayMaxCustomRules       = 25
	xrayMaxGroups            = 25
	xrayMaxTags              = 50
	xrayMaxIndexedAnnotation = 50
	xrayMaxSegmentDocument   = 64 * 1024
	xraySegmentsPerSecond    = 2600
	xrayRetention            = 30 * 24 * time.Hour
)

type xraySamplingRateBoost struct {
	MaxRate               float64
	CooldownWindowMinutes int32
}

type xraySamplingRule struct {
	RuleName          string
	RuleARN           string
	ResourceARN       string
	Priority          int32
	FixedRate         float64
	ReservoirSize     int32
	ServiceName       string
	ServiceType       string
	Host              string
	HTTPMethod        string
	URLPath           string
	Version           int32
	Attributes        map[string]string
	SamplingRateBoost *xraySamplingRateBoost `json:",omitempty"`
}

type xrayRuleRecord struct {
	Rule       xraySamplingRule
	CreatedAt  time.Time
	ModifiedAt time.Time
}

type xrayInsightsConfiguration struct {
	InsightsEnabled      bool
	NotificationsEnabled bool
}

type xrayGroup struct {
	GroupName             string
	GroupARN              string
	FilterExpression      string
	InsightsConfiguration xrayInsightsConfiguration
}

var (
	xraySamplingRules sim.Store[xrayRuleRecord]
	xrayGroups        sim.Store[xrayGroup]
	xrayTags          sim.Store[map[string]string]
	xrayTraces        sim.Store[xrayTrace]
)

func registerXRay(srv *sim.Server) {
	xraySamplingRules = sim.MakeStore[xrayRuleRecord](srv.DB(), "xray_sampling_rules")
	xrayGroups = sim.MakeStore[xrayGroup](srv.DB(), "xray_groups")
	xrayTags = sim.MakeStore[map[string]string](srv.DB(), "xray_tags")
	xrayTraces = sim.MakeStore[xrayTrace](srv.DB(), "xray_traces")
	xraySeedDefaults()

	srv.HandleFunc("POST /CreateSamplingRule", cloudTrailRecordedREST("CreateSamplingRule", xraySource, nil, handleXRayCreateSamplingRule))
	srv.HandleFunc("POST /GetSamplingRules", cloudTrailRecordedREST("GetSamplingRules", xraySource, nil, handleXRayGetSamplingRules))
	srv.HandleFunc("POST /UpdateSamplingRule", cloudTrailRecordedREST("UpdateSamplingRule", xraySource, nil, handleXRayUpdateSamplingRule))
	srv.HandleFunc("POST /DeleteSamplingRule", cloudTrailRecordedREST("DeleteSamplingRule", xraySource, nil, handleXRayDeleteSamplingRule))
	srv.HandleFunc("POST /CreateGroup", cloudTrailRecordedREST("CreateGroup", xraySource, nil, handleXRayCreateGroup))
	srv.HandleFunc("POST /GetGroup", cloudTrailRecordedREST("GetGroup", xraySource, nil, handleXRayGetGroup))
	srv.HandleFunc("POST /Groups", cloudTrailRecordedREST("GetGroups", xraySource, nil, handleXRayGetGroups))
	srv.HandleFunc("POST /UpdateGroup", cloudTrailRecordedREST("UpdateGroup", xraySource, nil, handleXRayUpdateGroup))
	srv.HandleFunc("POST /DeleteGroup", cloudTrailRecordedREST("DeleteGroup", xraySource, nil, handleXRayDeleteGroup))
	srv.HandleFunc("POST /TraceSegments", cloudTrailRecordedREST("PutTraceSegments", xraySource, nil, handleXRayPutTraceSegments))
	srv.HandleFunc("POST /Traces", cloudTrailRecordedREST("BatchGetTraces", xraySource, nil, handleXRayBatchGetTraces))
	srv.HandleFunc("POST /TraceSummaries", cloudTrailRecordedREST("GetTraceSummaries", xraySource, nil, handleXRayGetTraceSummaries))
	srv.HandleFunc("POST /TagResource", cloudTrailRecordedREST("TagResource", xraySource, nil, handleXRayTagResource))
	srv.HandleFunc("POST /UntagResource", cloudTrailRecordedREST("UntagResource", xraySource, nil, handleXRayUntagResource))
	srv.HandleFunc("POST /ListTagsForResource", cloudTrailRecordedREST("ListTagsForResource", xraySource, nil, handleXRayListTagsForResource))
}

// Every account starts with the Default sampling rule, which
// xray-console-sampling describes as recording the first request each second
// and five percent of the rest, and the Default group, which
// xray-console-groups says cannot be deleted.
func xraySeedDefaults() {
	xraySamplingRules.Upsert("Default", func(r *xrayRuleRecord) {
		if r.Rule.RuleName != "" {
			return
		}
		*r = xrayRuleRecord{
			Rule: xraySamplingRule{
				RuleName: "Default", RuleARN: xrayRuleARN("Default"), ResourceARN: "*", Priority: 10000,
				FixedRate: 0.05, ReservoirSize: 1, ServiceName: "*", ServiceType: "*", Host: "*",
				HTTPMethod: "*", URLPath: "*", Version: 1, Attributes: map[string]string{},
			},
			CreatedAt:  time.Unix(0, 0),
			ModifiedAt: time.Now(),
		}
	})
	xrayGroups.Upsert("Default", func(g *xrayGroup) {
		if g.GroupName == "" {
			*g = xrayGroup{GroupName: "Default", GroupARN: xrayGroupARN("Default")}
		}
	})
}

func xrayRuleARN(name string) string { return awsRegionalARN("xray", "sampling-rule/"+name) }

// The service authorization reference gives a group's ARN as
// group/${GroupName}/${Id}.
func xrayGroupARN(name string) string {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567"
	raw := sim.RandomHex(52)
	id := make([]byte, 0, 52)
	for i := 0; i < len(raw); i += 2 {
		v, _ := strconv.ParseUint(raw[i:i+2], 16, 8)
		id = append(id, alphabet[v%32], alphabet[(v/32)%32])
	}
	return awsRegionalARN("xray", "group/"+name+"/"+string(id))
}

func xrayError(w http.ResponseWriter, status int, code, msg string) {
	awsWriteJSONErrorBody(w, awsRestJSON1, status, code, awsErrorBody("xray", code, msg))
}

func xrayInvalid(w http.ResponseWriter, format string, args ...any) {
	xrayError(w, http.StatusBadRequest, "InvalidRequestException", fmt.Sprintf(format, args...))
}

func xrayWriteJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func xrayReadJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := sim.ReadJSON(r, v); err != nil {
		xrayInvalid(w, "Unable to parse request body: %v", err)
		return false
	}
	return true
}

func xrayEpoch(t time.Time) float64 { return float64(t.UnixNano()) / 1e9 }

func xrayFromEpoch(s float64) time.Time {
	return time.Unix(0, int64(s*1e9))
}

type xrayTag struct{ Key, Value string }

func xrayCheckTags(w http.ResponseWriter, arn string, tags map[string]string) bool {
	if len(tags) > xrayMaxTags {
		awsWriteJSONErrorBody(w, awsRestJSON1, http.StatusBadRequest, "TooManyTagsException", map[string]any{
			"Message": fmt.Sprintf("A resource can have at most %d tags.", xrayMaxTags), "ResourceName": arn,
		})
		return false
	}
	for k, v := range tags {
		if len(k) < 1 || len(k) > 128 || len(v) > 256 {
			xrayInvalid(w, "Tag keys are 1 to 128 characters and tag values at most 256.")
			return false
		}
	}
	return true
}

func xrayTagMap(tags []xrayTag) map[string]string {
	out := map[string]string{}
	for _, t := range tags {
		out[t.Key] = t.Value
	}
	return out
}

func xrayRuleRecordJSON(rec xrayRuleRecord) map[string]any {
	return map[string]any{
		"SamplingRule": rec.Rule,
		"CreatedAt":    xrayEpoch(rec.CreatedAt),
		"ModifiedAt":   xrayEpoch(rec.ModifiedAt),
	}
}

func xrayCheckRule(w http.ResponseWriter, rule xraySamplingRule, isDefault bool) bool {
	switch {
	case !isDefault && (rule.Priority < 1 || rule.Priority > 9999):
		xrayInvalid(w, "Priority must be between 1 and 9999.")
	case rule.FixedRate < 0 || rule.FixedRate > 1:
		xrayInvalid(w, "FixedRate must be between 0 and 1.")
	case rule.ReservoirSize < 0:
		xrayInvalid(w, "ReservoirSize must not be negative.")
	case rule.Version < 1:
		xrayInvalid(w, "Version must be at least 1.")
	case len(rule.ServiceName) > 64 || len(rule.ServiceType) > 64 || len(rule.Host) > 64:
		xrayInvalid(w, "ServiceName, ServiceType and Host are at most 64 characters.")
	case len(rule.HTTPMethod) > 10:
		xrayInvalid(w, "HTTPMethod is at most 10 characters.")
	case len(rule.URLPath) > 128:
		xrayInvalid(w, "URLPath is at most 128 characters.")
	case len(rule.ResourceARN) > 500:
		xrayInvalid(w, "ResourceARN is at most 500 characters.")
	case rule.SamplingRateBoost != nil && (rule.SamplingRateBoost.MaxRate < 0 || rule.SamplingRateBoost.MaxRate > 1 || rule.SamplingRateBoost.CooldownWindowMinutes < 0):
		xrayInvalid(w, "SamplingRateBoost MaxRate must be between 0 and 1 and CooldownWindowMinutes must not be negative.")
	default:
		return true
	}
	return false
}

func handleXRayCreateSamplingRule(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SamplingRule *xraySamplingRule
		Tags         []xrayTag
	}
	if !xrayReadJSON(w, r, &req) {
		return
	}
	if req.SamplingRule == nil {
		xrayInvalid(w, "SamplingRule is required.")
		return
	}
	rule := *req.SamplingRule
	if len(rule.RuleName) < 1 || len(rule.RuleName) > 32 {
		xrayInvalid(w, "RuleName must be 1 to 32 characters.")
		return
	}
	if !xrayCheckRule(w, rule, false) {
		return
	}
	tags := xrayTagMap(req.Tags)
	rule.RuleARN = xrayRuleARN(rule.RuleName)
	if !xrayCheckTags(w, rule.RuleARN, tags) {
		return
	}
	if rule.Attributes == nil {
		rule.Attributes = map[string]string{}
	}
	if _, exists := xraySamplingRules.Get(rule.RuleName); exists {
		xrayInvalid(w, "Sampling rule already exists: %s", rule.RuleName)
		return
	}
	if xraySamplingRules.Len()-1 >= xrayMaxCustomRules {
		xrayError(w, http.StatusBadRequest, "RuleLimitExceededException", fmt.Sprintf("The account already has %d custom sampling rules.", xrayMaxCustomRules))
		return
	}
	now := time.Now()
	rec := xrayRuleRecord{Rule: rule, CreatedAt: now, ModifiedAt: now}
	xraySamplingRules.Put(rule.RuleName, rec)
	if len(tags) > 0 {
		xrayTags.Put(rule.RuleARN, tags)
	}
	xrayWriteJSON(w, map[string]any{"SamplingRuleRecord": xrayRuleRecordJSON(rec)})
}

// xraySortedRules orders rules as GetSamplingRules lists them.
func xraySortedRules(rules []xrayRuleRecord) []xrayRuleRecord {
	slices.SortFunc(rules, func(a, b xrayRuleRecord) int {
		if c := a.CreatedAt.Compare(b.CreatedAt); c != 0 {
			return c
		}
		return strings.Compare(a.Rule.RuleName, b.Rule.RuleName)
	})
	return rules
}

func handleXRayGetSamplingRules(w http.ResponseWriter, r *http.Request) {
	var req struct{ NextToken *string }
	if !xrayReadJSON(w, r, &req) {
		return
	}
	records := []map[string]any{}
	for _, rec := range xraySortedRules(xraySamplingRules.List()) {
		records = append(records, xrayRuleRecordJSON(rec))
	}
	page, next, ok := xrayPage(w, records, req.NextToken, 100)
	if !ok {
		return
	}
	out := map[string]any{"SamplingRuleRecords": page}
	if next != "" {
		out["NextToken"] = next
	}
	xrayWriteJSON(w, out)
}

// xrayPage pages items by an opaque offset token.
func xrayPage[T any](w http.ResponseWriter, items []T, token *string, size int) ([]T, string, bool) {
	start := 0
	if token != nil && *token != "" {
		raw, err := base64.RawURLEncoding.DecodeString(*token)
		n, aerr := strconv.Atoi(string(raw))
		if err != nil || aerr != nil || n < 0 || n > len(items) {
			xrayInvalid(w, "The NextToken is not valid.")
			return nil, "", false
		}
		start = n
	}
	end := min(start+size, len(items))
	next := ""
	if end < len(items) {
		next = base64.RawURLEncoding.EncodeToString([]byte(strconv.Itoa(end)))
	}
	return items[start:end], next, true
}

// xrayRuleNamed resolves a rule by RuleName or RuleARN.
func xrayRuleNamed(w http.ResponseWriter, name, arn string) (string, bool) {
	switch {
	case name == "" && arn == "":
		xrayInvalid(w, "RuleName or RuleARN is required.")
		return "", false
	case name == "":
		if parsed, ok := parseAWSARN(arn); ok {
			name, _ = strings.CutPrefix(parsed.Resource, "sampling-rule/")
		}
	}
	if rec, ok := xraySamplingRules.Get(name); ok && (arn == "" || rec.Rule.RuleARN == arn) {
		return name, true
	}
	xrayInvalid(w, "Sampling rule does not exist")
	return "", false
}

func handleXRayUpdateSamplingRule(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SamplingRuleUpdate *struct {
			RuleName          string
			RuleARN           string
			ResourceARN       *string
			Priority          *int32
			FixedRate         *float64
			ReservoirSize     *int32
			Host              *string
			ServiceName       *string
			ServiceType       *string
			HTTPMethod        *string
			URLPath           *string
			Attributes        map[string]string
			SamplingRateBoost *xraySamplingRateBoost
		}
	}
	if !xrayReadJSON(w, r, &req) {
		return
	}
	u := req.SamplingRuleUpdate
	if u == nil {
		xrayInvalid(w, "SamplingRuleUpdate is required.")
		return
	}
	name, ok := xrayRuleNamed(w, u.RuleName, u.RuleARN)
	if !ok {
		return
	}
	rec, _ := xraySamplingRules.Get(name)
	rule := rec.Rule
	isDefault := name == "Default"
	if isDefault && (u.ResourceARN != nil || u.Priority != nil || u.Host != nil || u.ServiceName != nil ||
		u.ServiceType != nil || u.HTTPMethod != nil || u.URLPath != nil || u.Attributes != nil) {
		xrayInvalid(w, "The Default rule's reservoir and rate are the only settings that can change.")
		return
	}
	set := func(dst *string, v *string) {
		if v != nil {
			*dst = *v
		}
	}
	set(&rule.ResourceARN, u.ResourceARN)
	set(&rule.Host, u.Host)
	set(&rule.ServiceName, u.ServiceName)
	set(&rule.ServiceType, u.ServiceType)
	set(&rule.HTTPMethod, u.HTTPMethod)
	set(&rule.URLPath, u.URLPath)
	if u.Priority != nil {
		rule.Priority = *u.Priority
	}
	if u.FixedRate != nil {
		rule.FixedRate = *u.FixedRate
	}
	if u.ReservoirSize != nil {
		rule.ReservoirSize = *u.ReservoirSize
	}
	if u.Attributes != nil {
		rule.Attributes = u.Attributes
	}
	if u.SamplingRateBoost != nil {
		rule.SamplingRateBoost = u.SamplingRateBoost
	}
	if !xrayCheckRule(w, rule, isDefault) {
		return
	}
	rec.Rule, rec.ModifiedAt = rule, time.Now()
	xraySamplingRules.Put(name, rec)
	xrayWriteJSON(w, map[string]any{"SamplingRuleRecord": xrayRuleRecordJSON(rec)})
}

func handleXRayDeleteSamplingRule(w http.ResponseWriter, r *http.Request) {
	var req struct{ RuleName, RuleARN string }
	if !xrayReadJSON(w, r, &req) {
		return
	}
	name, ok := xrayRuleNamed(w, req.RuleName, req.RuleARN)
	if !ok {
		return
	}
	if name == "Default" {
		xrayInvalid(w, "The Default rule cannot be deleted.")
		return
	}
	rec, _ := xraySamplingRules.Get(name)
	xraySamplingRules.Delete(name)
	xrayTags.Delete(rec.Rule.RuleARN)
	xrayWriteJSON(w, map[string]any{"SamplingRuleRecord": xrayRuleRecordJSON(rec)})
}

var xrayGroupNamePattern = regexp.MustCompile(`^[A-Za-z0-9-]{1,32}$`)

func xrayGroupJSON(g xrayGroup) map[string]any {
	return map[string]any{
		"GroupName":             g.GroupName,
		"GroupARN":              g.GroupARN,
		"FilterExpression":      g.FilterExpression,
		"InsightsConfiguration": g.InsightsConfiguration,
	}
}

func xrayCheckFilter(w http.ResponseWriter, expr string) bool {
	if err := xrayValidFilterExpression(expr); err != nil {
		xrayInvalid(w, "Invalid filter expression: %v", err)
		return false
	}
	return true
}

type xrayInsightsInput struct {
	InsightsEnabled      *bool
	NotificationsEnabled *bool
}

func (in *xrayInsightsInput) apply(c *xrayInsightsConfiguration) {
	if in == nil {
		return
	}
	if in.InsightsEnabled != nil {
		c.InsightsEnabled = *in.InsightsEnabled
	}
	if in.NotificationsEnabled != nil {
		c.NotificationsEnabled = *in.NotificationsEnabled
	}
}

func handleXRayCreateGroup(w http.ResponseWriter, r *http.Request) {
	var req struct {
		GroupName             string
		FilterExpression      string
		InsightsConfiguration *xrayInsightsInput
		Tags                  []xrayTag
	}
	if !xrayReadJSON(w, r, &req) {
		return
	}
	if !xrayGroupNamePattern.MatchString(req.GroupName) {
		xrayInvalid(w, "A group name is 1 to 32 alphanumeric characters and dashes.")
		return
	}
	if !xrayCheckFilter(w, req.FilterExpression) {
		return
	}
	if _, exists := xrayGroups.Get(req.GroupName); exists {
		xrayInvalid(w, "Group already exists: %s", req.GroupName)
		return
	}
	if xrayGroups.Len() >= xrayMaxGroups {
		xrayInvalid(w, "The account already has %d groups.", xrayMaxGroups)
		return
	}
	g := xrayGroup{GroupName: req.GroupName, GroupARN: xrayGroupARN(req.GroupName), FilterExpression: req.FilterExpression}
	req.InsightsConfiguration.apply(&g.InsightsConfiguration)
	if g.InsightsConfiguration.NotificationsEnabled && !g.InsightsConfiguration.InsightsEnabled {
		xrayInvalid(w, "Notifications require insights to be enabled.")
		return
	}
	tags := xrayTagMap(req.Tags)
	if !xrayCheckTags(w, g.GroupARN, tags) {
		return
	}
	xrayGroups.Put(g.GroupName, g)
	if len(tags) > 0 {
		xrayTags.Put(g.GroupARN, tags)
	}
	xrayWriteJSON(w, map[string]any{"Group": xrayGroupJSON(g)})
}

// xrayGroupNamed resolves a group by GroupName or GroupARN.
func xrayGroupNamed(name, arn string) (xrayGroup, bool) {
	if name == "" && arn != "" {
		if parsed, ok := parseAWSARN(arn); ok {
			rest, _ := strings.CutPrefix(parsed.Resource, "group/")
			name, _, _ = strings.Cut(rest, "/")
		}
	}
	g, ok := xrayGroups.Get(name)
	if !ok || (arn != "" && g.GroupARN != arn) {
		return xrayGroup{}, false
	}
	return g, true
}

// xrayGroupExpression is what group.name and group.arn read in a filter.
func xrayGroupExpression(ref string) (string, bool) {
	if strings.HasPrefix(ref, "arn:") {
		g, ok := xrayGroupNamed("", ref)
		return g.FilterExpression, ok
	}
	g, ok := xrayGroups.Get(ref)
	return g.FilterExpression, ok
}

func xrayLookupGroup(w http.ResponseWriter, name, arn string) (xrayGroup, bool) {
	if name == "" && arn == "" {
		xrayInvalid(w, "GroupName or GroupARN is required.")
		return xrayGroup{}, false
	}
	g, ok := xrayGroupNamed(name, arn)
	if !ok {
		xrayInvalid(w, "Group not found")
	}
	return g, ok
}

func handleXRayGetGroup(w http.ResponseWriter, r *http.Request) {
	var req struct{ GroupName, GroupARN string }
	if !xrayReadJSON(w, r, &req) {
		return
	}
	if g, ok := xrayLookupGroup(w, req.GroupName, req.GroupARN); ok {
		xrayWriteJSON(w, map[string]any{"Group": xrayGroupJSON(g)})
	}
}

func handleXRayGetGroups(w http.ResponseWriter, r *http.Request) {
	var req struct{ NextToken *string }
	if !xrayReadJSON(w, r, &req) {
		return
	}
	groups := xrayGroups.List()
	slices.SortFunc(groups, func(a, b xrayGroup) int { return strings.Compare(a.GroupName, b.GroupName) })
	items := make([]map[string]any, 0, len(groups))
	for _, g := range groups {
		items = append(items, xrayGroupJSON(g))
	}
	page, next, ok := xrayPage(w, items, req.NextToken, 100)
	if !ok {
		return
	}
	out := map[string]any{"Groups": page}
	if next != "" {
		out["NextToken"] = next
	}
	xrayWriteJSON(w, out)
}

func handleXRayUpdateGroup(w http.ResponseWriter, r *http.Request) {
	var req struct {
		GroupName             string
		GroupARN              string
		FilterExpression      *string
		InsightsConfiguration *xrayInsightsInput
	}
	if !xrayReadJSON(w, r, &req) {
		return
	}
	g, ok := xrayLookupGroup(w, req.GroupName, req.GroupARN)
	if !ok {
		return
	}
	if req.FilterExpression != nil {
		if !xrayCheckFilter(w, *req.FilterExpression) {
			return
		}
		g.FilterExpression = *req.FilterExpression
	}
	req.InsightsConfiguration.apply(&g.InsightsConfiguration)
	if g.InsightsConfiguration.NotificationsEnabled && !g.InsightsConfiguration.InsightsEnabled {
		xrayInvalid(w, "Notifications require insights to be enabled.")
		return
	}
	xrayGroups.Put(g.GroupName, g)
	xrayWriteJSON(w, map[string]any{"Group": xrayGroupJSON(g)})
}

func handleXRayDeleteGroup(w http.ResponseWriter, r *http.Request) {
	var req struct{ GroupName, GroupARN string }
	if !xrayReadJSON(w, r, &req) {
		return
	}
	g, ok := xrayLookupGroup(w, req.GroupName, req.GroupARN)
	if !ok {
		return
	}
	if g.GroupName == "Default" {
		xrayInvalid(w, "The Default group cannot be deleted.")
		return
	}
	xrayGroups.Delete(g.GroupName)
	xrayTags.Delete(g.GroupARN)
	xrayWriteJSON(w, map[string]any{})
}

// xrayTaggable reports whether arn names a sampling rule or group of the
// account, the two resource types the service authorization reference lists.
func xrayTaggable(w http.ResponseWriter, arn string) bool {
	parsed, ok := parseAWSARN(arn)
	if ok && parsed.Service == "xray" {
		if name, isRule := strings.CutPrefix(parsed.Resource, "sampling-rule/"); isRule {
			if rec, found := xraySamplingRules.Get(name); found && rec.Rule.RuleARN == arn {
				return true
			}
		} else if _, found := xrayGroupNamed("", arn); found && strings.HasPrefix(parsed.Resource, "group/") {
			return true
		}
	}
	awsWriteJSONErrorBody(w, awsRestJSON1, http.StatusNotFound, "ResourceNotFoundException", map[string]any{
		"Message": "Resource not found: " + arn, "ResourceName": arn,
	})
	return false
}

func handleXRayTagResource(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ResourceARN string
		Tags        []xrayTag
	}
	if !xrayReadJSON(w, r, &req) || !xrayTaggable(w, req.ResourceARN) {
		return
	}
	merged := map[string]string{}
	existing, _ := xrayTags.Get(req.ResourceARN)
	for k, v := range existing {
		merged[k] = v
	}
	for k, v := range xrayTagMap(req.Tags) {
		merged[k] = v
	}
	if !xrayCheckTags(w, req.ResourceARN, merged) {
		return
	}
	xrayTags.Put(req.ResourceARN, merged)
	xrayWriteJSON(w, map[string]any{})
}

func handleXRayUntagResource(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ResourceARN string
		TagKeys     []string
	}
	if !xrayReadJSON(w, r, &req) || !xrayTaggable(w, req.ResourceARN) {
		return
	}
	tags, _ := xrayTags.Get(req.ResourceARN)
	for _, k := range req.TagKeys {
		delete(tags, k)
	}
	if len(tags) == 0 {
		xrayTags.Delete(req.ResourceARN)
	} else {
		xrayTags.Put(req.ResourceARN, tags)
	}
	xrayWriteJSON(w, map[string]any{})
}

func handleXRayListTagsForResource(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ResourceARN string
		NextToken   *string
	}
	if !xrayReadJSON(w, r, &req) || !xrayTaggable(w, req.ResourceARN) {
		return
	}
	tags, _ := xrayTags.Get(req.ResourceARN)
	list := make([]xrayTag, 0, len(tags))
	for _, k := range apigwSortedKeys(tags) {
		list = append(list, xrayTag{Key: k, Value: tags[k]})
	}
	page, next, ok := xrayPage(w, list, req.NextToken, 100)
	if !ok {
		return
	}
	out := map[string]any{"Tags": page}
	if next != "" {
		out["NextToken"] = next
	}
	xrayWriteJSON(w, out)
}

// xraySampler makes sampling decisions with the account's rules: the
// reservoir admits that many matching requests each second, the fixed rate a
// share of the rest.
type xraySampler struct {
	mu        sync.Mutex
	reservoir map[string]xrayReservoir
}

type xrayReservoir struct {
	second int64
	used   int32
}

var (
	xrayRuleIndex    sim.GenerationIndex[xrayRuleRecord]
	xrayStageSampler = &xraySampler{reservoir: map[string]xrayReservoir{}}
)

type xraySamplingRequest struct {
	serviceName, serviceType, host, method, urlPath, resourceARN string
	attributes                                                   map[string]string
}

// xrayWildcard matches the rule syntax xray-console-sampling gives: "?" is
// one character and "*" any run of them.
func xrayWildcard(pattern, s string) bool {
	pattern, s = strings.ToLower(pattern), strings.ToLower(s)
	px, sx, star, mark := 0, 0, -1, 0
	for sx < len(s) {
		switch {
		case px < len(pattern) && (pattern[px] == '?' || pattern[px] == s[sx]):
			px++
			sx++
		case px < len(pattern) && pattern[px] == '*':
			star, mark = px, sx
			px++
		case star >= 0:
			px, mark = star+1, mark+1
			sx = mark
		default:
			return false
		}
	}
	for px < len(pattern) && pattern[px] == '*' {
		px++
	}
	return px == len(pattern)
}

func (rule xraySamplingRule) matches(req xraySamplingRequest) bool {
	if !xrayWildcard(rule.ServiceName, req.serviceName) || !xrayWildcard(rule.ServiceType, req.serviceType) ||
		!xrayWildcard(rule.Host, req.host) || !xrayWildcard(rule.HTTPMethod, req.method) ||
		!xrayWildcard(rule.URLPath, req.urlPath) || !xrayWildcard(rule.ResourceARN, req.resourceARN) {
		return false
	}
	for k, pattern := range rule.Attributes {
		v, ok := req.attributes[strings.ToLower(k)]
		if !ok || !xrayWildcard(pattern, v) {
			return false
		}
	}
	return true
}

// decide returns the rule that matched and whether the request is sampled.
func (s *xraySampler) decide(req xraySamplingRequest, now time.Time) (string, bool) {
	rules := xrayRuleIndex.LookupAll(xraySamplingRules, "rules", func(xrayRuleRecord) []string { return []string{"rules"} })
	ordered := slices.Clone(rules)
	slices.SortFunc(ordered, func(a, b xrayRuleRecord) int {
		if a.Rule.Priority != b.Rule.Priority {
			return int(a.Rule.Priority - b.Rule.Priority)
		}
		return strings.Compare(a.Rule.RuleName, b.Rule.RuleName)
	})
	for _, rec := range ordered {
		rule := rec.Rule
		if !rule.matches(req) {
			continue
		}
		s.mu.Lock()
		res := s.reservoir[rule.RuleName]
		if res.second != now.Unix() {
			res = xrayReservoir{second: now.Unix()}
		}
		borrowed := res.used < rule.ReservoirSize
		if borrowed {
			res.used++
		}
		s.reservoir[rule.RuleName] = res
		s.mu.Unlock()
		return rule.RuleName, borrowed || rand.Float64() < rule.FixedRate
	}
	return "", false
}
