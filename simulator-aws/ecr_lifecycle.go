package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/deadline"
)

// Lifecycle policies follow ecr-lifecycle-policies.md.gz (how the evaluator
// applies rules) and ecr-lifecycle-policy-parameters.md.gz (the rule
// properties). A repository's policy runs daily, starting a day after it is
// written: "you should expect that images become expired within 24 hours
// after they meet the expiration criteria".
const (
	ecrLifecycleRunInterval = 24 * time.Hour
	// "Archived images have a minimum storage duration of 90 days. You cannot
	// configure lifecycle policies that delete images that have been in
	// archive for less than 90 days."
	ecrArchiveMinimumDays  = 90
	ecrMaxPatternWildcards = 4
)

var (
	ecrLifecycleRuns     *deadline.Queue
	ecrLifecyclePreviews sim.Store[ECRLifecyclePreview]
)

type ECRLifecyclePreview struct {
	LifecyclePolicyText string                     `json:"lifecyclePolicyText"`
	Results             []ECRLifecyclePreviewEntry `json:"results"`
}

type ECRLifecyclePreviewEntry struct {
	ImageDigest  string   `json:"imageDigest"`
	ImageTags    []string `json:"imageTags"`
	PushedAt     float64  `json:"pushedAt"`
	Action       string   `json:"action"`
	RulePriority int      `json:"rulePriority"`
	StorageClass string   `json:"storageClass"`
}

type ecrLifecyclePolicyDoc struct {
	Rules []ecrLifecycleRule `json:"rules"`
}

type ecrLifecycleRule struct {
	RulePriority *int   `json:"rulePriority"`
	Description  string `json:"description"`
	Selection    struct {
		TagStatus      string   `json:"tagStatus"`
		TagPatternList []string `json:"tagPatternList"`
		TagPrefixList  []string `json:"tagPrefixList"`
		StorageClass   string   `json:"storageClass"`
		CountType      string   `json:"countType"`
		CountUnit      string   `json:"countUnit"`
		CountNumber    *int     `json:"countNumber"`
	} `json:"selection"`
	Action struct {
		Type               string `json:"type"`
		TargetStorageClass string `json:"targetStorageClass"`
	} `json:"action"`
}

func (rule ecrLifecycleRule) storageClass() string {
	if rule.Selection.StorageClass == "" {
		return "standard"
	}
	return rule.Selection.StorageClass
}

// ecrParseLifecyclePolicy decodes a policy and holds it to the rules the
// properties page and the evaluation rules state, returning the rules in
// priority order.
func ecrParseLifecyclePolicy(text string) ([]ecrLifecycleRule, error) {
	var doc ecrLifecyclePolicyDoc
	dec := json.NewDecoder(strings.NewReader(text))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("the policy is not valid JSON: %v", err)
	}
	if len(doc.Rules) == 0 {
		return nil, fmt.Errorf("the policy has no rules")
	}
	priorities := map[int]bool{}
	prefixSets := map[string]bool{}
	untaggedRules := map[string]bool{}
	anyPriority := 0
	maxPriority := 0
	for _, rule := range doc.Rules {
		if err := ecrCheckLifecycleRule(rule); err != nil {
			return nil, err
		}
		p := *rule.RulePriority
		if priorities[p] {
			return nil, fmt.Errorf("rulePriority %d is used by more than one rule", p)
		}
		priorities[p] = true
		maxPriority = max(maxPriority, p)
		sel := rule.Selection
		class := rule.storageClass()
		switch sel.TagStatus {
		case "any":
			anyPriority = p
		case "untagged":
			if untaggedRules[class] {
				return nil, fmt.Errorf("only one rule selecting the %s storage class may select untagged images", class)
			}
			untaggedRules[class] = true
		case "tagged":
			if len(sel.TagPrefixList) > 0 {
				set := slices.Clone(sel.TagPrefixList)
				slices.Sort(set)
				key := class + "\x00" + strings.Join(set, "\x00")
				if prefixSets[key] {
					return nil, fmt.Errorf("the rules selecting the %s storage class must have unique tag prefix lists", class)
				}
				prefixSets[key] = true
			}
		}
	}
	if anyPriority != 0 && anyPriority != maxPriority {
		return nil, fmt.Errorf("a rule with tagStatus any must have the highest rulePriority")
	}
	sort.Slice(doc.Rules, func(i, j int) bool { return *doc.Rules[i].RulePriority < *doc.Rules[j].RulePriority })
	return doc.Rules, nil
}

