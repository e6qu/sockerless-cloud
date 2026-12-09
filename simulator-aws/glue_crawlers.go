package main

import (
	"encoding/json"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/cron"
)

// glueCrawlerInput is the crawler a CreateCrawler or UpdateCrawler request
// describes.
type glueCrawlerInput struct {
	Name                         string                  `json:"Name"`
	Role                         string                  `json:"Role"`
	Targets                      map[string]any          `json:"Targets"`
	DatabaseName                 *string                 `json:"DatabaseName"`
	Description                  *string                 `json:"Description"`
	Classifiers                  []string                `json:"Classifiers"`
	TablePrefix                  *string                 `json:"TablePrefix"`
	Schedule                     *string                 `json:"Schedule"`
	RecrawlPolicy                *GlueRecrawlPolicy      `json:"RecrawlPolicy"`
	SchemaChangePolicy           *GlueSchemaChangePolicy `json:"SchemaChangePolicy"`
	LineageConfiguration         map[string]any          `json:"LineageConfiguration"`
	Configuration                *string                 `json:"Configuration"`
	CrawlerSecurityConfiguration *string                 `json:"CrawlerSecurityConfiguration"`
	LakeFormationConfiguration   map[string]any          `json:"LakeFormationConfiguration"`
	Tags                         map[string]string       `json:"Tags"`
}

// apply lays the request's members over the crawler; a member the request
// leaves out keeps its value.
func (in glueCrawlerInput) apply(c *GlueCrawler) {
	if in.Role != "" {
		c.Role = in.Role
	}
	if in.Targets != nil {
		c.Targets = in.Targets
	}
	set := func(dst *string, src *string) {
		if src != nil {
			*dst = *src
		}
	}
	set(&c.DatabaseName, in.DatabaseName)
	set(&c.Description, in.Description)
	set(&c.TablePrefix, in.TablePrefix)
	set(&c.Configuration, in.Configuration)
	set(&c.CrawlerSecurityConfiguration, in.CrawlerSecurityConfiguration)
	if in.Classifiers != nil {
		c.Classifiers = in.Classifiers
	}
	if in.Schedule != nil {
		c.Schedule = nil
		if *in.Schedule != "" {
			c.Schedule = &GlueSchedule{ScheduleExpression: *in.Schedule, State: "SCHEDULED"}
		}
	}
	if p := in.SchemaChangePolicy; p != nil {
		if p.UpdateBehavior != "" {
			c.SchemaChangePolicy.UpdateBehavior = p.UpdateBehavior
		}
		if p.DeleteBehavior != "" {
			c.SchemaChangePolicy.DeleteBehavior = p.DeleteBehavior
		}
	}
	if p := in.RecrawlPolicy; p != nil && p.RecrawlBehavior != "" {
		c.RecrawlPolicy.RecrawlBehavior = p.RecrawlBehavior
	}
	if in.LineageConfiguration != nil {
		c.LineageConfiguration = in.LineageConfiguration
	}
	if in.LakeFormationConfiguration != nil {
		lf := map[string]any{"UseLakeFormationCredentials": false, "AccountId": ""}
		for k, v := range in.LakeFormationConfiguration {
			lf[k] = v
		}
		c.LakeFormationConfiguration = lf
	}
}

// glueNewCrawler holds the defaults GetCrawler reports for the policies a
// CreateCrawler request leaves out.
func glueNewCrawler(name string) GlueCrawler {
	now := glueEpochNow()
	return GlueCrawler{
		Name:                       name,
		State:                      "READY",
		CreationTime:               now,
		LastUpdated:                now,
		Version:                    1,
		SchemaChangePolicy:         &GlueSchemaChangePolicy{UpdateBehavior: "UPDATE_IN_DATABASE", DeleteBehavior: "DEPRECATE_IN_DATABASE"},
		RecrawlPolicy:              &GlueRecrawlPolicy{RecrawlBehavior: "CRAWL_EVERYTHING"},
		LineageConfiguration:       map[string]any{"CrawlerLineageSettings": "DISABLE"},
		LakeFormationConfiguration: map[string]any{"UseLakeFormationCredentials": false, "AccountId": ""},
	}
}

