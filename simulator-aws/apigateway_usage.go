package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/listq"
)

// APIGWUsageExtension is the remaining quota UpdateUsage granted an API key
// on a UTC day; it holds until the plan's quota period ends. Used is the
// key's requests that day before the grant, which the grant replaces.
type APIGWUsageExtension struct {
	Day       string `json:"day"`
	Remaining int64  `json:"remaining"`
	Used      int64  `json:"used"`
}

// Keyed by `<usagePlanId>/<keyId>`.
var apigwUsageExtensions sim.Store[APIGWUsageExtension]

// APIGWUsageCount is the requests an API key made through a usage plan on a
// UTC day.
type APIGWUsageCount struct {
	Used int64 `json:"used"`
}

// Keyed by `<usagePlanId>/<keyId>/<day>`.
var apigwUsageCounts sim.Store[APIGWUsageCount]

func apigwForgetUsage(planKey string) {
	apigwUsageExtensions.Delete(planKey)
	for _, k := range apigwUsageCounts.ListPrefix(planKey + "/") {
		apigwUsageCounts.Delete(k.ID)
	}
}

func apigwUsedOn(planKey string, day time.Time) int64 {
	c, _ := apigwUsageCounts.Get(planKey + "/" + day.Format(apigwUsageDay))
	return c.Used
}

const apigwUsageDay = "2006-01-02"

func apigwQuotaPeriodStart(period string, day time.Time) time.Time {
	switch period {
	case "WEEK":
		return day.AddDate(0, 0, -((int(day.Weekday()) + 6) % 7))
	case "MONTH":
		return time.Date(day.Year(), day.Month(), 1, 0, 0, 0, 0, time.UTC)
	}
	return day
}

// apigwDailyUsage is one key's `[used, remaining]` log for each day from
// start to end.
func apigwDailyUsage(up APIGWUsagePlan, keyID string, start, end time.Time) [][]int64 {
	var out [][]int64
	for day := start; !day.After(end); day = day.AddDate(0, 0, 1) {
		out = append(out, []int64{apigwUsedOn(up.Id+"/"+keyID, day), apigwQuotaRemaining(up, keyID, day)})
	}
	return out
}

// apigwQuotaRemaining is what the key has left of the plan's quota at the end
// of day: the period's limit, less the offset in the plan's first period,
// less the key's requests since the period began or UpdateUsage last granted
// it a remainder.
func apigwQuotaRemaining(up APIGWUsagePlan, keyID string, day time.Time) int64 {
	var limit, offset int64
	period := ""
	if up.Quota != nil {
		limit, offset = int64(up.Quota.Limit), int64(up.Quota.Offset)
		period = up.Quota.Period
	}
	planKey := up.Id + "/" + keyID
	periodStart := apigwQuotaPeriodStart(period, day)
	remaining, from := limit, periodStart
	if up.Created != 0 && periodStart.Equal(apigwQuotaPeriodStart(period, time.Unix(up.Created, 0).UTC().Truncate(24*time.Hour))) {
		remaining = max(0, limit-offset)
	}
	if ext, ok := apigwUsageExtensions.Get(planKey); ok {
		if extDay, ok := apigwParseUsageDay(ext.Day); ok && !day.Before(extDay) && periodStart.Equal(apigwQuotaPeriodStart(period, extDay)) {
			remaining, from = ext.Remaining+ext.Used, extDay
		}
	}
	for d := from; !d.After(day); d = d.AddDate(0, 0, 1) {
		remaining -= apigwUsedOn(planKey, d)
	}
	return max(0, remaining)
}

func apigwParseUsageDay(s string) (time.Time, bool) {
	t, err := time.ParseInLocation(apigwUsageDay, s, time.UTC)
	return t, err == nil
}

