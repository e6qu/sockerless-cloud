package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
)

// dataflowJob mirrors the Cloud Dataflow v1b3 `Job` fields the simulator
// round-trips; `environment`, `steps`, `transformNameMapping` and `labels` are
// carried verbatim from the client.
type dataflowJob struct {
	ID                    string            `json:"id,omitempty"`
	ProjectID             string            `json:"projectId,omitempty"`
	Location              string            `json:"location,omitempty"`
	Name                  string            `json:"name,omitempty"`
	Type                  string            `json:"type,omitempty"`
	CurrentState          string            `json:"currentState,omitempty"`
	CurrentStateTime      string            `json:"currentStateTime,omitempty"`
	RequestedState        string            `json:"requestedState,omitempty"`
	CreateTime            string            `json:"createTime,omitempty"`
	StartTime             string            `json:"startTime,omitempty"`
	ClientRequestID       string            `json:"clientRequestId,omitempty"`
	CreatedFromSnapshotID string            `json:"createdFromSnapshotId,omitempty"`
	ReplaceJobID          string            `json:"replaceJobId,omitempty"`
	ReplacedByJobID       string            `json:"replacedByJobId,omitempty"`
	Steps                 []map[string]any  `json:"steps,omitempty"`
	StepsLocation         string            `json:"stepsLocation,omitempty"`
	Environment           map[string]any    `json:"environment,omitempty"`
	TransformNameMapping  map[string]string `json:"transformNameMapping,omitempty"`
	Labels                map[string]string `json:"labels,omitempty"`
}

type dataflowSnapshot struct {
	ID            string `json:"id,omitempty"`
	ProjectID     string `json:"projectId,omitempty"`
	SourceJobID   string `json:"sourceJobId,omitempty"`
	CreationTime  string `json:"creationTime,omitempty"`
	TTL           string `json:"ttl,omitempty"`
	State         string `json:"state,omitempty"`
	Description   string `json:"description,omitempty"`
	DiskSizeBytes string `json:"diskSizeBytes,omitempty"`
	Region        string `json:"region,omitempty"`
}

var (
	dataflowJobs      sim.Store[dataflowJob]
	dataflowSnapshots sim.Store[dataflowSnapshot]
)

