package main

import (
	"crypto/rand"
	"fmt"
	"math/big"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/deadline"
)

// Recycle Bin follows rbin.smithy.json.gz and the Amazon EBS User Guide's
// Recycle Bin pages (ebs-recycle-bin*.md.gz). A retention rule decides which
// deleted EBS snapshots, EBS-backed AMIs and EBS volumes stay recoverable, and
// for how long; ec2_recycle_bin.go keeps them.

const rbinSource = "rbin.amazonaws.com"

// The Recycle Bin quota of ebs-recycle-bin.md.gz.
const rbinRulesPerRegion = 250

type RbinResourceTag struct {
	ResourceTagKey   string  `json:"ResourceTagKey"`
	ResourceTagValue *string `json:"ResourceTagValue,omitempty"`
}

func (t RbinResourceTag) value() string {
	if t.ResourceTagValue == nil {
		return ""
	}
	return *t.ResourceTagValue
}

type RbinRetentionPeriod struct {
	RetentionPeriodValue int    `json:"RetentionPeriodValue"`
	RetentionPeriodUnit  string `json:"RetentionPeriodUnit"`
}

func (p RbinRetentionPeriod) duration() time.Duration {
	return time.Duration(p.RetentionPeriodValue) * 24 * time.Hour
}

type RbinUnlockDelay struct {
	UnlockDelayValue int    `json:"UnlockDelayValue"`
	UnlockDelayUnit  string `json:"UnlockDelayUnit"`
}

type RbinLockConfiguration struct {
	UnlockDelay RbinUnlockDelay `json:"UnlockDelay"`
}

type RbinTag struct {
	Key   string `json:"Key"`
	Value string `json:"Value"`
}

// RbinRule is a retention rule. LockState is empty for a rule that was never
// locked, which the API reports by omitting the member.
type RbinRule struct {
	Identifier          string
	RuleArn             string
	Description         string
	ResourceType        string
	RetentionPeriod     RbinRetentionPeriod
	ResourceTags        []RbinResourceTag
	ExcludeResourceTags []RbinResourceTag
	Tags                []RbinTag
	Status              string
	LockConfiguration   *RbinLockConfiguration
	LockState           string
	LockEndTime         time.Time
}

var (
	rbinRules sim.Store[RbinRule]
	// rbinUnlocks holds the end of each pending_unlock rule's unlock delay.
	rbinUnlocks *deadline.Queue
)

func registerRecycleBin(srv *sim.Server) {
	rbinRules = sim.MakeStore[RbinRule](srv.DB(), "rbin_rules")
	rbinUnlocks = deadline.New(sim.MakeStore[deadline.Entry](srv.DB(), "rbin_rule_unlocks"), rbinSettleUnlock)

	ruleResource := func(r *http.Request, _ []byte) []CloudTrailResource {
		return []CloudTrailResource{{ResourceType: "AWS::Rbin::Rule", ResourceName: rbinRuleARN(r.PathValue("Identifier"))}}
	}
	srv.HandleFunc("POST /rules", cloudTrailRecordedREST("CreateRule", rbinSource, nil, handleRbinCreateRule))
	srv.HandleFunc("GET /rules/{Identifier}", cloudTrailRecordedREST("GetRule", rbinSource, ruleResource, handleRbinGetRule))
	srv.HandleFunc("PATCH /rules/{Identifier}", cloudTrailRecordedREST("UpdateRule", rbinSource, ruleResource, handleRbinUpdateRule))
	srv.HandleFunc("DELETE /rules/{Identifier}", cloudTrailRecordedREST("DeleteRule", rbinSource, ruleResource, handleRbinDeleteRule))
	srv.HandleFunc("PATCH /rules/{Identifier}/lock", cloudTrailRecordedREST("LockRule", rbinSource, ruleResource, handleRbinLockRule))
	srv.HandleFunc("PATCH /rules/{Identifier}/unlock", cloudTrailRecordedREST("UnlockRule", rbinSource, ruleResource, handleRbinUnlockRule))
	srv.HandleFunc("POST /list-rules", cloudTrailRecordedREST("ListRules", rbinSource, nil, handleRbinListRules))

	// `/tags/{ResourceArn}` is shared with the other REST-JSON services on the
	// mux; AWS tells them apart by hostname, the simulator by the SigV4
	// credential scope.
	tagging := map[string]http.HandlerFunc{
		http.MethodPost:   cloudTrailRecordedREST("TagResource", rbinSource, nil, handleRbinTagResource),
		http.MethodGet:    cloudTrailRecordedREST("ListTagsForResource", rbinSource, nil, handleRbinListTagsForResource),
		http.MethodDelete: cloudTrailRecordedREST("UntagResource", rbinSource, nil, handleRbinUntagResource),
	}
	srv.WrapHandler(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if h, ok := tagging[r.Method]; ok && strings.HasPrefix(r.URL.Path, "/tags/") && sigv4SigningService(r) == "rbin" {
				h(w, r)
				return
			}
			next.ServeHTTP(w, r)
		})
	})

	rbinUnlocks.Start()
}

