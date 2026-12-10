package main

import (
	"encoding/json"
	"log"
	"net/http"
	"strings"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/google/uuid"
)

func handleGlueCreateTrigger(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name            string            `json:"Name"`
		WorkflowName    string            `json:"WorkflowName"`
		Type            string            `json:"Type"`
		Schedule        string            `json:"Schedule"`
		Predicate       map[string]any    `json:"Predicate"`
		Actions         []map[string]any  `json:"Actions"`
		Description     string            `json:"Description"`
		StartOnCreation bool              `json:"StartOnCreation"`
		Tags            map[string]string `json:"Tags"`

		EventBatchingCondition *GlueEventBatchingCondition `json:"EventBatchingCondition"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		glueWriteError(w, "InvalidInputException", "invalid JSON")
		return
	}
	if req.Name == "" {
		glueWriteError(w, "InvalidInputException", "Name is required")
		return
	}
	if req.Type == "" {
		glueWriteError(w, "InvalidInputException", "Type is required")
		return
	}
	if req.Type == "SCHEDULED" && req.Schedule == "" {
		glueWriteError(w, "InvalidInputException", "Schedule is required for SCHEDULED triggers")
		return
	}
	if req.Schedule != "" {
		if _, err := glueParseSchedule(req.Schedule); err != nil {
			glueWriteError(w, "InvalidInputException", err.Error())
			return
		}
	}
	if problem := glueCheckEventBatchingCondition(req.EventBatchingCondition); problem != "" {
		glueWriteError(w, "InvalidInputException", problem)
		return
	}

	glueMu.Lock()
	defer glueMu.Unlock()

	if _, ok := glueTriggers.Get(req.Name); ok {
		glueWriteError(w, "AlreadyExistsException", "Trigger already exists: "+req.Name)
		return
	}
	state := "CREATED"
	if req.StartOnCreation {
		if req.Type == "ON_DEMAND" {
			glueWriteError(w, "InvalidInputException", "StartOnCreation is not supported for ON_DEMAND triggers")
			return
		}
		state = "ACTIVATED"
	}
	trigger := GlueTrigger{
		ID:           strings.ReplaceAll(uuid.New().String(), "-", ""),
		Name:         req.Name,
		WorkflowName: req.WorkflowName,
		Type:         req.Type,
		State:        state,
		Description:  req.Description,
		Schedule:     req.Schedule,
		Actions:      req.Actions,
		Predicate:    req.Predicate,
		Tags:         req.Tags,

		EventBatchingCondition: req.EventBatchingCondition,
	}
	glueTriggers.Put(req.Name, trigger)
	glueWriteJSON(w, http.StatusOK, map[string]any{"Name": req.Name})
}

// Drop the persistence-only Tags member: the Trigger structure has none (tags ride GetTags).
type glueTriggerWire struct {
	GlueTrigger
}

func (t glueTriggerWire) MarshalJSON() ([]byte, error) {
	b, err := json.Marshal(t.GlueTrigger)
	if err != nil {
		return nil, err
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	delete(m, "Tags")
	return json.Marshal(m)
}

func handleGlueGetTrigger(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"Name"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		glueWriteError(w, "InvalidInputException", "invalid JSON")
		return
	}
	trigger, ok := glueTriggers.Get(req.Name)
	if !ok {
		glueWriteError(w, "EntityNotFoundException", "Trigger not found: "+req.Name)
		return
	}
	glueWriteJSON(w, http.StatusOK, map[string]any{"Trigger": glueTriggerWire{trigger}})
}

func handleGlueGetTriggers(w http.ResponseWriter, r *http.Request) {
	var req struct {
		NextToken        string `json:"NextToken"`
		DependentJobName string `json:"DependentJobName"`
		MaxResults       *int   `json:"MaxResults"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		glueWriteError(w, "InvalidInputException", "invalid JSON")
		return
	}

	all := glueTriggers.List()
	maxR := 0
	if req.MaxResults != nil {
		maxR = *req.MaxResults
	}
	page, nextTok, pageOK := awsKeyPage(w, glueBadToken, all, func(it GlueTrigger) string { return it.Name }, req.NextToken, maxR, 25)
	if !pageOK {
		return
	}
	triggers := make([]glueTriggerWire, 0, len(page))
	for _, t := range page {
		triggers = append(triggers, glueTriggerWire{t})
	}
	resp := map[string]any{"Triggers": triggers}
	if nextTok != "" {
		resp["NextToken"] = nextTok
	}
	glueWriteJSON(w, http.StatusOK, resp)
}