func handleAPIGWGetUsage(w http.ResponseWriter, r *http.Request) {
	usagePlanId := sim.PathParam(r, "usagePlanId")
	up, ok := apigwUsagePlans.Get(usagePlanId)
	if !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid Usage Plan ID specified")
		return
	}
	q := r.URL.Query()
	startDate, endDate := q.Get("startDate"), q.Get("endDate")
	start, okStart := apigwParseUsageDay(startDate)
	end, okEnd := apigwParseUsageDay(endDate)
	if !okStart || !okEnd {
		AWSErrorf(w, "BadRequestException", http.StatusBadRequest, "Invalid date range specified: startDate and endDate take the form yyyy-MM-dd")
		return
	}
	if end.Before(start) {
		AWSErrorf(w, "BadRequestException", http.StatusBadRequest, "Invalid date range specified: endDate precedes startDate")
		return
	}
	var keyIDs []string
	for _, k := range apigwUsagePlanKeys.List() {
		if k.UsagePlanId == usagePlanId {
			keyIDs = append(keyIDs, k.Id)
		}
	}
	if keyID := q.Get("keyId"); keyID != "" {
		if _, ok := apigwUsagePlanKeys.Get(usagePlanId + "/" + keyID); !ok {
			AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid API Key identifier specified")
			return
		}
		keyIDs = []string{keyID}
	}
	limit := 0
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			AWSErrorf(w, "BadRequestException", http.StatusBadRequest, "Invalid limit specified")
			return
		}
		limit = n
	}
	id := func(s string) string { return s }
	page, next, err := listq.KeyPage(sortBy(keyIDs, id), id, q.Get("position"), limit, 25, 500)
	if err != nil {
		AWSErrorf(w, "BadRequestException", http.StatusBadRequest, "Invalid position specified")
		return
	}
	values := map[string][][]int64{}
	for _, keyID := range page {
		values[keyID] = apigwDailyUsage(up, keyID, start, end)
	}
	// The model names the map member `items` but its jsonName is `values`.
	out := map[string]any{
		"usagePlanId": usagePlanId,
		"startDate":   startDate,
		"endDate":     endDate,
		"values":      values,
	}
	if next != "" {
		out["position"] = next
	}
	sim.WriteJSON(w, http.StatusOK, out)
}

// UpdateUsage replaces `/remaining` alone, as the patch operations page
// lists, and answers with the key's usage for the day it changes.
func handleAPIGWUpdateUsage(w http.ResponseWriter, r *http.Request) {
	usagePlanId := sim.PathParam(r, "usagePlanId")
	keyId := sim.PathParam(r, "keyId")
	up, ok := apigwUsagePlans.Get(usagePlanId)
	if !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid Usage Plan ID specified")
		return
	}
	if _, ok := apigwUsagePlanKeys.Get(usagePlanId + "/" + keyId); !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid API Key identifier specified")
		return
	}
	ops, ok := apigwReadPatches(w, r)
	if !ok {
		return
	}
	today := time.Now().UTC().Truncate(24 * time.Hour)
	ext, extended := apigwUsageExtensions.Get(usagePlanId + "/" + keyId)
	for _, op := range ops {
		if op.Op != "replace" || strings.TrimPrefix(op.Path, "/") != "remaining" {
			AWSErrorf(w, "BadRequestException", http.StatusBadRequest, "Invalid patch path '%s' specified for op '%s'", op.Path, op.Op)
			return
		}
		n, err := strconv.ParseInt(op.Value, 10, 64)
		if err != nil || n < 0 {
			AWSErrorf(w, "BadRequestException", http.StatusBadRequest, "Invalid remaining quota specified: %s", op.Value)
			return
		}
		ext, extended = APIGWUsageExtension{Day: today.Format(apigwUsageDay), Remaining: n, Used: apigwUsedOn(usagePlanId+"/"+keyId, today)}, true
	}
	if extended {
		apigwUsageExtensions.Put(usagePlanId+"/"+keyId, ext)
	}
	day := today.Format(apigwUsageDay)
	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"usagePlanId": usagePlanId,
		"startDate":   day,
		"endDate":     day,
		"values":      map[string][][]int64{keyId: apigwDailyUsage(up, keyId, today, today)},
	})
}