// sigv4SigningService is the service a request's SigV4 credential scope names.
func sigv4SigningService(r *http.Request) string {
	auth := r.Header.Get("Authorization")
	i := strings.Index(auth, "Credential=")
	if i < 0 {
		return r.URL.Query().Get("X-Amz-Credential")
	}
	// AKID / date / region / service / aws4_request
	parts := strings.Split(auth[i+len("Credential="):], "/")
	if len(parts) < 4 {
		return ""
	}
	return parts[3]
}

func rbinRuleARN(id string) string {
	return fmt.Sprintf("arn:aws:rbin:%s:%s:rule/%s", awsRegion(), awsAccountID(), id)
}

const rbinIdentifierAlphabet = "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"

// rbinNewIdentifier draws the 11 alphanumerics RuleIdentifier's pattern allows.
func rbinNewIdentifier() string {
	b := make([]byte, 11)
	limit := big.NewInt(int64(len(rbinIdentifierAlphabet)))
	for i := range b {
		n, err := rand.Int(rand.Reader, limit)
		if err != nil {
			panic(err)
		}
		b[i] = rbinIdentifierAlphabet[n.Int64()]
	}
	return string(b)
}

func rbinError(w http.ResponseWriter, status int, code, reason, message string) {
	body := awsErrorBody("rbin", code, message)
	if reason != "" {
		body["Reason"] = reason
	}
	awsWriteJSONErrorBody(w, awsRestJSON1, status, code, body)
}

func rbinInvalid(w http.ResponseWriter, format string, args ...any) {
	rbinError(w, http.StatusBadRequest, "ValidationException", "INVALID_PARAMETER_VALUE", fmt.Sprintf(format, args...))
}

func rbinRuleNotFound(w http.ResponseWriter, id string) {
	rbinError(w, http.StatusNotFound, "ResourceNotFoundException", "RULE_NOT_FOUND",
		fmt.Sprintf("Rule %s does not exist.", id))
}

func rbinInvalidState(w http.ResponseWriter, rule RbinRule) {
	rbinError(w, http.StatusConflict, "ConflictException", "INVALID_RULE_STATE",
		fmt.Sprintf("Rule %s is in lock state %s.", rule.Identifier, rule.LockState))
}

// rbinRuleFor reads the rule the path names, answering ResourceNotFoundException
// when none has that identifier.
func rbinRuleFor(w http.ResponseWriter, r *http.Request) (RbinRule, bool) {
	id := r.PathValue("Identifier")
	rule, ok := rbinRules.Get(id)
	if !ok {
		rbinRuleNotFound(w, id)
	}
	return rule, ok
}

// rbinLocked reports whether the rule's lock forbids changing or deleting it:
// a locked rule and one still within its unlock delay.
func rbinLocked(rule RbinRule) bool {
	return rule.LockState == "locked" || rule.LockState == "pending_unlock"
}

