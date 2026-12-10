package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/placement"
	"github.com/e6qu/sockerless-cloud/sim/workload"
	"github.com/e6qu/sockerless-cloud/sim/workloadhost"
	"github.com/google/uuid"
)

// glueRefusesRole writes refusal, as Glue's InvalidInputException, when role,
// named by ARN or by name, names no role or does not let Glue assume it for
// the Glue resource it configures.
func glueRefusesRole(w http.ResponseWriter, role, resource, refusal string) bool {
	if _, err := iamServiceTrustedRole(role, "glue.amazonaws.com", glueGlueArn(resource)); err != nil {
		glueWriteError(w, "InvalidInputException", refusal)
		return true
	}
	return false
}

const glueCrawlerRoleRefusal = "Service is unable to assume provided role. Please verify role's TrustPolicy"

func glueCanAssumeRole(w http.ResponseWriter, role, resource string) bool {
	return !glueRefusesRole(w, role, resource, "Role "+role+" should be given assume role permissions for Glue Service.")
}

func handleGlueCreateJob(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name             string            `json:"Name"`
		Description      string            `json:"Description"`
		Role             string            `json:"Role"`
		Command          map[string]any    `json:"Command"`
		DefaultArguments map[string]string `json:"DefaultArguments"`
		GlueVersion      string            `json:"GlueVersion"`
		MaxCapacity      *float64          `json:"MaxCapacity"`
		WorkerType       string            `json:"WorkerType"`
		NumberOfWorkers  *int              `json:"NumberOfWorkers"`
		Timeout          *int              `json:"Timeout"`
		Tags             map[string]string `json:"Tags"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		glueWriteError(w, "InvalidInputException", "invalid JSON")
		return
	}
	if req.Name == "" {
		glueWriteError(w, "InvalidInputException", "Name is required")
		return
	}
	timeout, ok := glueJobTimeout(w, req.Timeout, req.GlueVersion)
	if !ok {
		return
	}

	glueMu.Lock()
	defer glueMu.Unlock()

	if _, ok := glueJobs.Get(req.Name); ok {
		glueWriteError(w, "AlreadyExistsException", "Job already exists: "+req.Name)
		return
	}
	if !glueCanAssumeRole(w, req.Role, "job/"+req.Name) {
		return
	}
	now := glueEpochNow()
	job := GlueJob{
		Name:             req.Name,
		Description:      req.Description,
		Role:             req.Role,
		Command:          req.Command,
		DefaultArguments: req.DefaultArguments,
		GlueVersion:      req.GlueVersion,
		MaxCapacity:      req.MaxCapacity,
		WorkerType:       req.WorkerType,
		NumberOfWorkers:  req.NumberOfWorkers,
		Timeout:          timeout,
		CreatedOn:        now,
		LastModifiedOn:   now,
		Tags:             req.Tags,
	}
	glueJobs.Put(req.Name, job)
	glueWriteJSON(w, http.StatusOK, map[string]any{"Name": req.Name})
}

func handleGlueGetJob(w http.ResponseWriter, r *http.Request) {
	var req struct {
		JobName string `json:"JobName"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		glueWriteError(w, "InvalidInputException", "invalid JSON")
		return
	}
	job, ok := glueJobs.Get(req.JobName)
	if !ok {
		glueWriteError(w, "EntityNotFoundException", "Job not found: "+req.JobName)
		return
	}
	glueWriteJSON(w, http.StatusOK, map[string]any{"Job": glueJobWire{job}})
}

// Drop Tags from GetJob and GetJobs: the Job shape has none (tags ride GetTags),
// but GlueJob keeps them for persistence.
type glueJobWire struct {
	GlueJob
}

