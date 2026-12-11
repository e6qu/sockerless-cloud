package aws_cli_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type glueCLIJobRun struct {
	ID          string `json:"Id"`
	JobRunState string `json:"JobRunState"`
	TriggerName string `json:"TriggerName"`
}

// glueCLIScriptJob creates a Python shell job running script from bucket.
func glueCLIScriptJob(t *testing.T, bucket, script string) string {
	t.Helper()
	name := uniquename.New("glue-cli-trigger")
	path := filepath.Join(tmpDir, name+".py")
	require.NoError(t, os.WriteFile(path, []byte(script), 0o644))
	runCLI(t, awsCLI("s3api", "put-object", "--bucket", bucket, "--key", name+".py", "--body", path))
	runCLI(t, awsCLI("glue", "create-job", "--name", name,
		"--role", cliRoleAllowing(t, "glue.amazonaws.com", "s3:GetObject"),
		"--command", `{"Name":"pythonshell","ScriptLocation":"s3://`+bucket+`/`+name+`.py"}`))
	t.Cleanup(func() { runCLI(t, awsCLI("glue", "delete-job", "--job-name", name)) })
	return name
}

// glueCLIOnlyRun waits for job's single run to leave the running states.
func glueCLIOnlyRun(t *testing.T, job string) glueCLIJobRun {
	t.Helper()
	var runs struct {
		JobRuns []glueCLIJobRun `json:"JobRuns"`
	}
	require.Eventually(t, func() bool {
		parseJSON(t, runCLI(t, awsCLI("glue", "get-job-runs", "--job-name", job)), &runs)
		if len(runs.JobRuns) != 1 {
			return false
		}
		switch runs.JobRuns[0].JobRunState {
		case "RUNNING", "STARTING", "STOPPING":
			return false
		}
		return true
	}, glueJobRunCompletionBudget, 250*time.Millisecond)
	return runs.JobRuns[0]
}

// TestGlue_OnDemandTriggerAndBatchStop_CLI fires an ON_DEMAND trigger, which
// stays CREATED and starts its job as the trigger's run, and stops a run with
// batch-stop-job-run.
func TestGlue_OnDemandTriggerAndBatchStop_CLI(t *testing.T) {
	t.Parallel()
	ensureGluePythonShellImage(t)
	bucket := uniquename.New("glue-cli-trigger-scripts")
	runCLI(t, awsCLI("s3api", "create-bucket", "--bucket", bucket))

	job := glueCLIScriptJob(t, bucket, "print('triggered')\n")
	trigger := uniquename.New("glue-cli-on-demand")
	runCLI(t, awsCLI("glue", "create-trigger", "--name", trigger, "--type", "ON_DEMAND",
		"--actions", `[{"JobName":"`+job+`"}]`))
	t.Cleanup(func() { runCLI(t, awsCLI("glue", "delete-trigger", "--name", trigger)) })
	runCLI(t, awsCLI("glue", "start-trigger", "--name", trigger))
	var got struct {
		Trigger struct {
			State string `json:"State"`
		} `json:"Trigger"`
	}
	parseJSON(t, runCLI(t, awsCLI("glue", "get-trigger", "--name", trigger)), &got)
	assert.Equal(t, "CREATED", got.Trigger.State)
	run := glueCLIOnlyRun(t, job)
	assert.Equal(t, "SUCCEEDED", run.JobRunState)
	assert.Equal(t, trigger, run.TriggerName)

	sleeper := glueCLIScriptJob(t, bucket, "import time\ntime.sleep(600)\n")
	var started struct {
		JobRunID string `json:"JobRunId"`
	}
	parseJSON(t, runCLI(t, awsCLI("glue", "start-job-run", "--job-name", sleeper)), &started)
	runCLI(t, awsCLI("glue", "batch-stop-job-run", "--job-name", sleeper, "--job-run-ids", started.JobRunID))
	assert.Equal(t, "STOPPED", glueCLIOnlyRun(t, sleeper).JobRunState)
}