var rbinResourceTypes = []string{"EBS_SNAPSHOT", "EC2_IMAGE", "EBS_VOLUME"}

func rbinValidResourceType(w http.ResponseWriter, resourceType string) bool {
	if !slices.Contains(rbinResourceTypes, resourceType) {
		rbinInvalid(w, "1 validation error detected: Value '%s' at 'resourceType' failed to satisfy constraint: Member must satisfy enum value set: [%s]",
			resourceType, strings.Join(rbinResourceTypes, ", "))
		return false
	}
	return true
}

func rbinValidRetentionPeriod(w http.ResponseWriter, p RbinRetentionPeriod) bool {
	if p.RetentionPeriodUnit != "DAYS" {
		rbinInvalid(w, "1 validation error detected: Value '%s' at 'retentionPeriod.retentionPeriodUnit' failed to satisfy constraint: Member must satisfy enum value set: [DAYS]",
			p.RetentionPeriodUnit)
		return false
	}
	if p.RetentionPeriodValue < 1 || p.RetentionPeriodValue > 3650 {
		rbinInvalid(w, "1 validation error detected: Value '%d' at 'retentionPeriod.retentionPeriodValue' failed to satisfy constraint: Member must have value between 1 and 3650",
			p.RetentionPeriodValue)
		return false
	}
	return true
}

func rbinValidLockConfiguration(w http.ResponseWriter, c RbinLockConfiguration) bool {
	if c.UnlockDelay.UnlockDelayUnit != "DAYS" {
		rbinInvalid(w, "1 validation error detected: Value '%s' at 'lockConfiguration.unlockDelay.unlockDelayUnit' failed to satisfy constraint: Member must satisfy enum value set: [DAYS]",
			c.UnlockDelay.UnlockDelayUnit)
		return false
	}
	if c.UnlockDelay.UnlockDelayValue < 7 || c.UnlockDelay.UnlockDelayValue > 30 {
		rbinInvalid(w, "1 validation error detected: Value '%d' at 'lockConfiguration.unlockDelay.unlockDelayValue' failed to satisfy constraint: Member must have value between 7 and 30",
			c.UnlockDelay.UnlockDelayValue)
		return false
	}
	return true
}

// rbinValidRuleKind refuses what the Recycle Bin pages rule out: exclusion
// tags on a tag-level rule, and a lock on a tag-level rule or on a
// Region-level rule with exclusion tags.
func rbinValidRuleKind(w http.ResponseWriter, resourceTags, excludeTags []RbinResourceTag, locked bool) bool {
	if len(resourceTags) > 0 && len(excludeTags) > 0 {
		rbinInvalid(w, "Exclusion tags can't be specified for tag-level retention rules.")
		return false
	}
	if locked && len(resourceTags) > 0 {
		rbinInvalid(w, "Tag-level retention rules can't be locked.")
		return false
	}
	if locked && len(excludeTags) > 0 {
		rbinInvalid(w, "Region-level retention rules that have exclusion tags can't be locked.")
		return false
	}
	return true
}

func rbinReadBody(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := sim.ReadJSON(r, v); err != nil {
		rbinInvalid(w, "The request body is not valid JSON: %v", err)
		return false
	}
	return true
}

