package main

import (
	"crypto/sha256"
	"encoding/hex"
	"log"
	"maps"
	"net/http"
	"slices"
	"sort"
	"strings"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/google/uuid"
)

type glueGraphNode struct {
	Type           string           `json:"Type"`
	Name           string           `json:"Name"`
	UniqueId       string           `json:"UniqueId"`
	TriggerDetails *glueTriggerNode `json:"TriggerDetails,omitempty"`
	JobDetails     *glueJobNode     `json:"JobDetails,omitempty"`
	CrawlerDetails *glueCrawlerNode `json:"CrawlerDetails,omitempty"`
}

type glueTriggerNode struct {
	Trigger glueTriggerWire `json:"Trigger"`
}

type glueJobNode struct {
	JobRuns []GlueJobRun `json:"JobRuns,omitempty"`
}

type glueCrawlerNode struct {
	Crawls []glueGraphCrawl `json:"Crawls,omitempty"`
}

// glueGraphCrawl is the Crawl structure a crawler node lists.
type glueGraphCrawl struct {
	State        string  `json:"State"`
	StartedOn    float64 `json:"StartedOn"`
	CompletedOn  float64 `json:"CompletedOn,omitempty"`
	ErrorMessage string  `json:"ErrorMessage,omitempty"`
	LogGroup     string  `json:"LogGroup"`
	LogStream    string  `json:"LogStream"`
}

type glueGraphEdge struct {
	SourceId      string `json:"SourceId"`
	DestinationId string `json:"DestinationId"`
}

type GlueWorkflowGraph struct {
	Nodes []glueGraphNode `json:"Nodes"`
	Edges []glueGraphEdge `json:"Edges"`
}

// glueNodeID names a workflow node stably, so the IDs a run's graph reports
// are the ones ResumeWorkflowRun accepts.
func glueNodeID(workflow, nodeType, name string) string {
	sum := sha256.Sum256([]byte(workflow + "\x00" + nodeType + "\x00" + name))
	return "wnode_" + hex.EncodeToString(sum[:])[:40]
}

// glueWorkflowGraph builds the workflow's graph from its triggers: an edge
// from each trigger to the jobs and crawlers its actions start, and from each
// job or crawler a predicate watches to the trigger. Given a run's actions,
// each job node lists that run's job runs of the job.
func glueWorkflowGraph(workflow string, started *glueWorkflowRunActions) *GlueWorkflowGraph {
	graph := &GlueWorkflowGraph{Nodes: []glueGraphNode{}, Edges: []glueGraphEdge{}}
	seen := map[string]bool{}
	node := func(nodeType, name string) string {
		id := glueNodeID(workflow, nodeType, name)
		if seen[id] {
			return id
		}
		seen[id] = true
		n := glueGraphNode{Type: nodeType, Name: name, UniqueId: id}
		switch nodeType {
		case "JOB":
			n.JobDetails = &glueJobNode{}
			if started != nil {
				for _, key := range started.JobRuns {
					if run, ok := glueJobRuns.Get(key); ok && run.JobName == name {
						n.JobDetails.JobRuns = append(n.JobDetails.JobRuns, run)
					}
				}
			}
		case "CRAWLER":
			n.CrawlerDetails = &glueCrawlerNode{}
			if started != nil {
				for _, rec := range glueWorkflowCrawls(*started, name) {
					n.CrawlerDetails.Crawls = append(n.CrawlerDetails.Crawls, glueGraphCrawl{
						State: glueCrawlState(rec), StartedOn: rec.StartTime, CompletedOn: rec.EndTime,
						ErrorMessage: rec.ErrorMessage, LogGroup: glueCrawlerLogGroup, LogStream: name,
					})
				}
			}
		}
		graph.Nodes = append(graph.Nodes, n)
		return id
	}
	for _, trigger := range glueWorkflowTriggers(workflow) {
		id := glueNodeID(workflow, "TRIGGER", trigger.Name)
		seen[id] = true
		graph.Nodes = append(graph.Nodes, glueGraphNode{
			Type: "TRIGGER", Name: trigger.Name, UniqueId: id,
			TriggerDetails: &glueTriggerNode{Trigger: glueTriggerWire{trigger}},
		})
		var predicate gluePredicate
		if err := glueRecode(trigger.Predicate, &predicate); err == nil {
			for _, c := range predicate.Conditions {
				switch {
				case c.JobName != "":
					graph.Edges = append(graph.Edges, glueGraphEdge{SourceId: node("JOB", c.JobName), DestinationId: id})
				case c.CrawlerName != "":
					graph.Edges = append(graph.Edges, glueGraphEdge{SourceId: node("CRAWLER", c.CrawlerName), DestinationId: id})
				}
			}
		}
		actions, _ := glueTriggerActions(trigger)
		for _, a := range actions {
			var target string
			if a.JobName != "" {
				target = node("JOB", a.JobName)
			} else {
				target = node("CRAWLER", a.CrawlerName)
			}
			graph.Edges = append(graph.Edges, glueGraphEdge{SourceId: id, DestinationId: target})
		}
	}
	return graph
}

func glueWorkflowTriggers(workflow string) []GlueTrigger {
	var triggers []GlueTrigger
	for _, trigger := range glueTriggers.List() {
		if trigger.WorkflowName == workflow {
			triggers = append(triggers, trigger)
		}
	}
	sort.Slice(triggers, func(i, j int) bool { return triggers[i].Name < triggers[j].Name })
	return triggers
}

