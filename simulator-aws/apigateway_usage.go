package main

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/listq"
)

// APIGWUsageExtension is the remaining quota UpdateUsage granted an API key
// on a UTC day; it holds until the plan's quota period ends.
type APIGWUsageExtension struct {
	Day       string `json:"day"`
	Remaining int64  `json:"remaining"`
}

// Keyed by `<usagePlanId>/<keyId>`.
var apigwUsageExtensions sim.Store[APIGWUsageExtension]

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
// start to end. Nothing answers at the execute-api hosts, so no request
// counts against a quota and every day's use is zero.
func apigwDailyUsage(up APIGWUsagePlan, keyID string, start, end time.Time) [][]int64 {
	var limit int64
	period := ""
	if up.Quota != nil {
		limit = int64(up.Quota.Limit)
		period = up.Quota.Period
	}
	ext, extended := apigwUsageExtensions.Get(up.Id + "/" + keyID)
	var extDay time.Time
	if extended {
		extDay, extended = apigwParseUsageDay(ext.Day)
	}
	var out [][]int64
	for day := start; !day.After(end); day = day.AddDate(0, 0, 1) {
		remaining := limit
		if extended && !day.Before(extDay) && apigwQuotaPeriodStart(period, day).Equal(apigwQuotaPeriodStart(period, extDay)) {
			remaining = ext.Remaining
		}
		out = append(out, []int64{0, remaining})
	}
	return out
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
		ext, extended = APIGWUsageExtension{Day: today.Format(apigwUsageDay), Remaining: n}, true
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