func handleGlueDeleteTrigger(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"Name"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		glueWriteError(w, "InvalidInputException", "invalid JSON")
		return
	}

	glueMu.Lock()
	defer glueMu.Unlock()

	glueTriggers.Delete(req.Name)
	glueDropEventBatch(req.Name)
	glueWriteJSON(w, http.StatusOK, map[string]any{"Name": req.Name})
}

// handleGlueStartTrigger fires an ON_DEMAND trigger's actions at once and
// leaves the trigger CREATED; it activates any other trigger.
func handleGlueStartTrigger(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"Name"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		glueWriteError(w, "InvalidInputException", "invalid JSON")
		return
	}

	glueMu.Lock()
	defer glueMu.Unlock()

	trigger, ok := glueTriggers.Get(req.Name)
	if !ok {
		glueWriteError(w, "EntityNotFoundException", "Trigger not found: "+req.Name)
		return
	}
	if trigger.Type != "ON_DEMAND" {
		trigger.State = "ACTIVATED"
		glueTriggers.Put(req.Name, trigger)
		glueWriteJSON(w, http.StatusOK, map[string]any{"Name": req.Name})
		return
	}
	actions, err := glueTriggerActions(trigger)
	if err != nil {
		glueWriteError(w, "InvalidInputException", err.Error())
		return
	}
	for _, a := range actions {
		if code, message := glueCheckTriggerAction(a); code != "" {
			glueWriteError(w, code, message)
			return
		}
	}
	for _, a := range actions {
		glueStartTriggerAction(trigger.Name, a, nil)
	}
	glueWriteJSON(w, http.StatusOK, map[string]any{"Name": req.Name})
}

type glueTriggerAction struct {
	JobName     string            `json:"JobName"`
	CrawlerName string            `json:"CrawlerName"`
	Arguments   map[string]string `json:"Arguments"`
	Timeout     *int              `json:"Timeout"`
}

type gluePredicate struct {
	Logical    string          `json:"Logical"`
	Conditions []glueCondition `json:"Conditions"`
}

func glueTriggerActions(trigger GlueTrigger) ([]glueTriggerAction, error) {
	var actions []glueTriggerAction
	return actions, glueRecode(trigger.Actions, &actions)
}

func glueRecode(from, to any) error {
	b, err := json.Marshal(from)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, to)
}

// glueCheckTriggerAction refuses an action StartJobRun or StartCrawler would
// refuse. The caller holds glueMu.
func glueCheckTriggerAction(a glueTriggerAction) (string, string) {
	if a.JobName != "" {
		job, ok := glueJobs.Get(a.JobName)
		if !ok {
			return "EntityNotFoundException", "Job not found: " + a.JobName
		}
		if _, err := gluePythonScriptLocation(job); err != nil {
			return "InvalidInputException", err.Error()
		}
		return "", ""
	}
	crawler, ok := glueCrawlers.Get(a.CrawlerName)
	if !ok {
		return "EntityNotFoundException", "Crawler not found: " + a.CrawlerName
	}
	if crawler.State != "READY" {
		return "CrawlerRunningException", "Crawler is already running: " + a.CrawlerName
	}
	return "", ""
}

// glueStartTriggerAction starts an action's job run or crawl as the trigger's,
// with extra laid over the action's arguments, and answers the job run's key
// or the crawl's; it answers false for an action it skips. The caller holds
// glueMu.
func glueStartTriggerAction(trigger string, a glueTriggerAction, extra map[string]string) (string, bool) {
	if code, message := glueCheckTriggerAction(a); code != "" {
		log.Printf("glue: trigger %s skips an action: %s: %s", trigger, code, message)
		return "", false
	}
	if a.JobName != "" {
		args := a.Arguments
		if len(extra) > 0 {
			args = glueRunArguments(a.Arguments, extra)
		}
		runID, code, message := glueStartJobRunLocked(a.JobName, args, a.Timeout, trigger)
		if code != "" {
			log.Printf("glue: trigger %s skips an action: %s: %s", trigger, code, message)
			return "", false
		}
		return a.JobName + "/" + runID, true
	}
	crawlID, code, message := glueStartCrawlLocked(a.CrawlerName)
	if code != "" {
		log.Printf("glue: trigger %s skips an action: %s: %s", trigger, code, message)
		return "", false
	}
	key := glueCrawlKey(a.CrawlerName, crawlID)
	if rec, ok := glueCrawls.Get(key); ok {
		rec.Trigger = trigger
		glueCrawls.Put(key, rec)
	}
	return key, true
}