func ecrCheckLifecycleRule(rule ecrLifecycleRule) error {
	if rule.RulePriority == nil || *rule.RulePriority < 1 {
		return fmt.Errorf("every rule needs a positive rulePriority")
	}
	sel := rule.Selection
	tagLists := len(sel.TagPatternList) + len(sel.TagPrefixList)
	switch sel.TagStatus {
	case "tagged":
		if len(sel.TagPatternList) > 0 && len(sel.TagPrefixList) > 0 {
			return fmt.Errorf("rule %d specifies both tagPatternList and tagPrefixList", *rule.RulePriority)
		}
		if tagLists == 0 {
			return fmt.Errorf("rule %d selects tagged images without a tagPatternList or tagPrefixList", *rule.RulePriority)
		}
		for _, pattern := range sel.TagPatternList {
			if strings.Count(pattern, "*") > ecrMaxPatternWildcards {
				return fmt.Errorf("tag pattern %q has more than %d wildcards", pattern, ecrMaxPatternWildcards)
			}
		}
	case "untagged", "any":
		if tagLists > 0 {
			return fmt.Errorf("rule %d lists tags but selects %s images", *rule.RulePriority, sel.TagStatus)
		}
	default:
		return fmt.Errorf("rule %d has tagStatus %q; it must be tagged, untagged or any", *rule.RulePriority, sel.TagStatus)
	}
	if sel.CountNumber == nil || *sel.CountNumber < 1 {
		return fmt.Errorf("rule %d needs a positive countNumber", *rule.RulePriority)
	}
	switch sel.CountType {
	case "imageCountMoreThan":
		if sel.CountUnit != "" {
			return fmt.Errorf("rule %d sets countUnit, which only the since count types take", *rule.RulePriority)
		}
	case "sinceImagePushed", "sinceImagePulled", "sinceImageTransitioned":
		if sel.CountUnit != "days" {
			return fmt.Errorf("rule %d needs countUnit days for countType %s", *rule.RulePriority, sel.CountType)
		}
	default:
		return fmt.Errorf("rule %d has countType %q", *rule.RulePriority, sel.CountType)
	}
	switch class := rule.storageClass(); {
	case sel.CountType == "sinceImageTransitioned" && class != "archive":
		return fmt.Errorf("rule %d counts days since transition and must select the archive storage class", *rule.RulePriority)
	case sel.CountType != "sinceImageTransitioned" && class != "standard":
		return fmt.Errorf("rule %d must select the standard storage class for countType %s", *rule.RulePriority, sel.CountType)
	}
	switch rule.Action.Type {
	case "expire":
		if rule.Action.TargetStorageClass != "" {
			return fmt.Errorf("rule %d expires images and names a targetStorageClass", *rule.RulePriority)
		}
		if sel.CountType == "sinceImageTransitioned" && *sel.CountNumber < ecrArchiveMinimumDays {
			return fmt.Errorf("rule %d deletes images archived for less than %d days", *rule.RulePriority, ecrArchiveMinimumDays)
		}
	case "transition":
		if rule.Action.TargetStorageClass != "archive" {
			return fmt.Errorf("rule %d transitions images without targetStorageClass archive", *rule.RulePriority)
		}
		if rule.storageClass() != "standard" {
			return fmt.Errorf("rule %d transitions images that are already archived", *rule.RulePriority)
		}
	default:
		return fmt.Errorf("rule %d has action type %q; it must be expire or transition", *rule.RulePriority, rule.Action.Type)
	}
	return nil
}

// ecrLifecycleMark is what one rule does to one image.
type ecrLifecycleMark struct {
	image  ECRImageDetail
	rule   ecrLifecycleRule
	action string
}