// TestGlue_ScheduledTrigger_CLI activates a SCHEDULED trigger with
// --start-on-creation and sees its every-minute schedule start the job.
func TestGlue_ScheduledTrigger_CLI(t *testing.T) {
	t.Parallel()
	ensureGluePythonShellImage(t)
	bucket := uniquename.New("glue-cli-schedule-scripts")
	runCLI(t, awsCLI("s3api", "create-bucket", "--bucket", bucket))

	job := glueCLIScriptJob(t, bucket, "print('scheduled')\n")
	trigger := uniquename.New("glue-cli-scheduled")
	runCLI(t, awsCLI("glue", "create-trigger", "--name", trigger, "--type", "SCHEDULED",
		"--schedule", "cron(* * * * ? *)", "--start-on-creation",
		"--actions", `[{"JobName":"`+job+`"}]`))
	t.Cleanup(func() { runCLI(t, awsCLI("glue", "delete-trigger", "--name", trigger)) })
	var runs struct {
		JobRuns []glueCLIJobRun `json:"JobRuns"`
	}
	require.Eventually(t, func() bool {
		parseJSON(t, runCLI(t, awsCLI("glue", "get-job-runs", "--job-name", job)), &runs)
		return len(runs.JobRuns) > 0
	}, 2*time.Minute, time.Second)
	runCLI(t, awsCLI("glue", "stop-trigger", "--name", trigger))

	run := glueCLIOnlyRun(t, job)
	assert.Equal(t, "SUCCEEDED", run.JobRunState)
	assert.Equal(t, trigger, run.TriggerName)
}

// TestGlue_WorkflowRun_CLI starts a workflow whose ON_DEMAND trigger starts a
// job: the run completes with its one action succeeded, and the job run
// carries the workflow's run ID.
func TestGlue_WorkflowRun_CLI(t *testing.T) {
	t.Parallel()
	ensureGluePythonShellImage(t)
	bucket := uniquename.New("glue-cli-wf-scripts")
	runCLI(t, awsCLI("s3api", "create-bucket", "--bucket", bucket))

	job := glueCLIScriptJob(t, bucket, "print('in a workflow')\n")
	workflow := uniquename.New("glue-cli-wf")
	runCLI(t, awsCLI("glue", "create-workflow", "--name", workflow))
	t.Cleanup(func() { runCLI(t, awsCLI("glue", "delete-workflow", "--name", workflow)) })
	trigger := uniquename.New("glue-cli-wf-start")
	runCLI(t, awsCLI("glue", "create-trigger", "--name", trigger, "--workflow-name", workflow,
		"--type", "ON_DEMAND", "--actions", `[{"JobName":"`+job+`"}]`))
	t.Cleanup(func() { runCLI(t, awsCLI("glue", "delete-trigger", "--name", trigger)) })

	var started struct {
		RunId string `json:"RunId"`
	}
	parseJSON(t, runCLI(t, awsCLI("glue", "start-workflow-run", "--name", workflow)), &started)
	var got struct {
		Run struct {
			Status     string `json:"Status"`
			Statistics struct {
				TotalActions     int `json:"TotalActions"`
				SucceededActions int `json:"SucceededActions"`
			} `json:"Statistics"`
		} `json:"Run"`
	}
	require.Eventually(t, func() bool {
		parseJSON(t, runCLI(t, awsCLI("glue", "get-workflow-run", "--name", workflow, "--run-id", started.RunId)), &got)
		return got.Run.Status != "RUNNING"
	}, glueJobRunCompletionBudget, 250*time.Millisecond)
	assert.Equal(t, "COMPLETED", got.Run.Status)
	assert.Equal(t, 1, got.Run.Statistics.TotalActions)
	assert.Equal(t, 1, got.Run.Statistics.SucceededActions)

	var runs struct {
		JobRuns []struct {
			TriggerName string            `json:"TriggerName"`
			Arguments   map[string]string `json:"Arguments"`
		} `json:"JobRuns"`
	}
	parseJSON(t, runCLI(t, awsCLI("glue", "get-job-runs", "--job-name", job)), &runs)
	require.Len(t, runs.JobRuns, 1)
	assert.Equal(t, trigger, runs.JobRuns[0].TriggerName)
	assert.Equal(t, started.RunId, runs.JobRuns[0].Arguments["--WORKFLOW_RUN_ID"])
}