func handleRbinCreateRule(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RetentionPeriod     *RbinRetentionPeriod   `json:"RetentionPeriod"`
		Description         string                 `json:"Description"`
		Tags                []RbinTag              `json:"Tags"`
		ResourceType        string                 `json:"ResourceType"`
		ResourceTags        []RbinResourceTag      `json:"ResourceTags"`
		LockConfiguration   *RbinLockConfiguration `json:"LockConfiguration"`
		ExcludeResourceTags []RbinResourceTag      `json:"ExcludeResourceTags"`
	}
	if !rbinReadBody(w, r, &req) {
		return
	}
	if req.RetentionPeriod == nil {
		rbinInvalid(w, "1 validation error detected: Value null at 'retentionPeriod' failed to satisfy constraint: Member must not be null")
		return
	}
	if !rbinValidResourceType(w, req.ResourceType) || !rbinValidRetentionPeriod(w, *req.RetentionPeriod) {
		return
	}
	if req.LockConfiguration != nil && !rbinValidLockConfiguration(w, *req.LockConfiguration) {
		return
	}
	if !rbinValidRuleKind(w, req.ResourceTags, req.ExcludeResourceTags, req.LockConfiguration != nil) {
		return
	}
	if rbinRules.Len() >= rbinRulesPerRegion {
		rbinError(w, http.StatusPaymentRequired, "ServiceQuotaExceededException", "SERVICE_QUOTA_EXCEEDED",
			fmt.Sprintf("You have reached the quota of %d retention rules per Region.", rbinRulesPerRegion))
		return
	}
	id := rbinNewIdentifier()
	rule := RbinRule{
		Identifier:          id,
		RuleArn:             rbinRuleARN(id),
		Description:         req.Description,
		ResourceType:        req.ResourceType,
		RetentionPeriod:     *req.RetentionPeriod,
		ResourceTags:        req.ResourceTags,
		ExcludeResourceTags: req.ExcludeResourceTags,
		Tags:                req.Tags,
		Status:              "available",
		LockConfiguration:   req.LockConfiguration,
	}
	if rule.LockConfiguration != nil {
		rule.LockState = "locked"
	}
	rbinRules.Put(id, rule)
	out := rbinRuleJSON(rule, true, false)
	if len(rule.Tags) > 0 {
		out["Tags"] = rule.Tags
	}
	sim.WriteJSON(w, http.StatusCreated, out)
}

// rbinRuleJSON is a rule as GetRule and the operations that change one answer
// it; lockConfig and lockEnd choose the members an operation's output carries.
func rbinRuleJSON(rule RbinRule, lockConfig, lockEnd bool) map[string]any {
	out := map[string]any{
		"Identifier":      rule.Identifier,
		"RuleArn":         rule.RuleArn,
		"ResourceType":    rule.ResourceType,
		"RetentionPeriod": rule.RetentionPeriod,
		"Status":          rule.Status,
	}
	if rule.Description != "" {
		out["Description"] = rule.Description
	}
	if len(rule.ResourceTags) > 0 {
		out["ResourceTags"] = rule.ResourceTags
	}
	if len(rule.ExcludeResourceTags) > 0 {
		out["ExcludeResourceTags"] = rule.ExcludeResourceTags
	}
	if rule.LockState != "" {
		out["LockState"] = rule.LockState
	}
	if lockConfig && rule.LockConfiguration != nil {
		out["LockConfiguration"] = rule.LockConfiguration
	}
	if lockEnd && rule.LockState == "pending_unlock" {
		out["LockEndTime"] = float64(rule.LockEndTime.Unix())
	}
	return out
}

func handleRbinGetRule(w http.ResponseWriter, r *http.Request) {
	rule, ok := rbinRuleFor(w, r)
	if !ok {
		return
	}
	sim.WriteJSON(w, http.StatusOK, rbinRuleJSON(rule, true, true))
}

func handleRbinUpdateRule(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RetentionPeriod     *RbinRetentionPeriod `json:"RetentionPeriod"`
		Description         *string              `json:"Description"`
		ResourceType        *string              `json:"ResourceType"`
		ResourceTags        *[]RbinResourceTag   `json:"ResourceTags"`
		ExcludeResourceTags *[]RbinResourceTag   `json:"ExcludeResourceTags"`
	}
	if !rbinReadBody(w, r, &req) {
		return
	}
	rule, ok := rbinRuleFor(w, r)
	if !ok {
		return
	}
	if rbinLocked(rule) {
		rbinInvalidState(w, rule)
		return
	}
	if req.ResourceType != nil && *req.ResourceType != rule.ResourceType {
		if !rbinValidResourceType(w, *req.ResourceType) {
			return
		}
		rbinInvalid(w, "The resource type of a retention rule can't be updated.")
		return
	}
	if req.RetentionPeriod != nil {
		if !rbinValidRetentionPeriod(w, *req.RetentionPeriod) {
			return
		}
		rule.RetentionPeriod = *req.RetentionPeriod
	}
	if req.Description != nil {
		rule.Description = *req.Description
	}
	if req.ResourceTags != nil {
		rule.ResourceTags = *req.ResourceTags
	}
	if req.ExcludeResourceTags != nil {
		rule.ExcludeResourceTags = *req.ExcludeResourceTags
	}
	if !rbinValidRuleKind(w, rule.ResourceTags, rule.ExcludeResourceTags, false) {
		return
	}
	rbinRules.Put(rule.Identifier, rule)
	sim.WriteJSON(w, http.StatusOK, rbinRuleJSON(rule, false, true))
}