// ecrEvaluateLifecycle evaluates every rule against the repository's images
// as of at and returns the image each rule marks, oldest first. All rules
// select at once and apply in priority order: an image is marked by one rule
// or none, and an image whose tags satisfy a rule is out of reach of every
// lower-priority rule, though lower rules still count it. An image a manifest
// list references is not marked while the list exists.
func ecrEvaluateLifecycle(images []ECRImageDetail, rules []ecrLifecycleRule, at time.Time) []ecrLifecycleMark {
	listed := map[string]bool{}
	for _, img := range images {
		var index struct {
			Manifests []struct {
				Digest string `json:"digest"`
			} `json:"manifests"`
		}
		if json.Unmarshal([]byte(img.ImageManifest), &index) == nil {
			for _, child := range index.Manifests {
				listed[child.Digest] = true
			}
		}
	}
	claimed := map[string]bool{}
	var marks []ecrLifecycleMark
	for _, rule := range rules {
		var matched []ECRImageDetail
		for _, img := range images {
			if ecrLifecycleStorageClass(img) == rule.storageClass() && ecrLifecycleTagsMatch(rule, img) {
				matched = append(matched, img)
			}
		}
		selected := ecrLifecycleSelect(rule, matched, at)
		for _, img := range matched {
			if claimed[img.ImageDigest] {
				continue
			}
			claimed[img.ImageDigest] = true
			if selected[img.ImageDigest] && !listed[img.ImageDigest] {
				marks = append(marks, ecrLifecycleMark{image: img, rule: rule, action: strings.ToUpper(rule.Action.Type)})
			}
		}
	}
	sort.SliceStable(marks, func(i, j int) bool {
		return ecrLifecycleOrderTime(marks[i].image) < ecrLifecycleOrderTime(marks[j].image)
	})
	return marks
}

// "Expiration is always ordered by pushed_at_time or transitioned_at_time".
func ecrLifecycleOrderTime(img ECRImageDetail) float64 {
	if img.status() != ecrImageActive {
		return img.LastArchivedAt
	}
	return ecrLifecycleActiveSince(img)
}

// ecrLifecycleReferrerActions follows the subject image of every reference
// artifact: "lifecycle policies automatically expire or archive those
// artifacts within 24 hours of the deletion or archival of the subject image".
func ecrLifecycleReferrerActions(images []ECRImageDetail) (expire, archive []string) {
	byDigest := map[string]ECRImageDetail{}
	for _, img := range images {
		byDigest[img.ImageDigest] = img
	}
	for _, img := range images {
		var referrer struct {
			Subject *struct {
				Digest string `json:"digest"`
			} `json:"subject"`
		}
		if json.Unmarshal([]byte(img.ImageManifest), &referrer) != nil || referrer.Subject == nil {
			continue
		}
		subject, exists := byDigest[referrer.Subject.Digest]
		switch {
		case !exists:
			expire = append(expire, img.ImageDigest)
		case subject.status() != ecrImageActive && img.status() == ecrImageActive:
			archive = append(archive, img.ImageDigest)
		}
	}
	return expire, archive
}

func ecrLifecycleStorageClass(img ECRImageDetail) string {
	if img.status() == ecrImageActive {
		return "standard"
	}
	return "archive"
}

// ecrLifecycleTagsMatch holds an image to a rule's tagging requirement: every
// pattern or prefix the rule lists must match one of the image's tags.
func ecrLifecycleTagsMatch(rule ecrLifecycleRule, img ECRImageDetail) bool {
	sel := rule.Selection
	switch sel.TagStatus {
	case "untagged":
		return len(img.ImageTags) == 0
	case "any":
		return true
	}
	if len(img.ImageTags) == 0 {
		return false
	}
	matches := func(filter string) bool {
		return slices.ContainsFunc(img.ImageTags, func(tag string) bool {
			if len(sel.TagPrefixList) > 0 {
				return strings.HasPrefix(tag, filter)
			}
			return sim.Wildcard{}.Match(filter, tag)
		})
	}
	filters := sel.TagPatternList
	if len(sel.TagPrefixList) > 0 {
		filters = sel.TagPrefixList
	}
	for _, filter := range filters {
		if !matches(filter) {
			return false
		}
	}
	return true
}