// glueCrawlerRefusal checks the members the model bounds and the vendored
// pages constrain.
func glueCrawlerRefusal(c GlueCrawler) string {
	if c.Schedule != nil {
		if _, err := glueParseSchedule(c.Schedule.ScheduleExpression); err != nil {
			return err.Error()
		}
	}
	if _, err := glueParseCrawlerConfiguration(c.Configuration); err != nil {
		return err.Error()
	}
	if !slices.Contains([]string{"LOG", "UPDATE_IN_DATABASE"}, c.SchemaChangePolicy.UpdateBehavior) {
		return "UpdateBehavior " + c.SchemaChangePolicy.UpdateBehavior + " is not LOG or UPDATE_IN_DATABASE"
	}
	if !slices.Contains([]string{"LOG", "DELETE_FROM_DATABASE", "DEPRECATE_IN_DATABASE"}, c.SchemaChangePolicy.DeleteBehavior) {
		return "DeleteBehavior " + c.SchemaChangePolicy.DeleteBehavior + " is not LOG, DELETE_FROM_DATABASE or DEPRECATE_IN_DATABASE"
	}
	switch c.RecrawlPolicy.RecrawlBehavior {
	case "CRAWL_EVERYTHING", "CRAWL_EVENT_MODE":
	case "CRAWL_NEW_FOLDERS_ONLY":
		if c.SchemaChangePolicy.UpdateBehavior != "LOG" || c.SchemaChangePolicy.DeleteBehavior != "LOG" {
			return "The SchemaChangePolicy for \"Crawl new folders only\" Amazon S3 target can have only LOG DeleteBehavior value and LOG UpdateBehavior value."
		}
	default:
		return "RecrawlBehavior " + c.RecrawlPolicy.RecrawlBehavior + " is not CRAWL_EVERYTHING, CRAWL_NEW_FOLDERS_ONLY or CRAWL_EVENT_MODE"
	}
	return ""
}

func handleGlueCreateCrawler(w http.ResponseWriter, r *http.Request) {
	var req glueCrawlerInput
	if err := sim.ReadJSON(r, &req); err != nil {
		glueWriteError(w, "InvalidInputException", "invalid JSON")
		return
	}
	if req.Name == "" {
		glueWriteError(w, "InvalidInputException", "Name is required")
		return
	}

	glueMu.Lock()
	defer glueMu.Unlock()

	if _, ok := glueCrawlers.Get(req.Name); ok {
		glueWriteError(w, "AlreadyExistsException", "Crawler already exists: "+req.Name)
		return
	}
	if glueRefusesRole(w, req.Role, "crawler/"+req.Name, glueCrawlerRoleRefusal) {
		return
	}
	crawler := glueNewCrawler(req.Name)
	req.apply(&crawler)
	crawler.Tags = req.Tags
	if msg := glueCrawlerRefusal(crawler); msg != "" {
		glueWriteError(w, "InvalidInputException", msg)
		return
	}
	glueCrawlers.Put(req.Name, crawler)
	glueWriteJSON(w, http.StatusOK, map[string]any{})
}