func (j glueJobWire) MarshalJSON() ([]byte, error) {
	b, err := json.Marshal(j.GlueJob)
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

func handleGlueGetJobs(w http.ResponseWriter, r *http.Request) {
	gluePage(w, r, glueJobs.List, func(it GlueJob) string { return it.Name }, func(it GlueJob) any { return glueJobWire{it} }, "Jobs", 25)
}

func handleGlueDeleteJob(w http.ResponseWriter, r *http.Request) {
	var req struct {
		JobName string `json:"JobName"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		glueWriteError(w, "InvalidInputException", "invalid JSON")
		return
	}

	glueMu.Lock()
	defer glueMu.Unlock()

	glueJobs.Delete(req.JobName)
	glueWriteJSON(w, http.StatusOK, map[string]any{"JobName": req.JobName})
}

func handleGlueStartJobRun(w http.ResponseWriter, r *http.Request) {
	var req struct {
		JobName   string            `json:"JobName"`
		Arguments map[string]string `json:"Arguments"`
		Timeout   *int              `json:"Timeout"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		glueWriteError(w, "InvalidInputException", "invalid JSON")
		return
	}

	glueMu.Lock()
	defer glueMu.Unlock()

	runID, code, message := glueStartJobRunLocked(req.JobName, req.Arguments, req.Timeout, "")
	if code != "" {
		glueWriteError(w, code, message)
		return
	}
	glueWriteJSON(w, http.StatusOK, map[string]any{"JobRunId": runID})
}

// glueJobTimeout resolves a job's or a run's Timeout: Glue runs a job for at
// most 7 days and defaults to 2,880 minutes up to Glue version 4.0 and to 480
// minutes from Glue version 5.0.
func glueJobTimeout(w http.ResponseWriter, timeout *int, glueVersion string) (int, bool) {
	if timeout == nil {
		if v, err := strconv.ParseFloat(glueVersion, 64); err == nil && v >= 5 {
			return 480, true
		}
		return 2880, true
	}
	if *timeout < 1 || *timeout > glueMaxTimeoutMinutes {
		glueWriteError(w, "InvalidInputException", fmt.Sprintf("Timeout must be between 1 and %d minutes", glueMaxTimeoutMinutes))
		return 0, false
	}
	return *timeout, true
}

const glueMaxTimeoutMinutes = 10080

// glueStartJobRunLocked starts a run of jobName, which trigger names when a
// trigger starts it. A run's Timeout overrides the job's. The caller holds
// glueMu.
func glueStartJobRunLocked(jobName string, args map[string]string, timeout *int, trigger string) (string, string, string) {
	job, ok := glueJobs.Get(jobName)
	if !ok {
		return "", "EntityNotFoundException", "Job not found: " + jobName
	}
	script, err := gluePythonScriptLocation(job)
	if err != nil {
		return "", "InvalidInputException", err.Error()
	}
	minutes := job.Timeout
	if timeout != nil {
		if *timeout < 1 || *timeout > glueMaxTimeoutMinutes {
			return "", "InvalidInputException", fmt.Sprintf("Timeout must be between 1 and %d minutes", glueMaxTimeoutMinutes)
		}
		minutes = *timeout
	}

	runID := strings.ReplaceAll(uuid.New().String(), "-", "")[:16]
	run := GlueJobRun{
		ID:           runID,
		JobName:      jobName,
		JobRunState:  "RUNNING",
		StartedOn:    glueEpochNow(),
		Arguments:    args,
		LogGroupName: glueJobsLogGroup,
		Timeout:      minutes,
		TriggerName:  trigger,
	}
	glueJobRuns.Put(jobName+"/"+runID, run)
	control := glueArmRun(runID, time.Duration(minutes)*time.Minute)
	go glueRunPythonJob(jobName, runID, job, script, glueRunArguments(job.DefaultArguments, args), control)
	return runID, "", ""
}

// glueArmRun registers the control that ends a run early and starts its
// timeout, which ends the run at once when none of it remains.
func glueArmRun(runID string, remaining time.Duration) *glueRunControl {
	control := &glueRunControl{}
	control.timer = time.AfterFunc(max(remaining, 0), func() { control.end("TIMEOUT") })
	glueRunControlsMu.Lock()
	glueRunControls[runID] = control
	glueRunControlsMu.Unlock()
	return control
}

// glueResumeJobRuns takes over the job runs a persistent simulator stopped
// while they ran: a run whose environment still exists is adopted, its
// timeout counted from its start, and a run whose environment never started
// starts it.
func glueResumeJobRuns() {
	glueMu.Lock()
	defer glueMu.Unlock()
	for _, run := range glueJobRuns.List() {
		if run.JobRunState != "RUNNING" {
			continue
		}
		started := time.Unix(int64(run.StartedOn), 0)
		control := glueArmRun(run.ID, time.Until(started.Add(time.Duration(run.Timeout)*time.Minute)))
		existing, err := placement.ContainerBackend{}.Find(context.Background(), map[string]string{glueJobRunLabel: run.ID})
		switch {
		case err != nil:
			go glueCompleteRun(run.JobName, run.ID, "FAILED", 0, fmt.Sprintf("find the job run environment: %v", err))
		case len(existing) > 0:
			go glueAdoptJobRun(run, existing[0].ID, control)
		default:
			job, ok := glueJobs.Get(run.JobName)
			location, locErr := gluePythonScriptLocation(job)
			if !ok || locErr != nil {
				go glueCompleteRun(run.JobName, run.ID, "FAILED", 0, "Job not found: "+run.JobName)
				continue
			}
			go glueRunPythonJob(run.JobName, run.ID, job, location, glueRunArguments(job.DefaultArguments, run.Arguments), control)
		}
	}
}

func glueAdoptJobRun(run GlueJobRun, containerID string, control *glueRunControl) {
	handle, err := placement.ContainerBackend{}.Adopt(context.Background(), containerID, sim.ContainerConfig{}, glueJobRunResumeSink(run.ID))
	if err != nil {
		glueCompleteRun(run.JobName, run.ID, "FAILED", 0, fmt.Sprintf("adopt the job run environment: %v", err))
		return
	}
	defer os.RemoveAll(glueRunScriptDir(run.ID))
	defer revokeRoleCredentials(roleHolder("glue", run.JobName+"/"+run.ID))
	glueAwaitRun(run.JobName, run.ID, handle, control)
}

// glueRunScriptDir holds a run's script on the host; its name follows the run
// so that the simulator removes it after adopting the run across a restart.
func glueRunScriptDir(runID string) string {
	return filepath.Join(os.TempDir(), "sockerless-glue-"+runID)
}

// glueRunArguments overlays a run's arguments on the job's default arguments:
// a run's argument replaces the default of the same name.
func glueRunArguments(defaults, run map[string]string) map[string]string {
	out := make(map[string]string, len(defaults)+len(run))
	for k, v := range defaults {
		out[k] = v
	}
	for k, v := range run {
		out[k] = v
	}
	return out
}

// glueRunControl ends a run early: BatchStopJobRun ends it STOPPED and its
// timeout ends it TIMEOUT. The first ending wins.
type glueRunControl struct {
	mu     sync.Mutex
	handle placement.Handle
	ending string
	timer  *time.Timer
}

var (
	glueRunControlsMu sync.Mutex
	glueRunControls   = map[string]*glueRunControl{}
)

func glueRunControlFor(runID string, take bool) *glueRunControl {
	glueRunControlsMu.Lock()
	defer glueRunControlsMu.Unlock()
	control := glueRunControls[runID]
	if take {
		delete(glueRunControls, runID)
	}
	return control
}

func (c *glueRunControl) end(state string) {
	c.mu.Lock()
	if c.ending == "" {
		c.ending = state
	}
	handle := c.handle
	c.mu.Unlock()
	if handle != nil {
		go handle.Stop()
	}
}

// attach records the run's environment and stops it when the run already
// ended before its environment started.
func (c *glueRunControl) attach(handle placement.Handle) {
	c.mu.Lock()
	c.handle = handle
	ended := c.ending != ""
	c.mu.Unlock()
	if ended {
		go handle.Stop()
	}
}

func (c *glueRunControl) ended() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ending
}