// glueDownstream answers the nodes reachable from roots along the graph's
// edges, roots included.
func glueDownstream(graph *GlueWorkflowGraph, roots []string) map[string]bool {
	out := map[string]bool{}
	queue := slices.Clone(roots)
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		if out[id] {
			continue
		}
		out[id] = true
		for _, e := range graph.Edges {
			if e.SourceId == id {
				queue = append(queue, e.DestinationId)
			}
		}
	}
	return out
}

// handleGlueResumeWorkflowRun reruns the named job and crawler nodes of a
// finished run, and every node downstream of them, as a new run whose
// PreviousRunId is the resumed run. The new run keeps the resumed run's
// results for the nodes it does not rerun.
func handleGlueResumeWorkflowRun(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name    string   `json:"Name"`
		RunId   string   `json:"RunId"`
		NodeIds []string `json:"NodeIds"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		glueWriteError(w, "InvalidInputException", "invalid JSON")
		return
	}
	if len(req.NodeIds) == 0 {
		glueWriteError(w, "InvalidInputException", "NodeIds is required")
		return
	}

	glueMu.Lock()
	defer glueMu.Unlock()

	wf, ok := glueWorkflows.Get(req.Name)
	if !ok {
		glueWriteError(w, "EntityNotFoundException", "Workflow not found: "+req.Name)
		return
	}
	priorKey := glueWfRunKey(req.Name, req.RunId)
	prior, ok := glueWfRuns.Get(priorKey)
	if !ok {
		glueWriteError(w, "EntityNotFoundException", "Workflow run not found: "+req.RunId)
		return
	}
	if prior.Status != "COMPLETED" && prior.Status != "STOPPED" {
		glueWriteError(w, "IllegalWorkflowStateException", "Workflow run "+req.RunId+" is "+prior.Status+"; only a completed or stopped run resumes")
		return
	}
	priorStarted, _ := glueWfRunActions.Get(priorKey)
	graph := glueWorkflowGraph(req.Name, &priorStarted)
	nodes := map[string]glueGraphNode{}
	for _, n := range graph.Nodes {
		nodes[n.UniqueId] = n
	}
	var restart []glueGraphNode
	for _, id := range req.NodeIds {
		n, ok := nodes[id]
		attempted := ok && (n.Type == "JOB" && len(n.JobDetails.JobRuns) > 0 ||
			n.Type == "CRAWLER" && len(n.CrawlerDetails.Crawls) > 0)
		if !attempted {
			glueWriteError(w, "InvalidInputException", "Node "+id+" has no run attempt in workflow run "+req.RunId)
			return
		}
		if !slices.ContainsFunc(restart, func(m glueGraphNode) bool { return m.UniqueId == id }) {
			restart = append(restart, n)
		}
	}
	for _, n := range restart {
		check := glueTriggerAction{CrawlerName: n.Name}
		if n.Type == "JOB" {
			check = glueTriggerAction{JobName: n.Name}
		}
		if code, message := glueCheckTriggerAction(check); code != "" {
			glueWriteError(w, code, message)
			return
		}
	}
	if wf.MaxConcurrentRuns != nil && glueActiveWorkflowRuns(req.Name) >= *wf.MaxConcurrentRuns {
		glueWriteError(w, "ConcurrentRunsExceededException", "Concurrent runs exceeded for workflow: "+req.Name+".")
		return
	}

	ids := make([]string, len(restart))
	for i, n := range restart {
		ids[i] = n.UniqueId
	}
	downstream := glueDownstream(graph, ids)
	rerun := map[string]bool{}
	for id := range downstream {
		rerun[nodes[id].Type+"\x00"+nodes[id].Name] = true
	}
	var started glueWorkflowRunActions
	for _, key := range append(slices.Clone(priorStarted.Inherited), priorStarted.JobRuns...) {
		if run, ok := glueJobRuns.Get(key); ok && !rerun["JOB\x00"+run.JobName] {
			started.Inherited = append(started.Inherited, key)
		}
	}
	for _, name := range priorStarted.Fired {
		if !rerun["TRIGGER\x00"+name] {
			started.Fired = append(started.Fired, name)
		}
	}

	runID := "wr_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	key := glueWfRunKey(req.Name, runID)
	glueWfRuns.Put(key, GlueWorkflowRun{
		Name:                  req.Name,
		WorkflowRunId:         runID,
		PreviousRunId:         req.RunId,
		WorkflowRunProperties: maps.Clone(prior.WorkflowRunProperties),
		StartedOn:             glueEpochNow(),
		Status:                "RUNNING",
	})
	extra := map[string]string{glueWorkflowNameArg: req.Name, glueWorkflowRunIDArg: runID}
	for _, n := range restart {
		if n.Type == "CRAWLER" {
			if key, ok := glueStartTriggerAction("", glueTriggerAction{CrawlerName: n.Name}, nil); ok {
				started.Crawlers = append(started.Crawlers, key)
			}
			continue
		}
		last := n.JobDetails.JobRuns[len(n.JobDetails.JobRuns)-1]
		timeout := last.Timeout
		jobRunID, code, message := glueStartJobRunLocked(n.Name, glueRunArguments(last.Arguments, extra), &timeout, last.TriggerName)
		if code != "" {
			log.Printf("glue: resumed workflow run %s skips job %s: %s: %s", runID, n.Name, code, message)
			continue
		}
		started.JobRuns = append(started.JobRuns, n.Name+"/"+jobRunID)
	}
	glueWfRunActions.Put(key, started)
	glueAdvanceWorkflowRunLocked(req.Name, runID)
	glueWriteJSON(w, http.StatusOK, map[string]any{"RunId": runID, "NodeIds": ids})
}