func handleGlueUpdateCrawler(w http.ResponseWriter, r *http.Request) {
	var req glueCrawlerInput
	if err := sim.ReadJSON(r, &req); err != nil {
		glueWriteError(w, "InvalidInputException", "invalid JSON")
		return
	}

	glueMu.Lock()
	defer glueMu.Unlock()

	crawler, ok := glueCrawlers.Get(req.Name)
	if !ok {
		glueWriteError(w, "EntityNotFoundException", "Crawler not found: "+req.Name)
		return
	}
	if crawler.State != "READY" {
		glueWriteError(w, "CrawlerRunningException", "Crawler is running: "+req.Name)
		return
	}
	if req.Role != "" && glueRefusesRole(w, req.Role, "crawler/"+req.Name, glueCrawlerRoleRefusal) {
		return
	}
	updated := crawler
	defaults := glueNewCrawler(req.Name)
	schema, recrawl := *defaults.SchemaChangePolicy, *defaults.RecrawlPolicy
	if crawler.SchemaChangePolicy != nil {
		schema = *crawler.SchemaChangePolicy
	}
	if crawler.RecrawlPolicy != nil {
		recrawl = *crawler.RecrawlPolicy
	}
	updated.SchemaChangePolicy, updated.RecrawlPolicy = &schema, &recrawl
	req.apply(&updated)
	if msg := glueCrawlerRefusal(updated); msg != "" {
		glueWriteError(w, "InvalidInputException", msg)
		return
	}
	updated.LastUpdated = glueEpochNow()
	updated.Version++
	glueCrawlers.Put(req.Name, updated)
	glueWriteJSON(w, http.StatusOK, map[string]any{})
}

// glueCrawlerWire is the Crawler structure: the stored crawler without its
// tags, which GetTags carries, or the crawl it tracks.
type glueCrawlerWire struct {
	GlueCrawler
}

func (c glueCrawlerWire) MarshalJSON() ([]byte, error) {
	b, err := json.Marshal(glueCrawlerWithElapsed(c.GlueCrawler))
	if err != nil {
		return nil, err
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	delete(m, "Tags")
	delete(m, "currentCrawl")
	delete(m, "currentCrawlStart")
	return json.Marshal(m)
}

func handleGlueGetCrawler(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"Name"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		glueWriteError(w, "InvalidInputException", "invalid JSON")
		return
	}
	crawler, ok := glueCrawlers.Get(req.Name)
	if !ok {
		glueWriteError(w, "EntityNotFoundException", "Crawler not found: "+req.Name)
		return
	}
	glueWriteJSON(w, http.StatusOK, map[string]any{"Crawler": glueCrawlerWire{crawler}})
}

func handleGlueGetCrawlers(w http.ResponseWriter, r *http.Request) {
	gluePage(w, r, glueCrawlers.List, func(it GlueCrawler) string { return it.Name }, func(it GlueCrawler) any { return glueCrawlerWire{it} }, "Crawlers", 25)
}

func handleGlueListCrawlers(w http.ResponseWriter, r *http.Request) {
	glueListNames(w, r, glueCrawlers, func(it GlueCrawler) string { return it.Name }, "CrawlerNames", 25)
}

func handleGlueDeleteCrawler(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"Name"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		glueWriteError(w, "InvalidInputException", "invalid JSON")
		return
	}

	glueMu.Lock()
	defer glueMu.Unlock()

	crawler, ok := glueCrawlers.Get(req.Name)
	if !ok {
		glueWriteError(w, "EntityNotFoundException", "Crawler not found: "+req.Name)
		return
	}
	if crawler.State != "READY" {
		glueWriteError(w, "CrawlerRunningException", "Cannot delete crawler while running: "+req.Name)
		return
	}
	glueCrawlers.Delete(req.Name)
	for _, kv := range glueCrawls.ListPrefix(req.Name + "/") {
		glueCrawls.Delete(kv.ID)
	}
	glueWriteJSON(w, http.StatusOK, map[string]any{})
}

func handleGlueStartCrawler(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"Name"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		glueWriteError(w, "InvalidInputException", "invalid JSON")
		return
	}

	glueMu.Lock()
	defer glueMu.Unlock()

	if _, code, message := glueStartCrawlLocked(req.Name); code != "" {
		glueWriteError(w, code, message)
		return
	}
	glueWriteJSON(w, http.StatusOK, map[string]any{})
}

func handleGlueStopCrawler(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"Name"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		glueWriteError(w, "InvalidInputException", "invalid JSON")
		return
	}

	glueMu.Lock()
	defer glueMu.Unlock()

	if code, message := glueStopCrawlLocked(req.Name); code != "" {
		glueWriteError(w, code, message)
		return
	}
	glueWriteJSON(w, http.StatusOK, map[string]any{})
}