func gluePythonScriptLocation(job GlueJob) (string, error) {
	commandName := glueString(job.Command["Name"])
	if commandName == "" {
		commandName = glueString(job.Command["name"])
	}
	if commandName != "pythonshell" {
		return "", fmt.Errorf("only pythonshell jobs execute in the simulator")
	}
	location := glueString(job.Command["ScriptLocation"])
	if location == "" {
		location = glueString(job.Command["scriptLocation"])
	}
	if location == "" {
		return "", fmt.Errorf("Command.ScriptLocation is required")
	}
	if _, _, ok := glueS3Location(location); !ok {
		return "", fmt.Errorf("Command.ScriptLocation must be an s3:// URL")
	}
	return location, nil
}

// glueReadScript reads a job's script through GetObject as the job's role,
// which create-an-iam-role says must grant AWS Glue access to the scripts
// it runs.
func glueReadScript(jobName string, job GlueJob, location string) ([]byte, error) {
	bucket, key, _ := glueS3Location(location)
	status, _, body, err := awsCall(context.Background(),
		awsActor{Service: "glue.amazonaws.com", Source: glueGlueArn("job/" + jobName), Role: job.Role}, "s3",
		http.MethodGet, "/"+bucket+"/"+(&url.URL{Path: key}).EscapedPath(), nil, nil)
	if err != nil && status == 0 {
		return nil, err
	}
	if err != nil || status >= http.StatusBadRequest {
		code, message := awsXMLError(body)
		if code == "" && err != nil {
			code, message = "AccessDenied", err.Error()
		}
		return nil, fmt.Errorf("unable to read the script %s: %s: %s", location, code, message)
	}
	return body, nil
}