// ecrLifecycleActiveSince is when an image last entered standard storage: its
// push, or its restore from archive.
func ecrLifecycleActiveSince(img ECRImageDetail) float64 {
	return max(img.PushedAt, img.LastActivatedAt)
}

// ecrLifecycleSelect returns the digests of the matched images a rule's count
// criterion selects.
func ecrLifecycleSelect(rule ecrLifecycleRule, matched []ECRImageDetail, at time.Time) map[string]bool {
	sel := rule.Selection
	n := *sel.CountNumber
	selected := map[string]bool{}
	if sel.CountType == "imageCountMoreThan" {
		ordered := slices.Clone(matched)
		sort.SliceStable(ordered, func(i, j int) bool {
			return ecrLifecycleActiveSince(ordered[i]) > ecrLifecycleActiveSince(ordered[j])
		})
		for _, img := range ordered[min(n, len(ordered)):] {
			selected[img.ImageDigest] = true
		}
		return selected
	}
	cutoff := ecrTime(at.Add(-time.Duration(n) * 24 * time.Hour))
	for _, img := range matched {
		var since float64
		switch sel.CountType {
		case "sinceImagePushed":
			since = ecrLifecycleActiveSince(img)
		case "sinceImagePulled":
			since = max(img.LastRecordedPullTime, ecrLifecycleActiveSince(img))
		case "sinceImageTransitioned":
			since = img.LastArchivedAt
		}
		if since < cutoff {
			selected[img.ImageDigest] = true
		}
	}
	return selected
}

// ecrPutLifecyclePolicyRecord stores a repository's policy and arms its first
// run a day later.
func ecrPutLifecyclePolicyRecord(repo, text string, at time.Time) {
	ecrLifecyclePolicies.Put(repo, ECRLifecyclePolicy{
		RegistryId:          ecrRegistryId(),
		RepositoryName:      repo,
		LifecyclePolicyText: text,
	})
	ecrLifecycleRuns.Schedule(repo, at.Add(ecrLifecycleRunInterval))
}

func ecrDeleteLifecyclePolicyRecord(repo string) {
	ecrLifecyclePolicies.Delete(repo)
	ecrLifecycleRuns.Cancel(repo)
}

// ecrRunLifecyclePolicy runs a repository's policy as of its due time,
// expiring and archiving the images it marks oldest first, and arms the next
// run.
func ecrRunLifecyclePolicy(repo string, at time.Time) {
	policy, ok := ecrLifecyclePolicies.Get(repo)
	if !ok {
		return
	}
	rules, err := ecrParseLifecyclePolicy(policy.LifecyclePolicyText)
	if err == nil {
		for _, mark := range ecrEvaluateLifecycle(ecrRepoImages(repo), rules, at) {
			switch mark.action {
			case "EXPIRE":
				ecrDeleteImage(repo, mark.image.ImageDigest)
			case "TRANSITION":
				ecrSetStorageClass(repo, mark.image.ImageDigest, "ARCHIVE", at)
			}
		}
		expire, archive := ecrLifecycleReferrerActions(ecrRepoImages(repo))
		for _, digest := range expire {
			ecrDeleteImage(repo, digest)
		}
		for _, digest := range archive {
			ecrSetStorageClass(repo, digest, "ARCHIVE", at)
		}
	}
	ecrLifecyclePolicies.Update(repo, func(p *ECRLifecyclePolicy) { p.LastEvaluatedAt = ecrTime(at) })
	ecrLifecycleRuns.Schedule(repo, at.Add(ecrLifecycleRunInterval))
}

func ecrRefuseLifecyclePolicy(w http.ResponseWriter, err error) {
	AWSErrorf(w, "InvalidParameterException", http.StatusBadRequest,
		"Invalid parameter at 'LifecyclePolicyText' failed to satisfy constraint: 'Lifecycle policy validation failure: %v'", err)
}