// apigwPatchUsagePlan applies one UpdateUsagePlan patch operation as the API
// Gateway patch-operations table admits it. An API stage's segment keeps its
// `~1` escapes until the stage is found, because a method throttle's resource
// path is itself a slash-separated segment.
func apigwPatchUsagePlan(up *APIGWUsagePlan, op apigwPatchOp) string {
	segs := strings.Split(strings.TrimPrefix(op.Path, "/"), "/")
	switch segs[0] {
	case "name", "description":
		if len(segs) != 1 {
			return apigwUnsupportedPatch(op)
		}
		if segs[0] == "name" {
			return apigwPatchScalar(&up.Name, op)
		}
		return apigwPatchScalar(&up.Description, op)
	case "productCode":
		if len(segs) != 1 {
			return apigwUnsupportedPatch(op)
		}
		switch op.Op {
		case "add", "replace":
			up.ProductCode = op.Value
		case "remove":
			up.ProductCode = ""
		default:
			return apigwUnsupportedPatch(op)
		}
		return ""
	case "quota":
		return apigwPatchQuota(up, segs[1:], op)
	case "throttle":
		switch {
		case len(segs) == 1 && op.Op == "remove":
			up.Throttle = nil
			return ""
		case len(segs) == 2:
			if up.Throttle == nil {
				up.Throttle = &APIGWThrottleSettings{}
			}
			return apigwPatchLimit(up.Throttle, segs[1], op)
		}
	case "apiStages":
		return apigwPatchApiStages(up, segs[1:], op)
	}
	return apigwUnsupportedPatch(op)
}

func apigwPatchQuota(up *APIGWUsagePlan, rest []string, op apigwPatchOp) string {
	if len(rest) == 0 {
		if op.Op != "remove" {
			return apigwUnsupportedPatch(op)
		}
		up.Quota = nil
		return ""
	}
	if len(rest) != 1 || (op.Op != "add" && op.Op != "replace") {
		return apigwUnsupportedPatch(op)
	}
	q := APIGWQuotaSettings{}
	if up.Quota != nil {
		q = *up.Quota
	}
	switch rest[0] {
	case "limit", "offset":
		n, err := strconv.Atoi(op.Value)
		if err != nil {
			return fmt.Sprintf("Invalid value '%s' for %s", op.Value, op.Path)
		}
		if rest[0] == "limit" {
			q.Limit = n
		} else {
			q.Offset = n
		}
	case "period":
		if !slices.Contains([]string{"DAY", "WEEK", "MONTH"}, op.Value) {
			return fmt.Sprintf("Invalid value '%s' for %s", op.Value, op.Path)
		}
		q.Period = op.Value
	default:
		return apigwUnsupportedPatch(op)
	}
	up.Quota = &q
	return ""
}

// apigwPatchLimit adds or replaces one member of a throttle setting.
func apigwPatchLimit(t *APIGWThrottleSettings, member string, op apigwPatchOp) string {
	if op.Op != "add" && op.Op != "replace" {
		return apigwUnsupportedPatch(op)
	}
	switch member {
	case "rateLimit":
		f, err := strconv.ParseFloat(op.Value, 64)
		if err != nil {
			return fmt.Sprintf("Invalid value '%s' for %s", op.Value, op.Path)
		}
		t.RateLimit = f
	case "burstLimit":
		n, err := strconv.Atoi(op.Value)
		if err != nil {
			return fmt.Sprintf("Invalid value '%s' for %s", op.Value, op.Path)
		}
		t.BurstLimit = n
	default:
		return apigwUnsupportedPatch(op)
	}
	return ""
}