// TestGlue_WorkflowTags_CLI tags, reads and untags a workflow by ARN.
func TestGlue_WorkflowTags_CLI(t *testing.T) {
	t.Parallel()
	workflow := uniquename.New("glue-cli-tagged-wf")
	runCLI(t, awsCLI("glue", "create-workflow", "--name", workflow, "--tags", "team=data"))
	t.Cleanup(func() { runCLI(t, awsCLI("glue", "delete-workflow", "--name", workflow)) })
	arn := "arn:aws:glue:us-east-1:123456789012:workflow/" + workflow
	runCLI(t, awsCLI("glue", "tag-resource", "--resource-arn", arn, "--tags-to-add", "tier=gold"))
	var got struct {
		Tags map[string]string `json:"Tags"`
	}
	parseJSON(t, runCLI(t, awsCLI("glue", "get-tags", "--resource-arn", arn)), &got)
	assert.Equal(t, map[string]string{"team": "data", "tier": "gold"}, got.Tags)
	runCLI(t, awsCLI("glue", "untag-resource", "--resource-arn", arn, "--tags-to-remove", "tier"))
	got.Tags = nil
	parseJSON(t, runCLI(t, awsCLI("glue", "get-tags", "--resource-arn", arn)), &got)
	assert.Equal(t, map[string]string{"team": "data"}, got.Tags)
}

// TestGlue_WorkflowGraphAndResume_CLI reads a run's graph with
// --include-graph and resumes the run from its job node.
func TestGlue_WorkflowGraphAndResume_CLI(t *testing.T) {
	t.Parallel()
	ensureGluePythonShellImage(t)
	bucket := uniquename.New("glue-cli-resume-scripts")
	runCLI(t, awsCLI("s3api", "create-bucket", "--bucket", bucket))

	job := glueCLIScriptJob(t, bucket, "print('resumable')\n")
	workflow := uniquename.New("glue-cli-resume-wf")
	runCLI(t, awsCLI("glue", "create-workflow", "--name", workflow))
	t.Cleanup(func() { runCLI(t, awsCLI("glue", "delete-workflow", "--name", workflow)) })
	trigger := uniquename.New("glue-cli-resume-start")
	runCLI(t, awsCLI("glue", "create-trigger", "--name", trigger, "--workflow-name", workflow,
		"--type", "ON_DEMAND", "--actions", `[{"JobName":"`+job+`"}]`))
	t.Cleanup(func() { runCLI(t, awsCLI("glue", "delete-trigger", "--name", trigger)) })

	type run struct {
		Run struct {
			Status        string `json:"Status"`
			PreviousRunId string `json:"PreviousRunId"`
			Graph         struct {
				Nodes []struct {
					Type     string `json:"Type"`
					Name     string `json:"Name"`
					UniqueId string `json:"UniqueId"`
				} `json:"Nodes"`
			} `json:"Graph"`
		} `json:"Run"`
	}
	settled := func(runID string) run {
		var got run
		require.Eventually(t, func() bool {
			got = run{}
			parseJSON(t, runCLI(t, awsCLI("glue", "get-workflow-run", "--name", workflow, "--run-id", runID, "--include-graph")), &got)
			return got.Run.Status != "RUNNING"
		}, glueJobRunCompletionBudget, 250*time.Millisecond)
		return got
	}
	var started struct {
		RunId string `json:"RunId"`
	}
	parseJSON(t, runCLI(t, awsCLI("glue", "start-workflow-run", "--name", workflow)), &started)
	original := settled(started.RunId)
	require.Equal(t, "COMPLETED", original.Run.Status)
	node := ""
	for _, n := range original.Run.Graph.Nodes {
		if n.Type == "JOB" && n.Name == job {
			node = n.UniqueId
		}
	}
	require.NotEmpty(t, node)

	var resumed struct {
		RunId   string   `json:"RunId"`
		NodeIds []string `json:"NodeIds"`
	}
	parseJSON(t, runCLI(t, awsCLI("glue", "resume-workflow-run", "--name", workflow,
		"--run-id", started.RunId, "--node-ids", node)), &resumed)
	assert.Equal(t, []string{node}, resumed.NodeIds)
	again := settled(resumed.RunId)
	assert.Equal(t, "COMPLETED", again.Run.Status)
	assert.Equal(t, started.RunId, again.Run.PreviousRunId)
}