func handleECRPutLifecyclePolicy(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RepositoryName      string `json:"repositoryName"`
		LifecyclePolicyText string `json:"lifecyclePolicyText"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidParameterException", "Invalid request body", http.StatusBadRequest)
		return
	}
	if _, ok := ecrRepositories.Get(req.RepositoryName); !ok {
		AWSErrorf(w, "RepositoryNotFoundException", http.StatusBadRequest,
			"The repository with name '%s' does not exist", req.RepositoryName)
		return
	}
	if _, err := ecrParseLifecyclePolicy(req.LifecyclePolicyText); err != nil {
		ecrRefuseLifecyclePolicy(w, err)
		return
	}
	ecrPutLifecyclePolicyRecord(req.RepositoryName, req.LifecyclePolicyText, time.Now())
	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"registryId":          ecrRegistryId(),
		"repositoryName":      req.RepositoryName,
		"lifecyclePolicyText": req.LifecyclePolicyText,
	})
}

func handleECRGetLifecyclePolicy(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RepositoryName string `json:"repositoryName"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidParameterException", "Invalid request body", http.StatusBadRequest)
		return
	}
	policy, ok := ecrLifecyclePolicies.Get(req.RepositoryName)
	if !ok {
		AWSErrorf(w, "LifecyclePolicyNotFoundException", http.StatusBadRequest,
			"Lifecycle policy for repository '%s' does not exist", req.RepositoryName)
		return
	}
	resp := map[string]any{
		"registryId":          policy.RegistryId,
		"repositoryName":      policy.RepositoryName,
		"lifecyclePolicyText": policy.LifecyclePolicyText,
	}
	if policy.LastEvaluatedAt != 0 {
		resp["lastEvaluatedAt"] = policy.LastEvaluatedAt
	}
	sim.WriteJSON(w, http.StatusOK, resp)
}

func handleECRDeleteLifecyclePolicy(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RepositoryName string `json:"repositoryName"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidParameterException", "Invalid request body", http.StatusBadRequest)
		return
	}
	policy, ok := ecrLifecyclePolicies.Get(req.RepositoryName)
	if !ok {
		AWSErrorf(w, "LifecyclePolicyNotFoundException", http.StatusBadRequest,
			"Lifecycle policy for repository '%s' does not exist", req.RepositoryName)
		return
	}
	ecrDeleteLifecyclePolicyRecord(req.RepositoryName)
	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"registryId":          policy.RegistryId,
		"repositoryName":      policy.RepositoryName,
		"lifecyclePolicyText": policy.LifecyclePolicyText,
	})
}

// StartLifecyclePolicyPreview evaluates the policy against the repository as
// it stands and keeps the result for GetLifecyclePolicyPreview.
func handleECRStartLifecyclePolicyPreview(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RepositoryName      string `json:"repositoryName"`
		LifecyclePolicyText string `json:"lifecyclePolicyText"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidParameterException", "Invalid request body", http.StatusBadRequest)
		return
	}
	if _, ok := ecrRepositories.Get(req.RepositoryName); !ok {
		AWSErrorf(w, "RepositoryNotFoundException", http.StatusBadRequest,
			"The repository with name '%s' does not exist", req.RepositoryName)
		return
	}
	text := req.LifecyclePolicyText
	if text == "" {
		policy, ok := ecrLifecyclePolicies.Get(req.RepositoryName)
		if !ok {
			AWSErrorf(w, "LifecyclePolicyNotFoundException", http.StatusBadRequest,
				"Lifecycle policy for repository '%s' does not exist", req.RepositoryName)
			return
		}
		text = policy.LifecyclePolicyText
	}
	rules, err := ecrParseLifecyclePolicy(text)
	if err != nil {
		ecrRefuseLifecyclePolicy(w, err)
		return
	}
	preview := ECRLifecyclePreview{LifecyclePolicyText: text, Results: []ECRLifecyclePreviewEntry{}}
	for _, mark := range ecrEvaluateLifecycle(ecrRepoImages(req.RepositoryName), rules, time.Now()) {
		preview.Results = append(preview.Results, ECRLifecyclePreviewEntry{
			ImageDigest:  mark.image.ImageDigest,
			ImageTags:    mark.image.ImageTags,
			PushedAt:     mark.image.PushedAt,
			Action:       mark.action,
			RulePriority: *mark.rule.RulePriority,
			StorageClass: strings.ToUpper(ecrLifecycleStorageClass(mark.image)),
		})
	}
	ecrLifecyclePreviews.Put(req.RepositoryName, preview)
	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"registryId":          ecrRegistryId(),
		"repositoryName":      req.RepositoryName,
		"lifecyclePolicyText": text,
		"status":              "COMPLETE",
	})
}

