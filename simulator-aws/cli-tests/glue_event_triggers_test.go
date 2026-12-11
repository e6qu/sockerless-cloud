package aws_cli_test

import (
	"testing"
	"time"

	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestGlue_EventTrigger_CLI targets a workflow from an Amazon EventBridge rule:
// two events fill the EVENT trigger's batch of two and start one run, whose
// aws:eventIds run property lists both events.
func TestGlue_EventTrigger_CLI(t *testing.T) {
	t.Parallel()
	ensureGluePythonShellImage(t)
	bucket := uniquename.New("glue-cli-event-scripts")
	runCLI(t, awsCLI("s3api", "create-bucket", "--bucket", bucket))
	job := glueCLIScriptJob(t, bucket, "print('from an event')\n")

	workflow := uniquename.New("glue-cli-event-wf")
	runCLI(t, awsCLI("glue", "create-workflow", "--name", workflow))
	t.Cleanup(func() { runCLI(t, awsCLI("glue", "delete-workflow", "--name", workflow)) })
	trigger := uniquename.New("glue-cli-event-start")
	runCLI(t, awsCLI("glue", "create-trigger", "--name", trigger, "--workflow-name", workflow,
		"--type", "EVENT", "--start-on-creation", "--event-batching-condition", "BatchSize=2,BatchWindow=900",
		"--actions", `[{"JobName":"`+job+`"}]`))
	t.Cleanup(func() { runCLI(t, awsCLI("glue", "delete-trigger", "--name", trigger)) })
	var got struct {
		Trigger struct {
			EventBatchingCondition struct {
				BatchSize   int `json:"BatchSize"`
				BatchWindow int `json:"BatchWindow"`
			} `json:"EventBatchingCondition"`
		} `json:"Trigger"`
	}
	parseJSON(t, runCLI(t, awsCLI("glue", "get-trigger", "--name", trigger)), &got)
	assert.Equal(t, 2, got.Trigger.EventBatchingCondition.BatchSize)
	assert.Equal(t, 900, got.Trigger.EventBatchingCondition.BatchWindow)

	rule := uniquename.New("glue-cli-event-rule")
	role := cliRoleAllowing(t, "events.amazonaws.com", "glue:notifyEvent")
	runCLI(t, awsCLI("events", "put-rule", "--name", rule, "--event-pattern", `{"source":["`+rule+`"]}`))
	runCLI(t, awsCLI("events", "put-targets", "--rule", rule, "--targets",
		`[{"Id":"workflow","Arn":"arn:aws:glue:us-east-1:123456789012:workflow/`+workflow+`","RoleArn":"`+role+`"}]`))
	t.Cleanup(func() {
		runCLI(t, awsCLI("events", "remove-targets", "--rule", rule, "--ids", "workflow"))
		runCLI(t, awsCLI("events", "delete-rule", "--name", rule))
	})
	var ids []string
	for range 2 {
		var put struct {
			Entries []struct {
				EventId string `json:"EventId"`
			} `json:"Entries"`
		}
		parseJSON(t, runCLI(t, awsCLI("events", "put-events", "--entries",
			`[{"Source":"`+rule+`","DetailType":"Object Created","Detail":"{\"key\":\"input.csv\"}"}]`)), &put)
		require.Len(t, put.Entries, 1)
		ids = append(ids, put.Entries[0].EventId)
	}

	var runs struct {
		Runs []struct {
			Status                      string            `json:"Status"`
			WorkflowRunProperties       map[string]string `json:"WorkflowRunProperties"`
			StartingEventBatchCondition struct {
				BatchSize int `json:"BatchSize"`
			} `json:"StartingEventBatchCondition"`
		} `json:"Runs"`
	}
	require.Eventually(t, func() bool {
		parseJSON(t, runCLI(t, awsCLI("glue", "get-workflow-runs", "--name", workflow)), &runs)
		return len(runs.Runs) == 1 && runs.Runs[0].Status != "RUNNING"
	}, glueJobRunCompletionBudget, 250*time.Millisecond)
	assert.Equal(t, "COMPLETED", runs.Runs[0].Status)
	assert.Equal(t, "["+ids[0]+", "+ids[1]+"]", runs.Runs[0].WorkflowRunProperties["aws:eventIds"])
	assert.Equal(t, 2, runs.Runs[0].StartingEventBatchCondition.BatchSize)
}