func startGlueScheduledCrawlers(srv *sim.Server) {
	records := sim.MakeStore[cron.Record](srv.DB(), "glue_crawler_schedule_runs")
	cron.NewTicker(records, glueScheduledCrawlerEntries).Start(srv, "AWS Glue crawler schedules", time.Second)
}

// glueScheduledCrawlerEntries schedules each crawler whose schedule is
// SCHEDULED. A crawl already running when the schedule comes due is not
// started again.
func glueScheduledCrawlerEntries() []cron.Entry {
	var entries []cron.Entry
	for _, crawler := range glueCrawlers.List() {
		if crawler.Schedule == nil || crawler.Schedule.State != "SCHEDULED" {
			continue
		}
		schedule, err := glueParseSchedule(crawler.Schedule.ScheduleExpression)
		if err != nil {
			continue
		}
		name := crawler.Name
		entries = append(entries, cron.Entry{
			Key:  name,
			Spec: strconv.FormatFloat(crawler.CreationTime, 'f', -1, 64) + "|" + crawler.Schedule.ScheduleExpression,
			Next: schedule.Next,
			Fire: func(time.Time) {
				glueMu.Lock()
				defer glueMu.Unlock()
				glueStartCrawlLocked(name)
			},
		})
	}
	return entries
}

func handleGlueGetCrawlerMetrics(w http.ResponseWriter, r *http.Request) {
	var req struct {
		CrawlerNameList []string `json:"CrawlerNameList"`
		NextToken       string   `json:"NextToken"`
		MaxResults      *int     `json:"MaxResults"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		glueWriteError(w, "InvalidInputException", "invalid JSON")
		return
	}
	names := req.CrawlerNameList
	if len(names) == 0 {
		for _, c := range glueCrawlers.List() {
			names = append(names, c.Name)
		}
	}
	var metrics []map[string]any
	for _, name := range names {
		crawler, ok := glueCrawlers.Get(name)
		if !ok {
			continue
		}
		metrics = append(metrics, glueCrawlerMetrics(crawler))
	}
	page, nextTok, pageOK := awsNamedOrKeyPage(w, glueBadToken, metrics, len(req.CrawlerNameList) > 0, awsFieldKey("CrawlerName"), req.NextToken, derefIntDefault(req.MaxResults, 0), 100)
	if !pageOK {
		return
	}
	resp := map[string]any{"CrawlerMetricsList": page}
	if nextTok != "" {
		resp["NextToken"] = nextTok
	}
	glueWriteJSON(w, http.StatusOK, resp)
}

// glueCrawlerMetrics reads the crawler's completed crawls: the last one's
// runtime and table counts, and the median runtime of all of them. A crawl in
// progress has no estimate of the time it has left.
func glueCrawlerMetrics(crawler GlueCrawler) map[string]any {
	m := map[string]any{
		"CrawlerName": crawler.Name, "TimeLeftSeconds": 0, "StillEstimating": crawler.State != "READY",
		"LastRuntimeSeconds": 0.0, "MedianRuntimeSeconds": 0.0, "TablesCreated": 0, "TablesUpdated": 0, "TablesDeleted": 0,
	}
	var runtimes []float64
	for _, rec := range glueCrawlsOf(crawler.Name) {
		if rec.EndTime == 0 {
			continue
		}
		if len(runtimes) == 0 {
			m["LastRuntimeSeconds"] = rec.EndTime - rec.StartTime
			m["TablesCreated"], m["TablesUpdated"], m["TablesDeleted"] = rec.TablesCreated, rec.TablesUpdated, rec.TablesDeleted
		}
		runtimes = append(runtimes, rec.EndTime-rec.StartTime)
	}
	if n := len(runtimes); n > 0 {
		sort.Float64s(runtimes)
		median := runtimes[n/2]
		if n%2 == 0 {
			median = (runtimes[n/2-1] + runtimes[n/2]) / 2
		}
		m["MedianRuntimeSeconds"] = median
	}
	return m
}

type glueCrawlsFilter struct {
	FieldName      string `json:"FieldName"`
	FilterOperator string `json:"FilterOperator"`
	FieldValue     string `json:"FieldValue"`
}

func handleGlueListCrawls(w http.ResponseWriter, r *http.Request) {
	var req struct {
		CrawlerName string             `json:"CrawlerName"`
		Filters     []glueCrawlsFilter `json:"Filters"`
		NextToken   string             `json:"NextToken"`
		MaxResults  *int               `json:"MaxResults"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		glueWriteError(w, "InvalidInputException", "invalid JSON")
		return
	}
	if req.CrawlerName == "" {
		glueWriteError(w, "InvalidInputException", "CrawlerName is required")
		return
	}
	if _, ok := glueCrawlers.Get(req.CrawlerName); !ok {
		glueWriteError(w, "EntityNotFoundException", "Crawler not found: "+req.CrawlerName)
		return
	}
	var crawls []map[string]any
	for _, rec := range glueCrawlsOf(req.CrawlerName) {
		keep, err := glueCrawlMatches(rec, req.Filters)
		if err != nil {
			glueWriteError(w, "InvalidInputException", err.Error())
			return
		}
		if keep {
			crawls = append(crawls, glueCrawlHistory(rec))
		}
	}
	page, nextTok, pageOK := awsSeqPage(w, glueBadToken, crawls, false, req.NextToken, derefIntDefault(req.MaxResults, 0), 20)
	if !pageOK {
		return
	}
	resp := map[string]any{"Crawls": page}
	if nextTok != "" {
		resp["NextToken"] = nextTok
	}
	glueWriteJSON(w, http.StatusOK, resp)
}