// registerDataflow mounts the Cloud Dataflow v1b3 slice on both the global
// (`projects/{p}/...`) and regional (`projects/{p}/locations/{loc}/...`) path
// forms; the global form takes the job's location from the body.
func registerDataflow(srv *sim.Server) {
	dataflowJobs = sim.MakeStore[dataflowJob](srv.DB(), "dataflow_jobs")
	dataflowSnapshots = sim.MakeStore[dataflowSnapshot](srv.DB(), "dataflow_snapshots")

	srv.HandleFunc("POST /v1b3/projects/{project}/jobs", handleDataflowCreateJobGlobal)
	srv.HandleFunc("GET /v1b3/projects/{project}/jobs", handleDataflowListJobsGlobal)
	srv.HandleFunc("GET /v1b3/projects/{project}/jobs:aggregated", handleDataflowAggregatedJobs)
	srv.HandleFunc("GET /v1b3/projects/{project}/jobs/{jobAction}", handleDataflowGetJobGlobal)
	srv.HandleFunc("PUT /v1b3/projects/{project}/jobs/{job}", handleDataflowUpdateJobGlobal)
	srv.HandleFunc("POST /v1b3/projects/{project}/jobs/{jobAction}", handleDataflowJobPostActionGlobal)
	srv.HandleFunc("GET /v1b3/projects/{project}/jobs/{job}/metrics", handleDataflowGetMetricsGlobal)
	srv.HandleFunc("GET /v1b3/projects/{project}/jobs/{job}/messages", handleDataflowListMessagesGlobal)
	srv.HandleFunc("POST /v1b3/projects/{project}/jobs/{job}/debug/getConfig", handleDataflowGetDebugConfig)
	srv.HandleFunc("POST /v1b3/projects/{project}/jobs/{job}/debug/sendCapture", handleDataflowSendDebugCapture)
	srv.HandleFunc("POST /v1b3/projects/{project}/jobs/{job}/workItems:lease", handleDataflowLeaseWorkItems)
	srv.HandleFunc("POST /v1b3/projects/{project}/jobs/{job}/workItems:reportStatus", handleDataflowReportWorkItemStatus)

	srv.HandleFunc("POST /v1b3/projects/{project}/locations/{location}/jobs", handleDataflowCreateJob)
	srv.HandleFunc("GET /v1b3/projects/{project}/locations/{location}/jobs", handleDataflowListJobs)
	srv.HandleFunc("GET /v1b3/projects/{project}/locations/{location}/jobs/{job}", handleDataflowGetJob)
	srv.HandleFunc("PUT /v1b3/projects/{project}/locations/{location}/jobs/{job}", handleDataflowUpdateJob)
	srv.HandleFunc("POST /v1b3/projects/{project}/locations/{location}/jobs/{jobAction}", handleDataflowJobPostAction)
	srv.HandleFunc("GET /v1b3/projects/{project}/locations/{location}/jobs/{job}/metrics", handleDataflowGetMetrics)
	srv.HandleFunc("GET /v1b3/projects/{project}/locations/{location}/jobs/{job}/messages", handleDataflowListMessages)
	srv.HandleFunc("GET /v1b3/projects/{project}/locations/{location}/jobs/{job}/executionDetails", handleDataflowGetExecutionDetails)
	srv.HandleFunc("GET /v1b3/projects/{project}/locations/{location}/jobs/{job}/snapshots", handleDataflowListJobSnapshots)
	srv.HandleFunc("GET /v1b3/projects/{project}/locations/{location}/jobs/{job}/stages/{stage}/executionDetails", handleDataflowGetStageExecutionDetails)
	srv.HandleFunc("POST /v1b3/projects/{project}/locations/{location}/jobs/{job}/debug/getConfig", handleDataflowGetDebugConfig)
	srv.HandleFunc("POST /v1b3/projects/{project}/locations/{location}/jobs/{job}/debug/sendCapture", handleDataflowSendDebugCapture)
	srv.HandleFunc("POST /v1b3/projects/{project}/locations/{location}/jobs/{job}/debug/getWorkerStacktraces", handleDataflowGetWorkerStacktraces)
	srv.HandleFunc("POST /v1b3/projects/{project}/locations/{location}/jobs/{job}/workItems:lease", handleDataflowLeaseWorkItems)
	srv.HandleFunc("POST /v1b3/projects/{project}/locations/{location}/jobs/{job}/workItems:reportStatus", handleDataflowReportWorkItemStatus)

	srv.HandleFunc("POST /v1b3/projects/{project}/templates", handleDataflowCreateJobFromTemplateGlobal)
	srv.HandleFunc("GET /v1b3/projects/{project}/templates:get", handleDataflowGetTemplate)
	srv.HandleFunc("POST /v1b3/projects/{project}/templates:launch", handleDataflowLaunchTemplateGlobal)

	srv.HandleFunc("POST /v1b3/projects/{project}/locations/{location}/templates", handleDataflowCreateJobFromTemplate)
	srv.HandleFunc("GET /v1b3/projects/{project}/locations/{location}/templates:get", handleDataflowGetTemplate)
	srv.HandleFunc("POST /v1b3/projects/{project}/locations/{location}/templates:launch", handleDataflowLaunchTemplate)
	srv.HandleFunc("POST /v1b3/projects/{project}/locations/{location}/flexTemplates:launch", handleDataflowLaunchFlexTemplate)

	srv.HandleFunc("GET /v1b3/projects/{project}/snapshots", handleDataflowListSnapshotsGlobal)
	srv.HandleFunc("DELETE /v1b3/projects/{project}/snapshots", handleDataflowDeleteSnapshotsGlobal)
	srv.HandleFunc("GET /v1b3/projects/{project}/snapshots/{snapshot}", handleDataflowGetSnapshotGlobal)

	srv.HandleFunc("GET /v1b3/projects/{project}/locations/{location}/snapshots", handleDataflowListSnapshots)
	srv.HandleFunc("GET /v1b3/projects/{project}/locations/{location}/snapshots/{snapshot}", handleDataflowGetSnapshot)
	srv.HandleFunc("DELETE /v1b3/projects/{project}/locations/{location}/snapshots/{snapshot}", handleDataflowDeleteSnapshot)

	srv.HandleFunc("POST /v1b3/projects/{project}/WorkerMessages", handleDataflowWorkerMessages)
	srv.HandleFunc("POST /v1b3/projects/{project}/locations/{location}/WorkerMessages", handleDataflowWorkerMessages)
}

