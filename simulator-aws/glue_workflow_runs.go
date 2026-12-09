package main

import (
	"log"
	"net/http"
	"slices"
	"strings"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/google/uuid"
)

// glueWorkflowRunActions is what a workflow run started: the keys of its job
// runs and of its crawls, and the triggers that fired in it. A resumed
// run inherits the job runs of the nodes it does not rerun, which its
// predicates read and its statistics do not count.
type glueWorkflowRunActions struct {
	JobRuns   []string `json:"jobRuns,omitempty"`
	Inherited []string `json:"inherited,omitempty"`
	Crawlers  []string `json:"crawlers,omitempty"`
	Fired     []string `json:"fired,omitempty"`
}

var glueWfRunActions sim.Store[glueWorkflowRunActions]

// AWS Glue passes a workflow job run these arguments, which the script reads
// with getResolvedOptions to reach the run's properties.
const (
	glueWorkflowNameArg  = "--WORKFLOW_NAME"
	glueWorkflowRunIDArg = "--WORKFLOW_RUN_ID"
)

func handleGlueStartWorkflowRun(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name          string            `json:"Name"`
		RunProperties map[string]string `json:"RunProperties"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		glueWriteError(w, "InvalidInputException", "invalid JSON")
		return
	}

	glueMu.Lock()
	defer glueMu.Unlock()

	runID, code, message := glueStartWorkflowRunLocked(req.Name, req.RunProperties, "", true)
	if code != "" {
		glueWriteError(w, code, message)
		return
	}
	glueWriteJSON(w, http.StatusOK, map[string]any{"RunId": runID})
}

// glueStartWorkflowRunLocked starts a run of workflow and fires its starting
// triggers: startTrigger alone when a trigger starts the run, or every trigger
// without a predicate when StartWorkflowRun does. A trigger's start past
// MaxConcurrentRuns records a run in ERROR, where StartWorkflowRun refuses.
// The caller holds glueMu.
func glueStartWorkflowRunLocked(workflow string, props map[string]string, startTrigger string, refuse bool) (string, string, string) {
	wf, ok := glueWorkflows.Get(workflow)
	if !ok {
		return "", "EntityNotFoundException", "Workflow not found: " + workflow
	}
	runID := "wr_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	run := GlueWorkflowRun{
		Name:                  workflow,
		WorkflowRunId:         runID,
		WorkflowRunProperties: glueRunArguments(wf.DefaultRunProperties, props),
		StartedOn:             glueEpochNow(),
		Status:                "RUNNING",
	}
	if wf.MaxConcurrentRuns != nil && glueActiveWorkflowRuns(workflow) >= *wf.MaxConcurrentRuns {
		message := "Concurrent runs exceeded for workflow: " + workflow + "."
		if refuse {
			return "", "ConcurrentRunsExceededException", message
		}
		run.Status, run.ErrorMessage, run.CompletedOn = "ERROR", message, run.StartedOn
		glueWfRuns.Put(glueWfRunKey(workflow, runID), run)
		return runID, "", ""
	}
	glueWfRuns.Put(glueWfRunKey(workflow, runID), run)
	glueWfRunActions.Put(glueWfRunKey(workflow, runID), glueWorkflowRunActions{})
	for _, trigger := range glueTriggers.List() {
		if trigger.WorkflowName != workflow {
			continue
		}
		if startTrigger != "" && trigger.Name != startTrigger || startTrigger == "" && trigger.Type == "CONDITIONAL" {
			continue
		}
		glueFireWorkflowTriggerLocked(workflow, runID, trigger)
	}
	glueAdvanceWorkflowRunLocked(workflow, runID)
	return runID, "", ""
}

func glueActiveWorkflowRuns(workflow string) int {
	active := 0
	for _, run := range glueWfRuns.List() {
		if run.Name == workflow && (run.Status == "RUNNING" || run.Status == "STOPPING") {
			active++
		}
	}
	return active
}

// glueFireWorkflowTriggerLocked starts trigger's actions as part of a workflow
// run. The caller holds glueMu.
func glueFireWorkflowTriggerLocked(workflow, runID string, trigger GlueTrigger) {
	key := glueWfRunKey(workflow, runID)
	started, _ := glueWfRunActions.Get(key)
	started.Fired = append(started.Fired, trigger.Name)
	actions, err := glueTriggerActions(trigger)
	if err != nil {
		log.Printf("glue: trigger %s has unreadable actions: %v", trigger.Name, err)
	}
	extra := map[string]string{glueWorkflowNameArg: workflow, glueWorkflowRunIDArg: runID}
	for _, a := range actions {
		name, ok := glueStartTriggerAction(trigger.Name, a, extra)
		switch {
		case !ok:
		case a.JobName != "":
			started.JobRuns = append(started.JobRuns, name)
		default:
			started.Crawlers = append(started.Crawlers, name)
		}
	}
	glueWfRunActions.Put(key, started)
}

// glueWorkflowJobRunCompletedLocked advances the workflow run a completed job
// run belongs to, and answers false for a job run outside any workflow run.
// The caller holds glueMu.
func glueWorkflowJobRunCompletedLocked(run GlueJobRun) bool {
	workflow, runID := run.Arguments[glueWorkflowNameArg], run.Arguments[glueWorkflowRunIDArg]
	started, ok := glueWfRunActions.Get(glueWfRunKey(workflow, runID))
	if !ok || !slices.Contains(started.JobRuns, run.JobName+"/"+run.ID) {
		return false
	}
	glueAdvanceWorkflowRunLocked(workflow, runID)
	return true
}

// glueAdvanceWorkflowRunLocked fires the run's activated CONDITIONAL triggers
// whose predicates its actions now meet, each once per run, then completes
// the run when none of its actions is still running. The caller holds glueMu.
func glueAdvanceWorkflowRunLocked(workflow, runID string) {
	key := glueWfRunKey(workflow, runID)
	for fired := true; fired; {
		fired = false
		run, ok := glueWfRuns.Get(key)
		if !ok || run.Status != "RUNNING" {
			break
		}
		started, _ := glueWfRunActions.Get(key)
		for _, trigger := range glueTriggers.List() {
			if trigger.WorkflowName != workflow || trigger.Type != "CONDITIONAL" || trigger.State != "ACTIVATED" ||
				slices.Contains(started.Fired, trigger.Name) || !glueWorkflowPredicateMet(trigger, started) {
				continue
			}
			glueFireWorkflowTriggerLocked(workflow, runID, trigger)
			fired = true
			break
		}
	}
	run, ok := glueWfRuns.Get(key)
	if !ok || (run.Status != "RUNNING" && run.Status != "STOPPING") {
		return
	}
	if stats := glueWorkflowRunStatistics(workflow, runID); stats.RunningActions+stats.WaitingActions > 0 {
		return
	}
	if run.Status == "STOPPING" {
		run.Status = "STOPPED"
	} else {
		run.Status = "COMPLETED"
	}
	run.CompletedOn = glueEpochNow()
	glueWfRuns.Put(key, run)
}

// glueWorkflowPredicateMet reads a predicate's conditions against the latest
// completed run of each job, and crawl of each crawler, within the workflow
// run: an ANY predicate
// needs one met condition and any other predicate needs all of them.
func glueWorkflowPredicateMet(trigger GlueTrigger, started glueWorkflowRunActions) bool {
	var predicate gluePredicate
	if err := glueRecode(trigger.Predicate, &predicate); err != nil {
		log.Printf("glue: trigger %s has an unreadable predicate: %v", trigger.Name, err)
		return false
	}
	met := 0
	for _, c := range predicate.Conditions {
		if c.JobName != "" && glueWorkflowJobState(started, c.JobName) == c.State ||
			c.CrawlerName != "" && glueWorkflowCrawlState(started, c.CrawlerName) == c.CrawlState {
			met++
		}
	}
	if predicate.Logical == "ANY" {
		return met > 0
	}
	return len(predicate.Conditions) > 0 && met == len(predicate.Conditions)
}

// glueWorkflowCrawlEndedLocked advances the workflow run a crawl that ended
// belongs to, and answers false for a crawl outside any workflow run. The
// caller holds glueMu.
func glueWorkflowCrawlEndedLocked(crawler, crawlID string) bool {
	key := glueCrawlKey(crawler, crawlID)
	for _, run := range glueWfRuns.List() {
		if run.Status != "RUNNING" && run.Status != "STOPPING" {
			continue
		}
		started, _ := glueWfRunActions.Get(glueWfRunKey(run.Name, run.WorkflowRunId))
		if slices.Contains(started.Crawlers, key) {
			glueAdvanceWorkflowRunLocked(run.Name, run.WorkflowRunId)
			return true
		}
	}
	return false
}

// glueWorkflowCrawls answers the crawls of crawler the run started.
func glueWorkflowCrawls(started glueWorkflowRunActions, crawler string) []GlueCrawlRecord {
	var out []GlueCrawlRecord
	for _, key := range started.Crawlers {
		name, id, _ := strings.Cut(key, "/")
		if name == crawler {
			out = append(out, glueCrawlRecord(name, id))
		}
	}
	return out
}

// glueWorkflowCrawlState answers the CrawlState of crawler's latest
// completed crawl within the run.
func glueWorkflowCrawlState(started glueWorkflowRunActions, crawler string) string {
	var latest GlueCrawlRecord
	for _, rec := range glueWorkflowCrawls(started, crawler) {
		if rec.EndTime > 0 && rec.EndTime >= latest.EndTime {
			latest = rec
		}
	}
	if latest.EndTime == 0 {
		return ""
	}
	return glueCrawlState(latest)
}

func glueWorkflowJobState(started glueWorkflowRunActions, jobName string) string {
	var latest GlueJobRun
	for _, key := range append(slices.Clone(started.Inherited), started.JobRuns...) {
		run, ok := glueJobRuns.Get(key)
		if ok && run.JobName == jobName && run.CompletedOn > 0 && run.CompletedOn >= latest.CompletedOn {
			latest = run
		}
	}
	return latest.JobRunState
}

// glueWorkflowRunStatistics counts the run's job runs and crawls by state.
func glueWorkflowRunStatistics(workflow, runID string) *GlueWorkflowRunStatistics {
	started, _ := glueWfRunActions.Get(glueWfRunKey(workflow, runID))
	stats := &GlueWorkflowRunStatistics{TotalActions: len(started.JobRuns) + len(started.Crawlers)}
	for _, key := range started.JobRuns {
		run, _ := glueJobRuns.Get(key)
		switch run.JobRunState {
		case "SUCCEEDED":
			stats.SucceededActions++
		case "FAILED":
			stats.FailedActions++
		case "STOPPED":
			stats.StoppedActions++
		case "TIMEOUT":
			stats.TimeoutActions++
		case "ERROR":
			stats.ErroredActions++
		case "WAITING":
			stats.WaitingActions++
		default:
			stats.RunningActions++
		}
	}
	for _, key := range started.Crawlers {
		name, id, _ := strings.Cut(key, "/")
		switch glueCrawlState(glueCrawlRecord(name, id)) {
		case "SUCCEEDED":
			stats.SucceededActions++
		case "FAILED":
			stats.FailedActions++
		case "CANCELLED":
			stats.StoppedActions++
		default:
			stats.RunningActions++
		}
	}
	return stats
}

// glueWorkflowRunWire adds the statistics a run in progress or completed
// reports, and the workflow's graph with the run's job runs when asked.
func glueWorkflowRunWire(run GlueWorkflowRun, includeGraph bool) GlueWorkflowRun {
	if run.Status != "ERROR" {
		run.Statistics = glueWorkflowRunStatistics(run.Name, run.WorkflowRunId)
	}
	if includeGraph {
		started, _ := glueWfRunActions.Get(glueWfRunKey(run.Name, run.WorkflowRunId))
		run.Graph = glueWorkflowGraph(run.Name, &started)
	}
	return run
}

func glueLatestWorkflowRun(workflow string) (GlueWorkflowRun, bool) {
	var latest GlueWorkflowRun
	found := false
	for _, run := range glueWfRuns.List() {
		if run.Name == workflow && (!found || run.StartedOn >= latest.StartedOn) {
			latest, found = run, true
		}
	}
	return latest, found
}

// handleGlueStopWorkflowRun stops the run's job runs and crawls; the run is
// STOPPING until the last of them ends, then STOPPED.
func handleGlueStopWorkflowRun(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name  string `json:"Name"`
		RunId string `json:"RunId"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		glueWriteError(w, "InvalidInputException", "invalid JSON")
		return
	}

	glueMu.Lock()
	defer glueMu.Unlock()

	key := glueWfRunKey(req.Name, req.RunId)
	run, ok := glueWfRuns.Get(key)
	if !ok {
		glueWriteError(w, "EntityNotFoundException", "Workflow run not found: "+req.RunId)
		return
	}
	if run.Status != "RUNNING" {
		glueWriteError(w, "IllegalWorkflowStateException", "Workflow run is not running: "+req.RunId)
		return
	}
	run.Status = "STOPPING"
	glueWfRuns.Put(key, run)
	started, _ := glueWfRunActions.Get(key)
	for _, jobRun := range started.JobRuns {
		_, id, _ := strings.Cut(jobRun, "/")
		if control := glueRunControlFor(id, false); control != nil {
			control.end("STOPPED")
		}
	}
	for _, key := range started.Crawlers {
		name, id, _ := strings.Cut(key, "/")
		if crawler, ok := glueCrawlers.Get(name); ok && crawler.CurrentCrawl == id && crawler.State == "RUNNING" {
			glueStopCrawlLocked(name)
		}
	}
	glueAdvanceWorkflowRunLocked(req.Name, req.RunId)
	glueWriteJSON(w, http.StatusOK, map[string]any{})
}