// glueCondition is a job run's or a crawl's end, or a trigger condition
// waiting on one.
type glueCondition struct {
	JobName     string `json:"JobName"`
	State       string `json:"State"`
	CrawlerName string `json:"CrawlerName"`
	CrawlState  string `json:"CrawlState"`
}

func (c glueCondition) matches(ended glueCondition) bool {
	if c.JobName != "" {
		return c.JobName == ended.JobName && c.State == ended.State
	}
	return c.CrawlerName != "" && c.CrawlerName == ended.CrawlerName && c.CrawlState == ended.CrawlState
}

// glueFireConditionalTriggersLocked fires each activated CONDITIONAL trigger
// outside a workflow that watches the job run or crawl that ended. The
// caller passes only a run or crawl a trigger started: AWS Glue starts
// dependent jobs and crawlers only for those. An ANY
// predicate fires on one met condition; an AND predicate fires when the
// latest completed run of every watched job, and the latest completed crawl
// of every watched crawler, is in its condition's state. The caller holds
// glueMu.
func glueFireConditionalTriggersLocked(ended glueCondition) {
	for _, trigger := range glueTriggers.List() {
		if trigger.Type != "CONDITIONAL" || trigger.State != "ACTIVATED" || trigger.WorkflowName != "" {
			continue
		}
		var predicate gluePredicate
		if err := glueRecode(trigger.Predicate, &predicate); err != nil {
			log.Printf("glue: trigger %s has an unreadable predicate: %v", trigger.Name, err)
			continue
		}
		met, fired := 0, false
		for _, c := range predicate.Conditions {
			if c.matches(ended) {
				fired = true
			}
			if c.JobName != "" && glueLatestRunState(c.JobName, ended) == c.State ||
				c.CrawlerName != "" && glueLatestCrawlState(c.CrawlerName, ended) == c.CrawlState {
				met++
			}
		}
		if !fired || (predicate.Logical != "ANY" && met < len(predicate.Conditions)) {
			continue
		}
		actions, err := glueTriggerActions(trigger)
		if err != nil {
			log.Printf("glue: trigger %s has unreadable actions: %v", trigger.Name, err)
			continue
		}
		for _, a := range actions {
			glueStartTriggerAction(trigger.Name, a, nil)
		}
	}
}

// glueLatestRunState answers the state of jobName's latest completed run,
// which is the ended run's state when jobName is its job.
func glueLatestRunState(jobName string, ended glueCondition) string {
	if jobName == ended.JobName {
		return ended.State
	}
	var latest GlueJobRun
	for _, run := range glueJobRuns.List() {
		if run.JobName == jobName && run.CompletedOn > 0 && run.CompletedOn >= latest.CompletedOn {
			latest = run
		}
	}
	return latest.JobRunState
}

// glueLatestCrawlState answers the CrawlState of crawler's latest completed
// crawl, which is the ended crawl's state when crawler is its crawler.
func glueLatestCrawlState(crawler string, ended glueCondition) string {
	if crawler == ended.CrawlerName {
		return ended.CrawlState
	}
	for _, rec := range glueCrawlsOf(crawler) {
		if rec.EndTime > 0 {
			return glueCrawlState(rec)
		}
	}
	return ""
}

func handleGlueStopTrigger(w http.ResponseWriter, r *http.Request) {
	glueSetTriggerState(w, r, "DEACTIVATED")
}

func glueSetTriggerState(w http.ResponseWriter, r *http.Request, state string) {
	var req struct {
		Name string `json:"Name"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		glueWriteError(w, "InvalidInputException", "invalid JSON")
		return
	}

	glueMu.Lock()
	defer glueMu.Unlock()

	trigger, ok := glueTriggers.Get(req.Name)
	if !ok {
		glueWriteError(w, "EntityNotFoundException", "Trigger not found: "+req.Name)
		return
	}
	trigger.State = state
	glueTriggers.Put(req.Name, trigger)
	glueWriteJSON(w, http.StatusOK, map[string]any{"Name": req.Name})
}