func handleRbinDeleteRule(w http.ResponseWriter, r *http.Request) {
	rule, ok := rbinRuleFor(w, r)
	if !ok {
		return
	}
	if rbinLocked(rule) {
		rbinInvalidState(w, rule)
		return
	}
	rbinRules.Delete(rule.Identifier)
	rbinUnlocks.Cancel(rule.Identifier)
	w.WriteHeader(http.StatusNoContent)
}

// handleRbinLockRule locks a Region-level rule. ebs-recycle-bin-lock.md.gz
// lets a rule be re-locked during its unlock delay, which resets the delay, but
// not with another delay than the one it was locked with.
func handleRbinLockRule(w http.ResponseWriter, r *http.Request) {
	var req struct {
		LockConfiguration *RbinLockConfiguration `json:"LockConfiguration"`
	}
	if !rbinReadBody(w, r, &req) {
		return
	}
	if req.LockConfiguration == nil {
		rbinInvalid(w, "1 validation error detected: Value null at 'lockConfiguration' failed to satisfy constraint: Member must not be null")
		return
	}
	if !rbinValidLockConfiguration(w, *req.LockConfiguration) {
		return
	}
	rule, ok := rbinRuleFor(w, r)
	if !ok {
		return
	}
	if !rbinValidRuleKind(w, rule.ResourceTags, rule.ExcludeResourceTags, true) {
		return
	}
	switch rule.LockState {
	case "locked":
		rbinInvalidState(w, rule)
		return
	case "pending_unlock":
		if rule.LockConfiguration != nil && *rule.LockConfiguration != *req.LockConfiguration {
			rbinInvalid(w, "The unlock delay period can't be changed until the current unlock delay period expires.")
			return
		}
		rbinUnlocks.Cancel(rule.Identifier)
	}
	rule.LockConfiguration = req.LockConfiguration
	rule.LockState = "locked"
	rule.LockEndTime = time.Time{}
	rbinRules.Put(rule.Identifier, rule)
	sim.WriteJSON(w, http.StatusOK, rbinRuleJSON(rule, true, false))
}

func handleRbinUnlockRule(w http.ResponseWriter, r *http.Request) {
	rule, ok := rbinRuleFor(w, r)
	if !ok {
		return
	}
	if rule.LockState != "locked" || rule.LockConfiguration == nil {
		rbinInvalidState(w, rule)
		return
	}
	rule.LockState = "pending_unlock"
	rule.LockEndTime = time.Now().UTC().Truncate(time.Second).AddDate(0, 0, rule.LockConfiguration.UnlockDelay.UnlockDelayValue)
	rbinRules.Put(rule.Identifier, rule)
	rbinUnlocks.Schedule(rule.Identifier, rule.LockEndTime)
	sim.WriteJSON(w, http.StatusOK, rbinRuleJSON(rule, true, true))
}

// rbinSettleUnlock ends a rule's unlock delay: from then on the rule is
// unlocked and can be changed or deleted.
func rbinSettleUnlock(id string, _ time.Time) {
	rbinRules.Update(id, func(rule *RbinRule) {
		if rule.LockState == "pending_unlock" {
			rule.LockState = "unlocked"
			rule.LockEndTime = time.Time{}
		}
	})
}