// Glue runs Python 3 shell jobs on Python 3.9. Python 2 shell jobs ran only on
// retired Glue versions, so refuse one rather than run it on another interpreter.
func gluePythonShellImage(job GlueJob) (string, error) {
	version := glueString(job.Command["PythonVersion"])
	if version == "" {
		version = glueString(job.Command["pythonVersion"])
	}
	switch version {
	case "", "3", "3.9":
		return "mirror.gcr.io/library/python:3.9", nil
	case "2":
		return "", fmt.Errorf("Command.PythonVersion 2 is not supported for Python shell jobs")
	default:
		return "", fmt.Errorf("Command.PythonVersion %q is not a Python shell job version", version)
	}
}

func glueRunPythonJob(jobName, runID string, job GlueJob, location string, args map[string]string, control *glueRunControl) {
	script, err := glueReadScript(jobName, job, location)
	if err != nil {
		glueCompleteRun(jobName, runID, "FAILED", 0, err.Error())
		return
	}
	image, err := gluePythonShellImage(job)
	if err != nil {
		glueCompleteRun(jobName, runID, "FAILED", 0, err.Error())
		return
	}
	workDir := glueRunScriptDir(runID)
	if err := os.MkdirAll(workDir, 0700); err != nil {
		glueCompleteRun(jobName, runID, "FAILED", 0, err.Error())
		return
	}
	defer os.RemoveAll(workDir)

	scriptPath := filepath.Join(workDir, "script.py")
	if err := os.WriteFile(scriptPath, script, 0700); err != nil {
		glueCompleteRun(jobName, runID, "FAILED", 0, err.Error())
		return
	}

	registryAuth, err := ecrWorkloadRegistryAuth(image)
	if err != nil {
		glueCompleteRun(jobName, runID, "FAILED", 0, err.Error())
		return
	}
	platform, err := workload.LocalImagePlatform(context.Background(), image, registryAuth)
	if err != nil {
		glueCompleteRun(jobName, runID, "FAILED", 0, err.Error())
		return
	}
	network, err := awsPlatformNetwork(context.Background())
	if err != nil {
		glueCompleteRun(jobName, runID, "FAILED", 0, err.Error())
		return
	}
	holder := roleHolder("glue", jobName+"/"+runID)
	defer revokeRoleCredentials(holder)
	// Hand the job its script and arguments the way Glue hands them to a Python shell job.
	backend := placement.ContainerBackend{}
	credentials := grantContainerCredentials(network, holder, job.Role, "GlueJobRunnerSession")
	handle, err := credentials.place(context.Background(), backend, sim.ContainerConfig{
		Image:        image,
		Architecture: platform,
		Command:      []string{"python3"},
		Args:         append([]string{glueJobScriptDir + "/script.py"}, glueArgs(args)...),
		WorkingDir:   glueJobScriptDir,
		Binds:        []string{filepath.Clean(workDir) + ":" + glueJobScriptDir + ":z"},
		Env: workloadhost.MergeEnv(credentials.Env, map[string]string{
			"AWS_DEFAULT_REGION": awsRegion(),
			"AWS_REGION":         awsRegion(),
		}),
		ExtraHosts: workloadhost.ExtraHosts(),
		Network:    network.Name,
		DNS:        network.DNS(),
		Labels:     map[string]string{glueJobRunLabel: runID},
		Sandbox:    SandboxFargate,
	}, glueJobRunLogSink(runID))
	if err != nil {
		glueCompleteRun(jobName, runID, "FAILED", 0, fmt.Sprintf("start job environment %s: %v", image, err))
		return
	}
	glueAwaitRun(jobName, runID, handle, control)
}