func dataflowJobKey(project, location, id string) string {
	return fmt.Sprintf("projects/%s/locations/%s/jobs/%s", project, location, id)
}

func dataflowSnapshotKey(project, location, id string) string {
	return fmt.Sprintf("projects/%s/locations/%s/snapshots/%s", project, location, id)
}

func nowRFC3339() string { return time.Now().UTC().Format(time.RFC3339Nano) }

// createDataflowJob applies the shared create semantics: a job is assigned an
// id, recorded under (project, location), and enters JOB_STATE_RUNNING.
func createDataflowJob(w http.ResponseWriter, project, location string, req dataflowJob) {
	if req.Name == "" {
		GCPError(w, http.StatusBadRequest, "job name is required", "INVALID_ARGUMENT")
		return
	}
	if req.ID == "" {
		req.ID = sim.NewUUID()
	}
	now := nowRFC3339()
	req.ProjectID = project
	req.Location = location
	if req.Type == "" {
		req.Type = "JOB_TYPE_BATCH"
	}
	req.CurrentState = "JOB_STATE_RUNNING"
	req.CreateTime = now
	req.StartTime = now
	req.CurrentStateTime = now
	dataflowJobs.Put(dataflowJobKey(project, location, req.ID), req)
	sim.WriteJSON(w, http.StatusOK, req)
}

func handleDataflowCreateJob(w http.ResponseWriter, r *http.Request) {
	project := sim.PathParam(r, "project")
	location := sim.PathParam(r, "location")
	var req dataflowJob
	if err := sim.ReadJSON(r, &req); err != nil {
		GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid request body: %v", err)
		return
	}
	createDataflowJob(w, project, location, req)
}

func handleDataflowCreateJobGlobal(w http.ResponseWriter, r *http.Request) {
	project := sim.PathParam(r, "project")
	var req dataflowJob
	if err := sim.ReadJSON(r, &req); err != nil {
		GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid request body: %v", err)
		return
	}
	createDataflowJob(w, project, req.Location, req)
}

// listDataflowJobs returns every job recorded under (project, location); when
// location is empty (global list), every job in the project is returned.
func listDataflowJobs(w http.ResponseWriter, r *http.Request, project, location string) {
	out := dataflowJobs.Filter(func(job dataflowJob) bool {
		if job.ProjectID != project {
			return false
		}
		return location == "" || job.Location == location
	})
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	page, next, ok := paginateList(w, r, out, gcpAsc(func(v dataflowJob) string { return v.ID }))
	if !ok {
		return
	}
	resp := map[string]any{"jobs": page}
	if next != "" {
		resp["nextPageToken"] = next
	}
	sim.WriteJSON(w, http.StatusOK, resp)
}

func handleDataflowListJobs(w http.ResponseWriter, r *http.Request) {
	listDataflowJobs(w, r, sim.PathParam(r, "project"), sim.PathParam(r, "location"))
}

func handleDataflowListJobsGlobal(w http.ResponseWriter, r *http.Request) {
	listDataflowJobs(w, r, sim.PathParam(r, "project"), "")
}

// handleDataflowAggregatedJobs serves jobs.aggregated — the cross-region list
// for a project. Same ListJobsResponse shape as a plain list.
func handleDataflowAggregatedJobs(w http.ResponseWriter, r *http.Request) {
	listDataflowJobs(w, r, sim.PathParam(r, "project"), "")
}

// findDataflowJob locates a job by id within a project, optionally constrained
// to a location (regional path forms).
func findDataflowJob(project, location, id string) (dataflowJob, string, bool) {
	return dataflowFind(dataflowJobs, dataflowJobKey, project, location, id,
		func(job dataflowJob) (string, string, string) { return job.ProjectID, job.Location, job.ID })
}

// dataflowFind locates a record by id within a project. Without a location it
// searches every location; coords reads a record's project, location and id.
func dataflowFind[T any](store sim.Store[T], key func(project, location, id string) string, project, location, id string,
	coords func(T) (project, location, id string)) (T, string, bool) {
	if location != "" {
		k := key(project, location, id)
		v, ok := store.Get(k)
		return v, k, ok
	}
	var found T
	var foundKey string
	ok := false
	store.Filter(func(v T) bool {
		p, l, i := coords(v)
		if !ok && p == project && i == id {
			found, foundKey, ok = v, key(project, l, i), true
		}
		return false
	})
	return found, foundKey, ok
}