func handleECRGetLifecyclePolicyPreview(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RepositoryName string               `json:"repositoryName"`
		ImageIds       []ecrImageIdentifier `json:"imageIds"`
		NextToken      string               `json:"nextToken"`
		MaxResults     int                  `json:"maxResults"`
		Filter         struct {
			TagStatus string `json:"tagStatus"`
		} `json:"filter"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidParameterException", "Invalid request body", http.StatusBadRequest)
		return
	}
	if _, ok := ecrRepositories.Get(req.RepositoryName); !ok {
		AWSErrorf(w, "RepositoryNotFoundException", http.StatusBadRequest,
			"The repository with name '%s' does not exist", req.RepositoryName)
		return
	}
	preview, ok := ecrLifecyclePreviews.Get(req.RepositoryName)
	if !ok {
		AWSError(w, "LifecyclePolicyPreviewNotFoundException",
			"There is no lifecycle policy preview for the repository",
			http.StatusBadRequest)
		return
	}
	expiring := 0
	transitioning := 0
	var results []ECRLifecyclePreviewEntry
	for _, entry := range preview.Results {
		if entry.Action == "EXPIRE" {
			expiring++
		} else {
			transitioning++
		}
		if !ecrPreviewEntryAdmitted(entry, req.Filter.TagStatus, req.ImageIds) {
			continue
		}
		results = append(results, entry)
	}
	page, next, pageOK := awsKeyPage(w, ecrBadToken, results, func(e ECRLifecyclePreviewEntry) string { return e.ImageDigest }, req.NextToken, req.MaxResults, 0)
	if !pageOK {
		return
	}
	out := make([]map[string]any, 0, len(page))
	for _, entry := range page {
		tags := entry.ImageTags
		if tags == nil {
			tags = []string{}
		}
		action := map[string]any{"type": entry.Action}
		if entry.Action == "TRANSITION" {
			action["targetStorageClass"] = "ARCHIVE"
		}
		out = append(out, map[string]any{
			"imageDigest":         entry.ImageDigest,
			"imageTags":           tags,
			"imagePushedAt":       entry.PushedAt,
			"action":              action,
			"appliedRulePriority": entry.RulePriority,
			"storageClass":        entry.StorageClass,
		})
	}
	summary := map[string]any{"expiringImageTotalCount": expiring}
	if transitioning > 0 {
		summary["transitioningImageTotalCounts"] = []map[string]any{{"targetStorageClass": "ARCHIVE", "imageTotalCount": transitioning}}
	}
	resp := map[string]any{
		"registryId":          ecrRegistryId(),
		"repositoryName":      req.RepositoryName,
		"lifecyclePolicyText": preview.LifecyclePolicyText,
		"status":              "COMPLETE",
		"previewResults":      out,
		"summary":             summary,
	}
	if next != "" {
		resp["nextToken"] = next
	}
	sim.WriteJSON(w, http.StatusOK, resp)
}

type ecrImageIdentifier struct {
	ImageTag    string `json:"imageTag"`
	ImageDigest string `json:"imageDigest"`
}

func ecrPreviewEntryAdmitted(entry ECRLifecyclePreviewEntry, tagStatus string, ids []ecrImageIdentifier) bool {
	switch strings.ToUpper(tagStatus) {
	case "TAGGED":
		if len(entry.ImageTags) == 0 {
			return false
		}
	case "UNTAGGED":
		if len(entry.ImageTags) > 0 {
			return false
		}
	}
	if len(ids) == 0 {
		return true
	}
	return slices.ContainsFunc(ids, func(id ecrImageIdentifier) bool {
		return id.ImageDigest == entry.ImageDigest || (id.ImageTag != "" && slices.Contains(entry.ImageTags, id.ImageTag))
	})
}