const glueJobRunLabel = "sockerless-glue-job-run"

// glueAwaitRun records the run's end once its environment exits.
func glueAwaitRun(jobName, runID string, handle placement.Handle, control *glueRunControl) {
	control.attach(handle)
	result := handle.Wait()
	status := "SUCCEEDED"
	reason := ""
	if result.Error != nil {
		status = "FAILED"
		reason = result.Error.Error()
	} else if result.ExitCode != 0 {
		status = "FAILED"
		reason = fmt.Sprintf("Python shell script exited with status %d", result.ExitCode)
	}
	executionTime := int(result.StoppedAt.Sub(result.StartedAt).Seconds())
	if executionTime < 1 {
		executionTime = 1
	}
	glueCompleteRun(jobName, runID, status, executionTime, reason)
}

func glueCompleteRun(jobName, runID, status string, executionTime int, reason string) {
	if control := glueRunControlFor(runID, true); control != nil {
		control.timer.Stop()
		if ending := control.ended(); ending != "" {
			status, reason = ending, ""
		}
	}

	glueMu.Lock()
	defer glueMu.Unlock()

	key := jobName + "/" + runID
	run, ok := glueJobRuns.Get(key)
	if !ok {
		return
	}
	run.JobRunState = status
	run.CompletedOn = glueEpochNow()
	run.ExecutionTime = executionTime
	run.ErrorMessage = reason
	glueJobRuns.Put(key, run)
	if !glueWorkflowJobRunCompletedLocked(run) && run.TriggerName != "" {
		glueFireConditionalTriggersLocked(glueCondition{JobName: jobName, State: status})
	}
}

func handleGlueGetJobRun(w http.ResponseWriter, r *http.Request) {
	var req struct {
		JobName string `json:"JobName"`
		RunId   string `json:"RunId"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		glueWriteError(w, "InvalidInputException", "invalid JSON")
		return
	}
	run, ok := glueJobRuns.Get(req.JobName + "/" + req.RunId)
	if !ok {
		glueWriteError(w, "EntityNotFoundException", "Job run not found: "+req.RunId)
		return
	}
	glueWriteJSON(w, http.StatusOK, map[string]any{"JobRun": run})
}

func handleGlueGetJobRuns(w http.ResponseWriter, r *http.Request) {
	var req struct {
		JobName    string `json:"JobName"`
		NextToken  string `json:"NextToken"`
		MaxResults *int   `json:"MaxResults"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		glueWriteError(w, "InvalidInputException", "invalid JSON")
		return
	}

	if _, ok := glueJobs.Get(req.JobName); !ok {
		glueWriteError(w, "EntityNotFoundException", "Job with name: "+req.JobName+" not found")
		return
	}

	all := glueJobRuns.List()
	var runs []GlueJobRun
	for _, run := range all {
		if run.JobName == req.JobName {
			runs = append(runs, run)
		}
	}
	maxR := 0
	if req.MaxResults != nil {
		maxR = *req.MaxResults
	}
	page, nextTok, pageOK := awsKeyPage(w, glueBadToken, runs, func(it GlueJobRun) string { return it.ID }, req.NextToken, maxR, 25)
	if !pageOK {
		return
	}
	resp := map[string]any{"JobRuns": page}
	if nextTok != "" {
		resp["NextToken"] = nextTok
	}
	glueWriteJSON(w, http.StatusOK, resp)
}