func handleDataflowGetJob(w http.ResponseWriter, r *http.Request) {
	getDataflowJob(w, sim.PathParam(r, "project"), sim.PathParam(r, "location"), sim.PathParam(r, "job"))
}

// handleDataflowGetJobGlobal serves the global GET; the snapshot colon-verb is
// POST-only, so a GET here is always a plain get.
func handleDataflowGetJobGlobal(w http.ResponseWriter, r *http.Request) {
	getDataflowJob(w, sim.PathParam(r, "project"), "", sim.PathParam(r, "jobAction"))
}

func getDataflowJob(w http.ResponseWriter, project, location, id string) {
	job, _, ok := findDataflowJob(project, location, id)
	if !ok {
		GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "job %q not found", id)
		return
	}
	sim.WriteJSON(w, http.StatusOK, job)
}

func handleDataflowUpdateJob(w http.ResponseWriter, r *http.Request) {
	updateDataflowJob(w, r, sim.PathParam(r, "project"), sim.PathParam(r, "location"), sim.PathParam(r, "job"))
}

func handleDataflowUpdateJobGlobal(w http.ResponseWriter, r *http.Request) {
	updateDataflowJob(w, r, sim.PathParam(r, "project"), "", sim.PathParam(r, "job"))
}

func updateDataflowJob(w http.ResponseWriter, r *http.Request, project, location, id string) {
	var req dataflowJob
	if err := sim.ReadJSON(r, &req); err != nil {
		GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid request body: %v", err)
		return
	}
	_, key, ok := findDataflowJob(project, location, id)
	if !ok {
		GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "job %q not found", id)
		return
	}
	dataflowJobs.Update(key, func(job *dataflowJob) {
		// A Dataflow job update drives a state transition through requestedState
		// (JOB_STATE_DRAINING, JOB_STATE_CANCELLED).
		if req.RequestedState != "" {
			job.RequestedState = req.RequestedState
			job.CurrentState = req.RequestedState
			job.CurrentStateTime = nowRFC3339()
		}
		if req.Labels != nil {
			job.Labels = req.Labels
		}
		if req.TransformNameMapping != nil {
			job.TransformNameMapping = req.TransformNameMapping
		}
	})
	job, _ := dataflowJobs.Get(key)
	sim.WriteJSON(w, http.StatusOK, job)
}

// handleDataflowJobPostAction serves "{job}:snapshot"; ServeMux cannot spell
// "{job}:verb", so the handler splits the suffix.
func handleDataflowJobPostAction(w http.ResponseWriter, r *http.Request) {
	dataflowJobPostAction(w, r, sim.PathParam(r, "project"), sim.PathParam(r, "location"), sim.PathParam(r, "jobAction"))
}

func handleDataflowJobPostActionGlobal(w http.ResponseWriter, r *http.Request) {
	dataflowJobPostAction(w, r, sim.PathParam(r, "project"), "", sim.PathParam(r, "jobAction"))
}

func dataflowJobPostAction(w http.ResponseWriter, r *http.Request, project, location, jobAction string) {
	jobID, action, found := strings.Cut(jobAction, ":")
	if !found {
		GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "unknown job action %q", jobAction)
		return
	}
	if action != "snapshot" {
		GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "unknown job action %q", action)
		return
	}
	job, _, ok := findDataflowJob(project, location, jobID)
	if !ok {
		GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "job %q not found", jobID)
		return
	}
	var req struct {
		Description string `json:"description"`
		Location    string `json:"location"`
		TTL         string `json:"ttl"`
	}
	_ = sim.ReadJSON(r, &req)
	region := job.Location
	if req.Location != "" {
		region = req.Location
	}
	snap := dataflowSnapshot{
		ID:           sim.NewUUID(),
		ProjectID:    project,
		SourceJobID:  job.ID,
		CreationTime: nowRFC3339(),
		TTL:          req.TTL,
		State:        "READY",
		Description:  req.Description,
		Region:       region,
	}
	dataflowSnapshots.Put(dataflowSnapshotKey(project, region, snap.ID), snap)
	sim.WriteJSON(w, http.StatusOK, snap)
}

func handleDataflowGetMetrics(w http.ResponseWriter, r *http.Request) {
	dataflowGetMetrics(w, sim.PathParam(r, "project"), sim.PathParam(r, "location"), sim.PathParam(r, "job"))
}

