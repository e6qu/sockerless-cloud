package aws_sdk_test

import (
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/eventbridge"
	ebtypes "github.com/aws/aws-sdk-go-v2/service/eventbridge/types"
	"github.com/aws/aws-sdk-go-v2/service/glue"
	gluetypes "github.com/aws/aws-sdk-go-v2/service/glue/types"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// glueEventWorkflow creates a workflow whose activated EVENT trigger starts
// job under condition, and an Amazon EventBridge rule matching events from
// the rule's own name that targets the workflow as a role allowing
// glue:notifyEvent. It answers the workflow and the rule.
func glueEventWorkflow(t *testing.T, c *glue.Client, job string, condition *gluetypes.EventBatchingCondition) (string, string) {
	t.Helper()
	workflow := uniquename.New("glue-event-wf")
	_, err := c.CreateWorkflow(ctx, &glue.CreateWorkflowInput{Name: aws.String(workflow)})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = c.DeleteWorkflow(ctx, &glue.DeleteWorkflowInput{Name: aws.String(workflow)}) })
	trigger := uniquename.New("glue-event-start")
	_, err = c.CreateTrigger(ctx, &glue.CreateTriggerInput{
		Name: aws.String(trigger), WorkflowName: aws.String(workflow), Type: gluetypes.TriggerTypeEvent,
		StartOnCreation: true, EventBatchingCondition: condition,
		Actions: []gluetypes.Action{{JobName: aws.String(job)}},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = c.DeleteTrigger(ctx, &glue.DeleteTriggerInput{Name: aws.String(trigger)}) })
	got, err := c.GetTrigger(ctx, &glue.GetTriggerInput{Name: aws.String(trigger)})
	require.NoError(t, err)
	require.NotNil(t, got.Trigger.EventBatchingCondition)
	assert.Equal(t, condition.BatchSize, got.Trigger.EventBatchingCondition.BatchSize)

	rule := uniquename.New("glue-event-rule")
	role := createServiceRole(t, uniquename.New("glue-event-role"), "events.amazonaws.com", "glue:notifyEvent")
	putEventBridgeTarget(t, rule, ebtypes.Target{
		Id: aws.String("workflow"), Arn: aws.String("arn:aws:glue:us-east-1:123456789012:workflow/" + workflow), RoleArn: aws.String(role),
	})
	return workflow, rule
}

func putGlueEvent(t *testing.T, source string) string {
	t.Helper()
	out, err := eventbridgeClient().PutEvents(ctx, &eventbridge.PutEventsInput{Entries: []ebtypes.PutEventsRequestEntry{{
		Source: aws.String(source), DetailType: aws.String("Object Created"), Detail: aws.String(`{"key":"input.csv"}`),
	}}})
	require.NoError(t, err)
	require.Zero(t, out.FailedEntryCount)
	return aws.ToString(out.Entries[0].EventId)
}

// glueOnlyWorkflowRun waits for the workflow's single run to settle.
func glueOnlyWorkflowRun(t *testing.T, c *glue.Client, workflow string) gluetypes.WorkflowRun {
	t.Helper()
	var runID string
	require.Eventually(t, func() bool {
		runs, err := c.GetWorkflowRuns(ctx, &glue.GetWorkflowRunsInput{Name: aws.String(workflow)})
		require.NoError(t, err)
		if len(runs.Runs) != 1 {
			return false
		}
		runID = aws.ToString(runs.Runs[0].WorkflowRunId)
		return true
	}, 30*time.Second, 250*time.Millisecond, "an event must start one run of %s", workflow)
	return glueSettledWorkflowRun(t, c, workflow, runID)
}

// TestGlue_EventTriggerStartsAWorkflowRunPerBatch sends two Amazon EventBridge
// events to a workflow whose EVENT trigger batches two: the second starts one
// run whose aws:eventIds run property lists both events, and whose
// StartingEventBatchCondition names the batch size.
func TestGlue_EventTriggerStartsAWorkflowRunPerBatch(t *testing.T) {
	t.Parallel()
	ensureGluePythonShellImage(t)
	c := glueClient()
	job := glueScriptJob(t, c, glueScriptBucket(t), uniquename.New("glue-event-job"), "print('batched')\n", nil)
	workflow, rule := glueEventWorkflow(t, c, job, &gluetypes.EventBatchingCondition{BatchSize: aws.Int32(2), BatchWindow: aws.Int32(900)})

	first := putGlueEvent(t, rule)
	runs, err := c.GetWorkflowRuns(ctx, &glue.GetWorkflowRunsInput{Name: aws.String(workflow)})
	require.NoError(t, err)
	assert.Empty(t, runs.Runs, "one event of a batch of two starts no run")
	second := putGlueEvent(t, rule)

	run := glueOnlyWorkflowRun(t, c, workflow)
	assert.Equal(t, gluetypes.WorkflowRunStatusCompleted, run.Status)
	assert.Equal(t, "["+first+", "+second+"]", run.WorkflowRunProperties["aws:eventIds"])
	require.NotNil(t, run.StartingEventBatchCondition)
	assert.Equal(t, int32(2), aws.ToInt32(run.StartingEventBatchCondition.BatchSize))
	assert.Nil(t, run.StartingEventBatchCondition.BatchWindow)
	require.NotNil(t, run.Statistics)
	assert.Equal(t, int32(1), run.Statistics.SucceededActions)

	_, err = c.CreateTrigger(ctx, &glue.CreateTriggerInput{
		Name: aws.String(uniquename.New("glue-event-oversized")), WorkflowName: aws.String(workflow), Type: gluetypes.TriggerTypeEvent,
		EventBatchingCondition: &gluetypes.EventBatchingCondition{BatchSize: aws.Int32(101)},
		Actions:                []gluetypes.Action{{JobName: aws.String(job)}},
	})
	var invalid *gluetypes.InvalidInputException
	require.ErrorAs(t, err, &invalid)
}

// TestGlue_EventTriggerBatchWindowStartsTheRun sends one event to a workflow
// whose EVENT trigger batches five events in a one-second window: the window,
// opened by the event, starts the run with the one event.
func TestGlue_EventTriggerBatchWindowStartsTheRun(t *testing.T) {
	t.Parallel()
	ensureGluePythonShellImage(t)
	c := glueClient()
	job := glueScriptJob(t, c, glueScriptBucket(t), uniquename.New("glue-event-window-job"), "print('windowed')\n", nil)
	workflow, rule := glueEventWorkflow(t, c, job, &gluetypes.EventBatchingCondition{BatchSize: aws.Int32(5), BatchWindow: aws.Int32(1)})

	only := putGlueEvent(t, rule)
	run := glueOnlyWorkflowRun(t, c, workflow)
	assert.Equal(t, gluetypes.WorkflowRunStatusCompleted, run.Status)
	assert.Equal(t, "["+only+"]", run.WorkflowRunProperties["aws:eventIds"])
	require.NotNil(t, run.StartingEventBatchCondition)
	assert.Equal(t, int32(1), aws.ToInt32(run.StartingEventBatchCondition.BatchWindow))
	assert.Nil(t, run.StartingEventBatchCondition.BatchSize)
}