func handleGlueUpdateJob(w http.ResponseWriter, r *http.Request) {
	var req struct {
		JobName   string `json:"JobName"`
		JobUpdate struct {
			Description      string            `json:"Description"`
			Role             string            `json:"Role"`
			Command          map[string]any    `json:"Command"`
			DefaultArguments map[string]string `json:"DefaultArguments"`
			GlueVersion      string            `json:"GlueVersion"`
			MaxCapacity      *float64          `json:"MaxCapacity"`
			WorkerType       string            `json:"WorkerType"`
			NumberOfWorkers  *int              `json:"NumberOfWorkers"`
			Timeout          *int              `json:"Timeout"`
		} `json:"JobUpdate"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		glueWriteError(w, "InvalidInputException", "invalid JSON")
		return
	}

	glueMu.Lock()
	defer glueMu.Unlock()

	job, ok := glueJobs.Get(req.JobName)
	if !ok {
		glueWriteError(w, "EntityNotFoundException", "Job not found: "+req.JobName)
		return
	}
	// JobUpdate replaces the configuration but keeps tags (they ride GetTags).
	upd := req.JobUpdate
	if !glueCanAssumeRole(w, upd.Role, "job/"+req.JobName) {
		return
	}
	timeout, ok := glueJobTimeout(w, upd.Timeout, upd.GlueVersion)
	if !ok {
		return
	}
	job.Timeout = timeout
	job.Description = upd.Description
	job.Role = upd.Role
	job.Command = upd.Command
	job.DefaultArguments = upd.DefaultArguments
	job.GlueVersion = upd.GlueVersion
	job.MaxCapacity = upd.MaxCapacity
	job.WorkerType = upd.WorkerType
	job.NumberOfWorkers = upd.NumberOfWorkers
	job.LastModifiedOn = glueEpochNow()
	glueJobs.Put(req.JobName, job)
	glueWriteJSON(w, http.StatusOK, map[string]any{"JobName": req.JobName})
}

func handleGlueListJobs(w http.ResponseWriter, r *http.Request) {
	glueListNames(w, r, glueJobs, func(it GlueJob) string { return it.Name }, "JobNames", 25)
}

func handleGlueBatchStopJobRun(w http.ResponseWriter, r *http.Request) {
	var req struct {
		JobName   string   `json:"JobName"`
		JobRunIds []string `json:"JobRunIds"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		glueWriteError(w, "InvalidInputException", "invalid JSON")
		return
	}

	glueMu.Lock()
	defer glueMu.Unlock()

	successes := make([]map[string]any, 0, len(req.JobRunIds))
	errs := make([]map[string]any, 0)
	for _, id := range req.JobRunIds {
		key := req.JobName + "/" + id
		run, ok := glueJobRuns.Get(key)
		if !ok {
			errs = append(errs, map[string]any{
				"JobName":  req.JobName,
				"JobRunId": id,
				"ErrorDetail": map[string]any{
					"ErrorCode":    "EntityNotFoundException",
					"ErrorMessage": "Job run not found: " + id,
				},
			})
			continue
		}
		if run.JobRunState == "RUNNING" || run.JobRunState == "STARTING" {
			run.JobRunState = "STOPPING"
			glueJobRuns.Put(key, run)
			if control := glueRunControlFor(id, false); control != nil {
				control.end("STOPPED")
			}
		}
		successes = append(successes, map[string]any{
			"JobName":  req.JobName,
			"JobRunId": id,
		})
	}
	glueWriteJSON(w, http.StatusOK, map[string]any{
		"SuccessfulSubmissions": successes,
		"Errors":                errs,
	})
}
