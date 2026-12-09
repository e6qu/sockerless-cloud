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