// glueCrawlMatches applies ListCrawls filters: every filter must hold. Times
// compare as epoch milliseconds or RFC 3339 timestamps.
func glueCrawlMatches(rec GlueCrawlRecord, filters []glueCrawlsFilter) (bool, error) {
	for _, f := range filters {
		var cmp int
		switch f.FieldName {
		case "CRAWL_ID":
			cmp = glueCompareStrings(rec.CrawlId, f.FieldValue)
		case "STATE":
			cmp = glueCompareStrings(rec.State, f.FieldValue)
		case "START_TIME", "END_TIME":
			at, err := glueFilterTime(f.FieldValue)
			if err != nil {
				return false, err
			}
			value := rec.StartTime
			if f.FieldName == "END_TIME" {
				value = rec.EndTime
			}
			cmp = glueCompareFloats(value, at)
		case "DPU_HOUR":
			want, err := strconv.ParseFloat(f.FieldValue, 64)
			if err != nil {
				return false, err
			}
			cmp = glueCompareFloats(0, want)
		default:
			return false, &glueCrawlCallError{code: "InvalidInputException", message: "FieldName " + f.FieldName + " is not valid"}
		}
		ok := map[string]bool{"EQ": cmp == 0, "NE": cmp != 0, "GT": cmp > 0, "GE": cmp >= 0, "LT": cmp < 0, "LE": cmp <= 0}
		held, known := ok[f.FilterOperator]
		if !known {
			return false, &glueCrawlCallError{code: "InvalidInputException", message: "FilterOperator " + f.FilterOperator + " is not valid"}
		}
		if !held {
			return false, nil
		}
	}
	return true, nil
}

func glueFilterTime(v string) (float64, error) {
	if ms, err := strconv.ParseInt(v, 10, 64); err == nil {
		return float64(ms) / 1000, nil
	}
	t, err := time.Parse(time.RFC3339, v)
	if err != nil {
		return 0, err
	}
	return float64(t.UnixNano()) / 1e9, nil
}

func glueCompareStrings(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

func glueCompareFloats(a, b float64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}
