package main

import (
	"encoding/json"
	"log"
	"net/http"
	"strings"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/google/uuid"
)

func handleGlueCreateCrawler(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name         string            `json:"Name"`
		Role         string            `json:"Role"`
		Targets      map[string]any    `json:"Targets"`
		DatabaseName string            `json:"DatabaseName"`
		Description  string            `json:"Description"`
		Classifiers  []string          `json:"Classifiers"`
		TablePrefix  string            `json:"TablePrefix"`
		Schedule     string            `json:"Schedule"`
		Tags         map[string]string `json:"Tags"`
	}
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
	now := glueEpochNow()
	crawler := GlueCrawler{
		Name:         req.Name,
		Role:         req.Role,
		Targets:      req.Targets,
		DatabaseName: req.DatabaseName,
		Description:  req.Description,
		Classifiers:  req.Classifiers,
		TablePrefix:  req.TablePrefix,
		State:        "READY",
		CreationTime: now,
		LastUpdated:  now,
		Version:      1,
		Tags:         req.Tags,
	}
	if req.Schedule != "" {
		crawler.Schedule = &GlueSchedule{ScheduleExpression: req.Schedule, State: "SCHEDULED"}
	}
	glueCrawlers.Put(req.Name, crawler)
	glueWriteJSON(w, http.StatusOK, map[string]any{})
}

// Drop the persistence-only Tags member: the Crawler structure has none (tags ride GetTags).
type glueCrawlerWire struct {
	GlueCrawler
}

func (c glueCrawlerWire) MarshalJSON() ([]byte, error) {
	b, err := json.Marshal(c.GlueCrawler)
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

func handleGlueUpdateCrawler(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name         string         `json:"Name"`
		Role         string         `json:"Role"`
		Targets      map[string]any `json:"Targets"`
		DatabaseName string         `json:"DatabaseName"`
		Description  string         `json:"Description"`
		Classifiers  []string       `json:"Classifiers"`
		TablePrefix  string         `json:"TablePrefix"`
		Schedule     string         `json:"Schedule"`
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
	if req.Role != "" {
		if glueRefusesRole(w, req.Role, "crawler/"+req.Name, glueCrawlerRoleRefusal) {
			return
		}
		crawler.Role = req.Role
	}
	if req.Targets != nil {
		crawler.Targets = req.Targets
	}
	if req.DatabaseName != "" {
		crawler.DatabaseName = req.DatabaseName
	}
	crawler.Description = req.Description
	if req.Classifiers != nil {
		crawler.Classifiers = req.Classifiers
	}
	if req.TablePrefix != "" {
		crawler.TablePrefix = req.TablePrefix
	}
	if req.Schedule != "" {
		crawler.Schedule = &GlueSchedule{ScheduleExpression: req.Schedule, State: "SCHEDULED"}
	}
	crawler.LastUpdated = glueEpochNow()
	crawler.Version++
	glueCrawlers.Put(req.Name, crawler)
	glueWriteJSON(w, http.StatusOK, map[string]any{})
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
	if crawler.State == "RUNNING" {
		glueWriteError(w, "CrawlerRunningException", "Cannot delete crawler while running: "+req.Name)
		return
	}
	glueCrawlers.Delete(req.Name)
	glueWriteJSON(w, http.StatusOK, map[string]any{})
}

func handleGlueStartCrawler(w http.ResponseWriter, r *http.Request) {
	glueCrawlerTransition(w, r, true, "CrawlerRunningException", "Crawler is already running: ", "RUNNING")
}

func glueCrawlerTransition(w http.ResponseWriter, r *http.Request, refuseWhenRunning bool, refuseCode, refuseMsg, next string) {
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
	if (crawler.State == "RUNNING") == refuseWhenRunning {
		glueWriteError(w, refuseCode, refuseMsg+req.Name)
		return
	}
	crawler.State = next
	crawler.LastUpdated = glueEpochNow()
	glueCrawlers.Put(req.Name, crawler)
	glueWriteJSON(w, http.StatusOK, map[string]any{})
}

func handleGlueStopCrawler(w http.ResponseWriter, r *http.Request) {
	glueCrawlerTransition(w, r, false, "CrawlerNotRunningException", "Crawler is not running: ", "STOPPING")
}

func handleGlueListCrawlers(w http.ResponseWriter, r *http.Request) {
	glueListNames(w, r, glueCrawlers, func(it GlueCrawler) string { return it.Name }, "CrawlerNames", 25)
}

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
	Logical    string `json:"Logical"`
	Conditions []struct {
		LogicalOperator string `json:"LogicalOperator"`
		JobName         string `json:"JobName"`
		State           string `json:"State"`
		CrawlerName     string `json:"CrawlerName"`
		CrawlState      string `json:"CrawlState"`
	} `json:"Conditions"`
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
	if crawler.State == "RUNNING" {
		return "CrawlerRunningException", "Crawler is already running: " + a.CrawlerName
	}
	return "", ""
}

// glueStartTriggerAction starts an action's job run or crawl as the trigger's,
// with extra laid over the action's arguments, and answers the job run's key
// or the crawler's name; it answers false for an action it skips. The caller
// holds glueMu.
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
	crawler, _ := glueCrawlers.Get(a.CrawlerName)
	crawler.State = "RUNNING"
	crawler.LastUpdated = glueEpochNow()
	glueCrawlers.Put(a.CrawlerName, crawler)
	return a.CrawlerName, true
}

// glueFireConditionalTriggersLocked fires each activated CONDITIONAL trigger
// outside a workflow that watches jobName for state. An ANY predicate fires
// on one met condition; an AND predicate fires when every watched job's
// latest completed run is in its condition's state. The caller holds glueMu.
func glueFireConditionalTriggersLocked(jobName, state string) {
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
			if c.JobName == jobName && c.State == state {
				fired = true
			}
			if c.JobName != "" && glueLatestRunState(c.JobName, jobName, state) == c.State {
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
// which is state when jobName is the job whose run just completed.
func glueLatestRunState(jobName, completedJob, state string) string {
	if jobName == completedJob {
		return state
	}
	var latest GlueJobRun
	for _, run := range glueJobRuns.List() {
		if run.JobName == jobName && run.CompletedOn > 0 && run.CompletedOn >= latest.CompletedOn {
			latest = run
		}
	}
	return latest.JobRunState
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