// apigwPatchUsagePlanStages applies one UpdateUsagePlan patch operation,
// answering the removal of a stage the plan lacks with a NotFoundException.
func apigwPatchUsagePlanStages(up *APIGWUsagePlan, op apigwPatchOp) *apigwRefusal {
	if op.Path == "/apiStages" && op.Op == "remove" {
		apiID, stage, ok := strings.Cut(op.Value, ":")
		if !ok || apiID == "" || stage == "" {
			return &apigwRefusal{Code: "BadRequestException", Status: http.StatusBadRequest, Message: "Invalid API Stage specified"}
		}
		if !slices.ContainsFunc(up.ApiStages, func(s APIGWApiStage) bool { return s.ApiId == apiID && s.Stage == stage }) {
			return &apigwRefusal{Code: "NotFoundException", Status: http.StatusNotFound,
				Message: fmt.Sprintf("Invalid API Stage {api: %s, stage: %s} specified for usageplan %s", apiID, stage, up.Id)}
		}
	}
	if msg := apigwPatchUsagePlan(up, op); msg != "" {
		return &apigwRefusal{Code: "BadRequestException", Status: http.StatusBadRequest, Message: msg}
	}
	return nil
}

// apigwPatchApiStages adds or removes an `apiId:stageName` stage, or changes
// the method throttles of one: a method throttle's key is its resource path
// and HTTP method, `/pets/GET`.
func apigwPatchApiStages(up *APIGWUsagePlan, rest []string, op apigwPatchOp) string {
	if len(rest) == 0 {
		apiID, stage, ok := strings.Cut(op.Value, ":")
		if !ok || apiID == "" || stage == "" {
			return fmt.Sprintf("Invalid value '%s' for %s", op.Value, op.Path)
		}
		i := slices.IndexFunc(up.ApiStages, func(s APIGWApiStage) bool { return s.ApiId == apiID && s.Stage == stage })
		switch {
		case op.Op == "add" && i < 0:
			up.ApiStages = append(up.ApiStages, APIGWApiStage{ApiId: apiID, Stage: stage})
		case op.Op == "remove" && i >= 0:
			up.ApiStages = slices.Delete(up.ApiStages, i, i+1)
		case op.Op != "add" && op.Op != "remove":
			return apigwUnsupportedPatch(op)
		}
		return ""
	}
	apiID, stage, _ := strings.Cut(apigwPatchSegment(rest[0]), ":")
	i := slices.IndexFunc(up.ApiStages, func(s APIGWApiStage) bool { return s.ApiId == apiID && s.Stage == stage })
	if i < 0 || len(rest) < 2 || rest[1] != "throttle" {
		return apigwUnsupportedPatch(op)
	}
	s := &up.ApiStages[i]
	switch len(rest) {
	case 2:
		switch op.Op {
		case "add", "replace":
			var m map[string]APIGWThrottleSettings
			if err := json.Unmarshal([]byte(op.Value), &m); err != nil {
				return fmt.Sprintf("Invalid value '%s' for %s", op.Value, op.Path)
			}
			s.Throttle = m
		case "remove":
			s.Throttle = nil
		default:
			return apigwUnsupportedPatch(op)
		}
		return ""
	}
	// The method's resource path may arrive escaped (`~1pets/GET`) or as
	// the Terraform provider sends it, raw (`/pets/GET`), so read the
	// method key from the end: an optional limit, the HTTP method, then the
	// resource path.
	tail, member := rest[2:], ""
	if last := tail[len(tail)-1]; last == "rateLimit" || last == "burstLimit" {
		tail, member = tail[:len(tail)-1], last
	}
	if len(tail) < 2 {
		return apigwUnsupportedPatch(op)
	}
	key := apigwPatchSegment(strings.Join(tail, "/"))
	if member == "" {
		if op.Op != "remove" {
			return apigwUnsupportedPatch(op)
		}
		delete(s.Throttle, key)
		if len(s.Throttle) == 0 {
			s.Throttle = nil
		}
		return ""
	}
	t := s.Throttle[key]
	if msg := apigwPatchLimit(&t, member, op); msg != "" {
		return msg
	}
	if s.Throttle == nil {
		s.Throttle = map[string]APIGWThrottleSettings{}
	}
	s.Throttle[key] = t
	return ""
}