func handleDataflowGetMetricsGlobal(w http.ResponseWriter, r *http.Request) {
	dataflowGetMetrics(w, sim.PathParam(r, "project"), "", sim.PathParam(r, "job"))
}

func dataflowGetMetrics(w http.ResponseWriter, project, location, id string) {
	if _, _, ok := findDataflowJob(project, location, id); !ok {
		GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "job %q not found", id)
		return
	}
	// No worker runs a job's steps, so no metric has an update to report.
	sim.WriteJSON(w, http.StatusOK, map[string]any{"metricTime": nowRFC3339(), "metrics": []any{}})
}

func handleDataflowListMessages(w http.ResponseWriter, r *http.Request) {
	dataflowListMessages(w, sim.PathParam(r, "project"), sim.PathParam(r, "location"), sim.PathParam(r, "job"))
}

func handleDataflowListMessagesGlobal(w http.ResponseWriter, r *http.Request) {
	dataflowListMessages(w, sim.PathParam(r, "project"), "", sim.PathParam(r, "job"))
}

func dataflowListMessages(w http.ResponseWriter, project, location, id string) {
	if _, _, ok := findDataflowJob(project, location, id); !ok {
		GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "job %q not found", id)
		return
	}
	// The messages a job carries come from its workers, and none runs.
	sim.WriteJSON(w, http.StatusOK, map[string]any{"jobMessages": []any{}})
}

func handleDataflowGetExecutionDetails(w http.ResponseWriter, r *http.Request) {
	project := sim.PathParam(r, "project")
	location := sim.PathParam(r, "location")
	id := sim.PathParam(r, "job")
	if _, _, ok := findDataflowJob(project, location, id); !ok {
		GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "job %q not found", id)
		return
	}
	// A job's stages are the fused steps its workers execute; none runs.
	sim.WriteJSON(w, http.StatusOK, map[string]any{"stages": []any{}})
}

func handleDataflowGetStageExecutionDetails(w http.ResponseWriter, r *http.Request) {
	project := sim.PathParam(r, "project")
	location := sim.PathParam(r, "location")
	id := sim.PathParam(r, "job")
	if _, _, ok := findDataflowJob(project, location, id); !ok {
		GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "job %q not found", id)
		return
	}
	GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "job %q has no stage %q", id, sim.PathParam(r, "stage"))
}

// The debug methods address one worker of the job, and no worker runs.
func handleDataflowGetDebugConfig(w http.ResponseWriter, r *http.Request) {
	dataflowDebugWorker(w, r)
}

func handleDataflowSendDebugCapture(w http.ResponseWriter, r *http.Request) {
	dataflowDebugWorker(w, r)
}

func dataflowDebugWorker(w http.ResponseWriter, r *http.Request) {
	var req struct {
		WorkerID string `json:"workerId"`
		Location string `json:"location"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid request body: %v", err)
		return
	}
	location := sim.PathParam(r, "location")
	if location == "" {
		location = req.Location
	}
	id := sim.PathParam(r, "job")
	if _, _, ok := findDataflowJob(sim.PathParam(r, "project"), location, id); !ok {
		GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "job %q not found", id)
		return
	}
	GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "job %q has no worker %q", id, req.WorkerID)
}

func handleDataflowGetWorkerStacktraces(w http.ResponseWriter, r *http.Request) {
	sim.WriteJSON(w, http.StatusOK, map[string]any{"sdks": []any{}})
}

func handleDataflowLeaseWorkItems(w http.ResponseWriter, r *http.Request) {
	sim.WriteJSON(w, http.StatusOK, map[string]any{"workItems": []any{}})
}

func handleDataflowReportWorkItemStatus(w http.ResponseWriter, r *http.Request) {
	sim.WriteJSON(w, http.StatusOK, map[string]any{"workItemServiceStates": []any{}})
}

func handleDataflowWorkerMessages(w http.ResponseWriter, r *http.Request) {
	sim.WriteJSON(w, http.StatusOK, map[string]any{"workerMessageResponses": []any{}})
}

// createJobFromTemplate (templates.create) launches a classic template, which
// in the real service creates a Dataflow job. The response is a Job.
func dataflowCreateJobFromTemplate(w http.ResponseWriter, r *http.Request, project, location string) {
	var req struct {
		JobName     string            `json:"jobName"`
		GcsPath     string            `json:"gcsPath"`
		Location    string            `json:"location"`
		Environment map[string]any    `json:"environment"`
		Parameters  map[string]string `json:"parameters"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid request body: %v", err)
		return
	}
	loc := location
	if loc == "" {
		loc = req.Location
	}
	createDataflowJob(w, project, loc, dataflowJob{Name: req.JobName, Type: "JOB_TYPE_BATCH", Environment: dataflowJobEnvironment(req.Environment)})
}