func handleRbinListRules(w http.ResponseWriter, r *http.Request) {
	var req struct {
		MaxResults          int               `json:"MaxResults"`
		NextToken           string            `json:"NextToken"`
		ResourceType        string            `json:"ResourceType"`
		ResourceTags        []RbinResourceTag `json:"ResourceTags"`
		LockState           string            `json:"LockState"`
		ExcludeResourceTags []RbinResourceTag `json:"ExcludeResourceTags"`
	}
	if !rbinReadBody(w, r, &req) || !rbinValidResourceType(w, req.ResourceType) {
		return
	}
	if req.MaxResults < 0 || req.MaxResults > 1000 {
		rbinInvalid(w, "1 validation error detected: Value '%d' at 'maxResults' failed to satisfy constraint: Member must have value between 1 and 1000", req.MaxResults)
		return
	}
	rules := rbinRules.Filter(func(rule RbinRule) bool {
		return rule.ResourceType == req.ResourceType &&
			(req.LockState == "" || rule.LockState == req.LockState) &&
			rbinTagsInclude(rule.ResourceTags, req.ResourceTags) &&
			rbinTagsInclude(rule.ExcludeResourceTags, req.ExcludeResourceTags)
	})
	badToken := func(w http.ResponseWriter, token string) {
		rbinError(w, http.StatusBadRequest, "ValidationException", "INVALID_PAGE_TOKEN",
			fmt.Sprintf("The page token %s is not valid.", token))
	}
	page, next, ok := awsKeyPage(w, badToken, rules, func(rule RbinRule) string { return rule.Identifier }, req.NextToken, req.MaxResults, 0)
	if !ok {
		return
	}
	summaries := make([]map[string]any, 0, len(page))
	for _, rule := range page {
		summary := map[string]any{
			"Identifier":      rule.Identifier,
			"RuleArn":         rule.RuleArn,
			"RetentionPeriod": rule.RetentionPeriod,
		}
		if rule.Description != "" {
			summary["Description"] = rule.Description
		}
		if rule.LockState != "" {
			summary["LockState"] = rule.LockState
		}
		summaries = append(summaries, summary)
	}
	out := map[string]any{"Rules": summaries}
	if next != "" {
		out["NextToken"] = next
	}
	sim.WriteJSON(w, http.StatusOK, out)
}

// rbinTagsInclude reports whether every tag of want is among have.
func rbinTagsInclude(have, want []RbinResourceTag) bool {
	for _, t := range want {
		if !slices.ContainsFunc(have, func(h RbinResourceTag) bool {
			return h.ResourceTagKey == t.ResourceTagKey && h.value() == t.value()
		}) {
			return false
		}
	}
	return true
}

// rbinTaggedRule reads the rule a tagging route's ARN names.
func rbinTaggedRule(w http.ResponseWriter, r *http.Request) (RbinRule, bool) {
	arn := strings.TrimPrefix(r.URL.Path, "/tags/")
	_, id, found := strings.Cut(arn, ":rule/")
	rule, ok := rbinRules.Get(id)
	if !found || !ok || rule.RuleArn != arn {
		rbinError(w, http.StatusNotFound, "ResourceNotFoundException", "RULE_NOT_FOUND",
			fmt.Sprintf("Rule %s does not exist.", arn))
		return RbinRule{}, false
	}
	return rule, true
}

func handleRbinTagResource(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Tags []RbinTag `json:"Tags"`
	}
	if !rbinReadBody(w, r, &req) {
		return
	}
	rule, ok := rbinTaggedRule(w, r)
	if !ok {
		return
	}
	for _, tag := range req.Tags {
		i := slices.IndexFunc(rule.Tags, func(t RbinTag) bool { return t.Key == tag.Key })
		if i >= 0 {
			rule.Tags[i].Value = tag.Value
			continue
		}
		rule.Tags = append(rule.Tags, tag)
	}
	if len(rule.Tags) > 200 {
		rbinError(w, http.StatusPaymentRequired, "ServiceQuotaExceededException", "SERVICE_QUOTA_EXCEEDED",
			"A retention rule can have at most 200 tags.")
		return
	}
	rbinRules.Put(rule.Identifier, rule)
	w.WriteHeader(http.StatusCreated)
	_, _ = w.Write([]byte("{}"))
}

func handleRbinUntagResource(w http.ResponseWriter, r *http.Request) {
	rule, ok := rbinTaggedRule(w, r)
	if !ok {
		return
	}
	keys := r.URL.Query()["tagKeys"]
	rule.Tags = slices.DeleteFunc(rule.Tags, func(t RbinTag) bool { return slices.Contains(keys, t.Key) })
	rbinRules.Put(rule.Identifier, rule)
	w.WriteHeader(http.StatusNoContent)
}

func handleRbinListTagsForResource(w http.ResponseWriter, r *http.Request) {
	rule, ok := rbinTaggedRule(w, r)
	if !ok {
		return
	}
	tags := rule.Tags
	if tags == nil {
		tags = []RbinTag{}
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{"Tags": tags})
}

// rbinRetention is how long Recycle Bin keeps a deleted resource of
// resourceType carrying tags: the longest retention period among the available
// rules that match it (ebs-recycle-bin-factors.md.gz), and false when none does.
// A tag-level rule matches a resource that carries one of its tags; a
// Region-level rule matches every resource that carries none of its exclusion
// tags.
func rbinRetention(resourceType string, tags []EC2Tag) (time.Duration, bool) {
	carries := func(want []RbinResourceTag) bool {
		return slices.ContainsFunc(want, func(t RbinResourceTag) bool {
			return slices.ContainsFunc(tags, func(tag EC2Tag) bool { return tag.Key == t.ResourceTagKey && tag.Value == t.value() })
		})
	}
	var longest time.Duration
	matched := false
	for _, rule := range rbinRules.List() {
		if rule.Status != "available" || rule.ResourceType != resourceType {
			continue
		}
		if len(rule.ResourceTags) > 0 && !carries(rule.ResourceTags) {
			continue
		}
		if len(rule.ResourceTags) == 0 && carries(rule.ExcludeResourceTags) {
			continue
		}
		if d := rule.RetentionPeriod.duration(); !matched || d > longest {
			longest, matched = d, true
		}
	}
	return longest, matched
}

func init() {
	registerIAMRequestConditionPopulator("rbin", iamPopulateRbinConditionKeys)
}

// iamPopulateRbinConditionKeys adds rbin:Request/ResourceType, the resource
// type a CreateRule or ListRules asks for, and rbin:Attribute/ResourceType,
// that of the rule the request names.
func iamPopulateRbinConditionKeys(r *http.Request, operation string, body []byte, ctx map[string][]string) {
	switch operation {
	case "CreateRule", "ListRules":
		var req struct {
			ResourceType string `json:"ResourceType"`
		}
		if iamDecodeJSONRequest(body, &req) && req.ResourceType != "" {
			iamSetConditionValues(ctx, "rbin:Request/ResourceType", req.ResourceType)
		}
		return
	}
	if rule, ok := iamRbinRule(r); ok {
		iamSetConditionValues(ctx, "rbin:Attribute/ResourceType", rule.ResourceType)
	}
}

// iamRbinRule is the rule a request's path names, by identifier or, on the
// tagging routes, by ARN.
func iamRbinRule(r *http.Request) (RbinRule, bool) {
	if rbinRules == nil {
		return RbinRule{}, false
	}
	id := r.PathValue("Identifier")
	if id == "" {
		_, id, _ = strings.Cut(strings.TrimPrefix(r.URL.Path, "/tags/"), ":rule/")
	}
	return rbinRules.Get(id)
}

func iamRbinResourceTags(r *http.Request) (map[string]string, bool) {
	rule, ok := iamRbinRule(r)
	if !ok {
		return nil, false
	}
	tags := map[string]string{}
	for _, t := range rule.Tags {
		tags[t.Key] = t.Value
	}
	return tags, true
}