func handleDataflowCreateJobFromTemplate(w http.ResponseWriter, r *http.Request) {
	dataflowCreateJobFromTemplate(w, r, sim.PathParam(r, "project"), sim.PathParam(r, "location"))
}

func handleDataflowCreateJobFromTemplateGlobal(w http.ResponseWriter, r *http.Request) {
	dataflowCreateJobFromTemplate(w, r, sim.PathParam(r, "project"), "")
}

// dataflowLaunchTemplate (templates.launch) launches a classic template; the
// response is a LaunchTemplateResponse wrapping the created Job.
func dataflowLaunchTemplate(w http.ResponseWriter, r *http.Request, project, location string) {
	var req struct {
		JobName     string         `json:"jobName"`
		Environment map[string]any `json:"environment"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid request body: %v", err)
		return
	}
	loc := location
	job := dataflowJob{Name: req.JobName, Type: "JOB_TYPE_BATCH", Environment: dataflowJobEnvironment(req.Environment)}
	if job.Name == "" {
		GCPError(w, http.StatusBadRequest, "job name is required", "INVALID_ARGUMENT")
		return
	}
	job.ID = sim.NewUUID()
	now := nowRFC3339()
	job.ProjectID = project
	job.Location = loc
	job.CurrentState = "JOB_STATE_RUNNING"
	job.CreateTime = now
	job.StartTime = now
	job.CurrentStateTime = now
	dataflowJobs.Put(dataflowJobKey(project, loc, job.ID), job)
	sim.WriteJSON(w, http.StatusOK, map[string]any{"job": job})
}

func handleDataflowLaunchTemplate(w http.ResponseWriter, r *http.Request) {
	dataflowLaunchTemplate(w, r, sim.PathParam(r, "project"), sim.PathParam(r, "location"))
}

func handleDataflowLaunchTemplateGlobal(w http.ResponseWriter, r *http.Request) {
	dataflowLaunchTemplate(w, r, sim.PathParam(r, "project"), "")
}

// handleDataflowLaunchFlexTemplate (flexTemplates.launch) launches a Flex
// Template; the response is a LaunchFlexTemplateResponse wrapping the Job.
func handleDataflowLaunchFlexTemplate(w http.ResponseWriter, r *http.Request) {
	project := sim.PathParam(r, "project")
	location := sim.PathParam(r, "location")
	var req struct {
		LaunchParameter struct {
			JobName     string         `json:"jobName"`
			Environment map[string]any `json:"environment"`
		} `json:"launchParameter"`
		ValidateOnly bool `json:"validateOnly"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid request body: %v", err)
		return
	}
	name := req.LaunchParameter.JobName
	if name == "" {
		GCPError(w, http.StatusBadRequest, "job name is required", "INVALID_ARGUMENT")
		return
	}
	job := dataflowJob{
		ID:           sim.NewUUID(),
		Name:         name,
		Type:         "JOB_TYPE_BATCH",
		ProjectID:    project,
		Location:     location,
		Environment:  dataflowJobEnvironment(req.LaunchParameter.Environment),
		CurrentState: "JOB_STATE_RUNNING",
		CreateTime:   nowRFC3339(),
		StartTime:    nowRFC3339(),
	}
	job.CurrentStateTime = job.CreateTime
	if !req.ValidateOnly {
		dataflowJobs.Put(dataflowJobKey(project, location, job.ID), job)
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{"job": job})
}

// handleDataflowGetTemplate reads the template the caller staged in Cloud
// Storage and its sibling `<template>_metadata` file, which Dataflow's tooling
// writes.
func handleDataflowGetTemplate(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Query().Get("gcsPath")
	bucket, object, found := strings.Cut(strings.TrimPrefix(path, "gs://"), "/")
	if !found || bucket == "" || object == "" {
		GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT",
			"gcsPath must name a Cloud Storage object, got %q", path)
		return
	}
	if _, staged := gcsObjects.Get(bucket + "/" + object); !staged {
		GCPErrorf(w, http.StatusNotFound, "NOT_FOUND",
			"no template is staged at %q", path)
		return
	}
	resp := map[string]any{
		"status":       map[string]any{"code": 0},
		"templateType": "LEGACY",
	}
	// The metadata file is optional; Dataflow answers a template without one with
	// no metadata.
	if meta, ok := gcsObjects.Get(bucket + "/" + object + "_metadata"); ok {
		if body, err := gcsObjectBytes(meta); err == nil {
			var parsed map[string]any
			if err := json.Unmarshal(body, &parsed); err == nil {
				resp["metadata"] = parsed
			}
		}
	}
	sim.WriteJSON(w, http.StatusOK, resp)
}

func listDataflowSnapshots(w http.ResponseWriter, project, location string) {
	out := dataflowSnapshots.Filter(func(s dataflowSnapshot) bool {
		if s.ProjectID != project {
			return false
		}
		return location == "" || s.Region == location
	})
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	sim.WriteJSON(w, http.StatusOK, map[string]any{"snapshots": out})
}

func handleDataflowListSnapshots(w http.ResponseWriter, r *http.Request) {
	listDataflowSnapshots(w, sim.PathParam(r, "project"), sim.PathParam(r, "location"))
}

func handleDataflowListSnapshotsGlobal(w http.ResponseWriter, r *http.Request) {
	listDataflowSnapshots(w, sim.PathParam(r, "project"), "")
}

// handleDataflowListJobSnapshots (jobs.snapshots.list) lists snapshots created
// from one job.
func handleDataflowListJobSnapshots(w http.ResponseWriter, r *http.Request) {
	project := sim.PathParam(r, "project")
	id := sim.PathParam(r, "job")
	out := dataflowSnapshots.Filter(func(s dataflowSnapshot) bool {
		return s.ProjectID == project && s.SourceJobID == id
	})
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	sim.WriteJSON(w, http.StatusOK, map[string]any{"snapshots": out})
}

func findDataflowSnapshot(project, location, id string) (dataflowSnapshot, string, bool) {
	return dataflowFind(dataflowSnapshots, dataflowSnapshotKey, project, location, id,
		func(s dataflowSnapshot) (string, string, string) { return s.ProjectID, s.Region, s.ID })
}

func handleDataflowGetSnapshot(w http.ResponseWriter, r *http.Request) {
	getDataflowSnapshot(w, sim.PathParam(r, "project"), sim.PathParam(r, "location"), sim.PathParam(r, "snapshot"))
}

func handleDataflowGetSnapshotGlobal(w http.ResponseWriter, r *http.Request) {
	getDataflowSnapshot(w, sim.PathParam(r, "project"), "", sim.PathParam(r, "snapshot"))
}

func getDataflowSnapshot(w http.ResponseWriter, project, location, id string) {
	s, _, ok := findDataflowSnapshot(project, location, id)
	if !ok {
		GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "snapshot %q not found", id)
		return
	}
	sim.WriteJSON(w, http.StatusOK, s)
}

func handleDataflowDeleteSnapshot(w http.ResponseWriter, r *http.Request) {
	project := sim.PathParam(r, "project")
	location := sim.PathParam(r, "location")
	id := sim.PathParam(r, "snapshot")
	_, key, ok := findDataflowSnapshot(project, location, id)
	if !ok {
		GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "snapshot %q not found", id)
		return
	}
	dataflowSnapshots.Delete(key)
	sim.WriteJSON(w, http.StatusOK, map[string]any{})
}

// handleDataflowDeleteSnapshotsGlobal (projects.deleteSnapshots) deletes a
// snapshot named by the snapshotId query parameter.
func handleDataflowDeleteSnapshotsGlobal(w http.ResponseWriter, r *http.Request) {
	project := sim.PathParam(r, "project")
	id := r.URL.Query().Get("snapshotId")
	if id != "" {
		if _, key, ok := findDataflowSnapshot(project, "", id); ok {
			dataflowSnapshots.Delete(key)
		}
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{})
}

// dataflowJobEnvironment carries a launch's RuntimeEnvironment into the job's
// Environment, which shares only these fields with it in the Discovery
// document.
func dataflowJobEnvironment(runtime map[string]any) map[string]any {
	env := map[string]any{}
	for _, key := range []string{"serviceAccountEmail", "streamingMode", "workerRegion", "workerZone"} {
		if v, ok := runtime[key]; ok {
			env[key] = v
		}
	}
	if len(env) == 0 {
		return nil
	}
	return env
}
