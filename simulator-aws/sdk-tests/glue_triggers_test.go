package aws_sdk_test

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs"
	"github.com/aws/aws-sdk-go-v2/service/glue"
	gluetypes "github.com/aws/aws-sdk-go-v2/service/glue/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// glueScriptJob creates a Python shell job running script and answers its name.
func glueScriptJob(t *testing.T, c *glue.Client, bucket, name, script string, defaults map[string]string) string {
	t.Helper()
	_, err := s3Client().PutObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String(bucket), Key: aws.String(name + ".py"), Body: bytes.NewReader([]byte(script)),
	})
	require.NoError(t, err)
	_, err = c.CreateJob(ctx, &glue.CreateJobInput{
		Name: aws.String(name),
		Role: aws.String(createServiceRole(t, uniquename.New("glue"), "glue.amazonaws.com", "s3:GetObject")),
		Command: &gluetypes.JobCommand{
			Name:           aws.String("pythonshell"),
			ScriptLocation: aws.String("s3://" + bucket + "/" + name + ".py"),
		},
		DefaultArguments: defaults,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = c.DeleteJob(ctx, &glue.DeleteJobInput{JobName: aws.String(name)}) })
	return name
}

func glueScriptBucket(t *testing.T) string {
	t.Helper()
	bucket := uniquename.New("glue-trigger-scripts")
	_, err := s3Client().CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket)})
	require.NoError(t, err)
	return bucket
}

// glueOnlyRun waits for job's single run to reach a terminal state and answers it.
func glueOnlyRun(t *testing.T, c *glue.Client, job string) gluetypes.JobRun {
	t.Helper()
	var run gluetypes.JobRun
	require.Eventually(t, func() bool {
		runs, err := c.GetJobRuns(ctx, &glue.GetJobRunsInput{JobName: aws.String(job)})
		require.NoError(t, err)
		if len(runs.JobRuns) != 1 {
			return false
		}
		run = runs.JobRuns[0]
		switch run.JobRunState {
		case gluetypes.JobRunStateRunning, gluetypes.JobRunStateStarting, gluetypes.JobRunStateStopping:
			return false
		}
		return true
	}, glueJobRunCompletionBudget, 100*time.Millisecond)
	return run
}

// TestGlue_OnDemandTriggerStartsAConditionalChain starts an ON_DEMAND trigger,
// whose job run takes the trigger's arguments over the job's defaults, and
// sees the run's success fire a CONDITIONAL trigger watching it.
func TestGlue_OnDemandTriggerStartsAConditionalChain(t *testing.T) {
	t.Parallel()
	ensureGluePythonShellImage(t)
	c := glueClient()
	bucket := glueScriptBucket(t)
	first := glueScriptJob(t, c, bucket, uniquename.New("glue-first"),
		"import sys\nprint(' '.join(sys.argv[1:]))\n",
		map[string]string{"--greeting": "default", "--kept": "yes"})
	second := glueScriptJob(t, c, bucket, uniquename.New("glue-second"), "print('second ran')\n", nil)

	onDemand := uniquename.New("glue-on-demand")
	_, err := c.CreateTrigger(ctx, &glue.CreateTriggerInput{
		Name: aws.String(onDemand), Type: gluetypes.TriggerTypeOnDemand,
		Actions: []gluetypes.Action{{JobName: aws.String(first), Arguments: map[string]string{"--greeting": "triggered"}, Timeout: aws.Int32(30)}},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = c.DeleteTrigger(ctx, &glue.DeleteTriggerInput{Name: aws.String(onDemand)}) })
	conditional := uniquename.New("glue-conditional")
	_, err = c.CreateTrigger(ctx, &glue.CreateTriggerInput{
		Name: aws.String(conditional), Type: gluetypes.TriggerTypeConditional, StartOnCreation: true,
		Predicate: &gluetypes.Predicate{Conditions: []gluetypes.Condition{{
			LogicalOperator: gluetypes.LogicalOperatorEquals, JobName: aws.String(first), State: gluetypes.JobRunStateSucceeded,
		}}},
		Actions: []gluetypes.Action{{JobName: aws.String(second)}},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = c.DeleteTrigger(ctx, &glue.DeleteTriggerInput{Name: aws.String(conditional)}) })

	_, err = c.StartTrigger(ctx, &glue.StartTriggerInput{Name: aws.String(onDemand)})
	require.NoError(t, err)
	got, err := c.GetTrigger(ctx, &glue.GetTriggerInput{Name: aws.String(onDemand)})
	require.NoError(t, err)
	assert.Equal(t, gluetypes.TriggerStateCreated, got.Trigger.State)

	run := glueOnlyRun(t, c, first)
	require.Equal(t, gluetypes.JobRunStateSucceeded, run.JobRunState, aws.ToString(run.ErrorMessage))
	assert.Equal(t, onDemand, aws.ToString(run.TriggerName))
	assert.Equal(t, int32(30), aws.ToInt32(run.Timeout))
	assert.Equal(t, map[string]string{"--greeting": "triggered"}, run.Arguments)
	events, err := cwLogsClient().GetLogEvents(ctx, &cloudwatchlogs.GetLogEventsInput{
		LogGroupName: aws.String("/aws-glue/jobs/output"), LogStreamName: run.Id, StartFromHead: aws.Bool(true),
	})
	require.NoError(t, err)
	var lines []string
	for _, e := range events.Events {
		lines = append(lines, aws.ToString(e.Message))
	}
	assert.Contains(t, strings.Join(lines, "\n"), "--greeting triggered --kept yes")

	chained := glueOnlyRun(t, c, second)
	assert.Equal(t, gluetypes.JobRunStateSucceeded, chained.JobRunState, aws.ToString(chained.ErrorMessage))
	assert.Equal(t, conditional, aws.ToString(chained.TriggerName))
}

// TestGlue_TriggerRefusals refuses StartOnCreation on an ON_DEMAND trigger and
// an ON_DEMAND trigger whose action names no job.
func TestGlue_TriggerRefusals(t *testing.T) {
	t.Parallel()
	c := glueClient()
	_, err := c.CreateTrigger(ctx, &glue.CreateTriggerInput{
		Name: aws.String(uniquename.New("glue-on-demand")), Type: gluetypes.TriggerTypeOnDemand, StartOnCreation: true,
		Actions: []gluetypes.Action{{JobName: aws.String("absent")}},
	})
	var invalid *gluetypes.InvalidInputException
	require.ErrorAs(t, err, &invalid)

	name := uniquename.New("glue-on-demand")
	_, err = c.CreateTrigger(ctx, &glue.CreateTriggerInput{
		Name: aws.String(name), Type: gluetypes.TriggerTypeOnDemand,
		Actions: []gluetypes.Action{{JobName: aws.String(uniquename.New("glue-absent"))}},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = c.DeleteTrigger(ctx, &glue.DeleteTriggerInput{Name: aws.String(name)}) })
	_, err = c.StartTrigger(ctx, &glue.StartTriggerInput{Name: aws.String(name)})
	var missing *gluetypes.EntityNotFoundException
	require.ErrorAs(t, err, &missing)
}

// TestGlue_BatchStopJobRunStopsTheRun stops a run whose script would sleep for
// ten minutes: the run ends STOPPED, and its job keeps the default timeout.
func TestGlue_BatchStopJobRunStopsTheRun(t *testing.T) {
	t.Parallel()
	ensureGluePythonShellImage(t)
	c := glueClient()
	job := glueScriptJob(t, c, glueScriptBucket(t), uniquename.New("glue-sleeper"), "import time\ntime.sleep(600)\n", nil)
	got, err := c.GetJob(ctx, &glue.GetJobInput{JobName: aws.String(job)})
	require.NoError(t, err)
	assert.Equal(t, int32(2880), aws.ToInt32(got.Job.Timeout))

	_, err = c.StartJobRun(ctx, &glue.StartJobRunInput{JobName: aws.String(job), Timeout: aws.Int32(10081)})
	var invalid *gluetypes.InvalidInputException
	require.ErrorAs(t, err, &invalid)

	started, err := c.StartJobRun(ctx, &glue.StartJobRunInput{JobName: aws.String(job)})
	require.NoError(t, err)
	stopped, err := c.BatchStopJobRun(ctx, &glue.BatchStopJobRunInput{JobName: aws.String(job), JobRunIds: []string{aws.ToString(started.JobRunId)}})
	require.NoError(t, err)
	require.Len(t, stopped.SuccessfulSubmissions, 1)
	run := glueOnlyRun(t, c, job)
	assert.Equal(t, gluetypes.JobRunStateStopped, run.JobRunState)
	assert.Less(t, run.ExecutionTime, int32(600))
}

// TestGlue_ScheduledTriggerStartsItsJob activates a SCHEDULED trigger that
// fires every minute and sees its action's run carry the trigger's name; once
// the trigger stops, the job runs no more.
func TestGlue_ScheduledTriggerStartsItsJob(t *testing.T) {
	t.Parallel()
	ensureGluePythonShellImage(t)
	c := glueClient()
	job := glueScriptJob(t, c, glueScriptBucket(t), uniquename.New("glue-scheduled"), "print('scheduled')\n", nil)

	_, err := c.CreateTrigger(ctx, &glue.CreateTriggerInput{
		Name: aws.String(uniquename.New("glue-rate")), Type: gluetypes.TriggerTypeScheduled,
		Schedule: aws.String("rate(1 minute)"), Actions: []gluetypes.Action{{JobName: aws.String(job)}},
	})
	var invalid *gluetypes.InvalidInputException
	require.ErrorAs(t, err, &invalid)

	trigger := uniquename.New("glue-every-minute")
	_, err = c.CreateTrigger(ctx, &glue.CreateTriggerInput{
		Name: aws.String(trigger), Type: gluetypes.TriggerTypeScheduled, StartOnCreation: true,
		Schedule: aws.String("cron(* * * * ? *)"), Actions: []gluetypes.Action{{JobName: aws.String(job)}},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = c.DeleteTrigger(ctx, &glue.DeleteTriggerInput{Name: aws.String(trigger)}) })

	require.Eventually(t, func() bool {
		runs, err := c.GetJobRuns(ctx, &glue.GetJobRunsInput{JobName: aws.String(job)})
		require.NoError(t, err)
		return len(runs.JobRuns) > 0
	}, 2*time.Minute, time.Second)
	_, err = c.StopTrigger(ctx, &glue.StopTriggerInput{Name: aws.String(trigger)})
	require.NoError(t, err)

	run := glueOnlyRun(t, c, job)
	assert.Equal(t, gluetypes.JobRunStateSucceeded, run.JobRunState)
	assert.Equal(t, trigger, aws.ToString(run.TriggerName))
	got, err := c.GetTrigger(ctx, &glue.GetTriggerInput{Name: aws.String(trigger)})
	require.NoError(t, err)
	assert.Equal(t, gluetypes.TriggerStateDeactivated, got.Trigger.State)
}

// glueSettledWorkflowRun waits for a workflow run to leave RUNNING and
// STOPPING and answers it.
func glueSettledWorkflowRun(t *testing.T, c *glue.Client, workflow, runID string) gluetypes.WorkflowRun {
	t.Helper()
	var run gluetypes.WorkflowRun
	require.Eventually(t, func() bool {
		got, err := c.GetWorkflowRun(ctx, &glue.GetWorkflowRunInput{Name: aws.String(workflow), RunId: aws.String(runID)})
		require.NoError(t, err)
		run = *got.Run
		return run.Status != gluetypes.WorkflowRunStatusRunning && run.Status != gluetypes.WorkflowRunStatusStopping
	}, glueJobRunCompletionBudget, 250*time.Millisecond)
	return run
}

// TestGlue_WorkflowRunFiresItsTriggerGraph starts a workflow whose ON_DEMAND
// trigger starts one job and whose CONDITIONAL trigger starts a second on the
// first's success: the run completes with both actions succeeded, and each
// job run receives the workflow's name and run ID.
func TestGlue_WorkflowRunFiresItsTriggerGraph(t *testing.T) {
	t.Parallel()
	ensureGluePythonShellImage(t)
	c := glueClient()
	bucket := glueScriptBucket(t)
	first := glueScriptJob(t, c, bucket, uniquename.New("glue-wf-first"), "print('first')\n", nil)
	second := glueScriptJob(t, c, bucket, uniquename.New("glue-wf-second"), "import sys\nprint(' '.join(sys.argv[1:]))\n", nil)

	workflow := uniquename.New("glue-wf")
	_, err := c.CreateWorkflow(ctx, &glue.CreateWorkflowInput{
		Name: aws.String(workflow), DefaultRunProperties: map[string]string{"env": "test", "k": "default"},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = c.DeleteWorkflow(ctx, &glue.DeleteWorkflowInput{Name: aws.String(workflow)}) })
	start := uniquename.New("glue-wf-start")
	_, err = c.CreateTrigger(ctx, &glue.CreateTriggerInput{
		Name: aws.String(start), WorkflowName: aws.String(workflow), Type: gluetypes.TriggerTypeOnDemand,
		Actions: []gluetypes.Action{{JobName: aws.String(first)}},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = c.DeleteTrigger(ctx, &glue.DeleteTriggerInput{Name: aws.String(start)}) })
	then := uniquename.New("glue-wf-then")
	_, err = c.CreateTrigger(ctx, &glue.CreateTriggerInput{
		Name: aws.String(then), WorkflowName: aws.String(workflow), Type: gluetypes.TriggerTypeConditional,
		StartOnCreation: true,
		Predicate: &gluetypes.Predicate{Conditions: []gluetypes.Condition{{
			LogicalOperator: gluetypes.LogicalOperatorEquals, JobName: aws.String(first), State: gluetypes.JobRunStateSucceeded,
		}}},
		Actions: []gluetypes.Action{{JobName: aws.String(second)}},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = c.DeleteTrigger(ctx, &glue.DeleteTriggerInput{Name: aws.String(then)}) })

	started, err := c.StartWorkflowRun(ctx, &glue.StartWorkflowRunInput{
		Name: aws.String(workflow), RunProperties: map[string]string{"k": "run"},
	})
	require.NoError(t, err)
	runID := aws.ToString(started.RunId)
	run := glueSettledWorkflowRun(t, c, workflow, runID)
	assert.Equal(t, gluetypes.WorkflowRunStatusCompleted, run.Status)
	assert.Equal(t, map[string]string{"env": "test", "k": "run"}, run.WorkflowRunProperties)
	require.NotNil(t, run.Statistics)
	assert.Equal(t, int32(2), run.Statistics.TotalActions)
	assert.Equal(t, int32(2), run.Statistics.SucceededActions)
	assert.NotNil(t, run.CompletedOn)

	chained := glueOnlyRun(t, c, second)
	assert.Equal(t, then, aws.ToString(chained.TriggerName))
	assert.Equal(t, workflow, chained.Arguments["--WORKFLOW_NAME"])
	assert.Equal(t, runID, chained.Arguments["--WORKFLOW_RUN_ID"])

	got, err := c.GetWorkflow(ctx, &glue.GetWorkflowInput{Name: aws.String(workflow)})
	require.NoError(t, err)
	require.NotNil(t, got.Workflow.LastRun)
	assert.Equal(t, runID, aws.ToString(got.Workflow.LastRun.WorkflowRunId))
}

// TestGlue_WorkflowRunStopsAndHonoursMaxConcurrentRuns starts a workflow whose
// job sleeps: a second run past MaxConcurrentRuns is refused, and stopping
// the run stops its job run and settles the run STOPPED.
func TestGlue_WorkflowRunStopsAndHonoursMaxConcurrentRuns(t *testing.T) {
	t.Parallel()
	ensureGluePythonShellImage(t)
	c := glueClient()
	sleeper := glueScriptJob(t, c, glueScriptBucket(t), uniquename.New("glue-wf-sleeper"), "import time\ntime.sleep(600)\n", nil)

	workflow := uniquename.New("glue-wf-single")
	_, err := c.CreateWorkflow(ctx, &glue.CreateWorkflowInput{Name: aws.String(workflow), MaxConcurrentRuns: aws.Int32(1)})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = c.DeleteWorkflow(ctx, &glue.DeleteWorkflowInput{Name: aws.String(workflow)}) })
	start := uniquename.New("glue-wf-start")
	_, err = c.CreateTrigger(ctx, &glue.CreateTriggerInput{
		Name: aws.String(start), WorkflowName: aws.String(workflow), Type: gluetypes.TriggerTypeOnDemand,
		Actions: []gluetypes.Action{{JobName: aws.String(sleeper)}},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = c.DeleteTrigger(ctx, &glue.DeleteTriggerInput{Name: aws.String(start)}) })

	started, err := c.StartWorkflowRun(ctx, &glue.StartWorkflowRunInput{Name: aws.String(workflow)})
	require.NoError(t, err)
	runID := aws.ToString(started.RunId)
	_, err = c.StartWorkflowRun(ctx, &glue.StartWorkflowRunInput{Name: aws.String(workflow)})
	var exceeded *gluetypes.ConcurrentRunsExceededException
	require.ErrorAs(t, err, &exceeded)

	running, err := c.GetWorkflowRun(ctx, &glue.GetWorkflowRunInput{Name: aws.String(workflow), RunId: aws.String(runID)})
	require.NoError(t, err)
	assert.Equal(t, gluetypes.WorkflowRunStatusRunning, running.Run.Status)
	assert.Equal(t, int32(1), running.Run.Statistics.RunningActions)

	_, err = c.StopWorkflowRun(ctx, &glue.StopWorkflowRunInput{Name: aws.String(workflow), RunId: aws.String(runID)})
	require.NoError(t, err)
	run := glueSettledWorkflowRun(t, c, workflow, runID)
	assert.Equal(t, gluetypes.WorkflowRunStatusStopped, run.Status)
	assert.Equal(t, int32(1), run.Statistics.StoppedActions)
	assert.Equal(t, gluetypes.JobRunStateStopped, glueOnlyRun(t, c, sleeper).JobRunState)
}

// TestGlue_TagsReachWorkflowsTriggersAndCrawlers tags, reads and untags a
// workflow, a trigger and a crawler by ARN, and refuses an ARN that names no
// resource.
func TestGlue_TagsReachWorkflowsTriggersAndCrawlers(t *testing.T) {
	t.Parallel()
	c := glueClient()
	workflow := uniquename.New("glue-tagged-wf")
	_, err := c.CreateWorkflow(ctx, &glue.CreateWorkflowInput{Name: aws.String(workflow), Tags: map[string]string{"team": "data"}})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = c.DeleteWorkflow(ctx, &glue.DeleteWorkflowInput{Name: aws.String(workflow)}) })
	trigger := uniquename.New("glue-tagged-trigger")
	_, err = c.CreateTrigger(ctx, &glue.CreateTriggerInput{
		Name: aws.String(trigger), Type: gluetypes.TriggerTypeOnDemand,
		Actions: []gluetypes.Action{{JobName: aws.String("any")}},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = c.DeleteTrigger(ctx, &glue.DeleteTriggerInput{Name: aws.String(trigger)}) })
	crawler := uniquename.New("glue-tagged-crawler")
	_, err = c.CreateCrawler(ctx, &glue.CreateCrawlerInput{
		Name: aws.String(crawler), Role: aws.String(serviceRole(t, "glue.amazonaws.com")),
		Targets: &gluetypes.CrawlerTargets{S3Targets: []gluetypes.S3Target{{Path: aws.String("s3://bucket/data/")}}},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = c.DeleteCrawler(ctx, &glue.DeleteCrawlerInput{Name: aws.String(crawler)}) })

	for kind, name := range map[string]string{"workflow": workflow, "trigger": trigger, "crawler": crawler} {
		arn := "arn:aws:glue:us-east-1:123456789012:" + kind + "/" + name
		_, err = c.TagResource(ctx, &glue.TagResourceInput{ResourceArn: aws.String(arn), TagsToAdd: map[string]string{"tier": "gold"}})
		require.NoError(t, err, kind)
		got, err := c.GetTags(ctx, &glue.GetTagsInput{ResourceArn: aws.String(arn)})
		require.NoError(t, err, kind)
		assert.Equal(t, "gold", got.Tags["tier"], kind)
		_, err = c.UntagResource(ctx, &glue.UntagResourceInput{ResourceArn: aws.String(arn), TagsToRemove: []string{"tier"}})
		require.NoError(t, err, kind)
		got, err = c.GetTags(ctx, &glue.GetTagsInput{ResourceArn: aws.String(arn)})
		require.NoError(t, err, kind)
		assert.NotContains(t, got.Tags, "tier", kind)
	}
	got, err := c.GetTags(ctx, &glue.GetTagsInput{ResourceArn: aws.String("arn:aws:glue:us-east-1:123456789012:workflow/" + workflow)})
	require.NoError(t, err)
	assert.Equal(t, "data", got.Tags["team"])

	_, err = c.GetTags(ctx, &glue.GetTagsInput{ResourceArn: aws.String("arn:aws:glue:us-east-1:123456789012:workflow/" + uniquename.New("absent"))})
	var missing *gluetypes.EntityNotFoundException
	require.ErrorAs(t, err, &missing)
}

// glueJobNode answers the UniqueId of the graph's JOB node for job.
func glueJobNode(t *testing.T, graph *gluetypes.WorkflowGraph, job string) string {
	t.Helper()
	require.NotNil(t, graph)
	for _, n := range graph.Nodes {
		if n.Type == gluetypes.NodeTypeJob && aws.ToString(n.Name) == job {
			return aws.ToString(n.UniqueId)
		}
	}
	t.Fatalf("the graph has no node for job %s", job)
	return ""
}

// TestGlue_WorkflowGraphAndResume reads a two-job workflow's graph, then
// resumes a completed run twice: from the first job, which reruns both jobs
// as the conditional trigger fires again, and from the second, which reruns
// it alone.
func TestGlue_WorkflowGraphAndResume(t *testing.T) {
	t.Parallel()
	ensureGluePythonShellImage(t)
	c := glueClient()
	bucket := glueScriptBucket(t)
	first := glueScriptJob(t, c, bucket, uniquename.New("glue-resume-first"), "print('first')\n", nil)
	second := glueScriptJob(t, c, bucket, uniquename.New("glue-resume-second"), "print('second')\n", nil)

	workflow := uniquename.New("glue-resume-wf")
	_, err := c.CreateWorkflow(ctx, &glue.CreateWorkflowInput{Name: aws.String(workflow)})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = c.DeleteWorkflow(ctx, &glue.DeleteWorkflowInput{Name: aws.String(workflow)}) })
	for _, trigger := range []*glue.CreateTriggerInput{
		{
			Name: aws.String(uniquename.New("glue-resume-start")), WorkflowName: aws.String(workflow),
			Type: gluetypes.TriggerTypeOnDemand, Actions: []gluetypes.Action{{JobName: aws.String(first)}},
		},
		{
			Name: aws.String(uniquename.New("glue-resume-then")), WorkflowName: aws.String(workflow),
			Type: gluetypes.TriggerTypeConditional, StartOnCreation: true,
			Predicate: &gluetypes.Predicate{Conditions: []gluetypes.Condition{{
				LogicalOperator: gluetypes.LogicalOperatorEquals, JobName: aws.String(first), State: gluetypes.JobRunStateSucceeded,
			}}},
			Actions: []gluetypes.Action{{JobName: aws.String(second)}},
		},
	} {
		_, err = c.CreateTrigger(ctx, trigger)
		require.NoError(t, err)
		name := trigger.Name
		t.Cleanup(func() { _, _ = c.DeleteTrigger(ctx, &glue.DeleteTriggerInput{Name: name}) })
	}

	got, err := c.GetWorkflow(ctx, &glue.GetWorkflowInput{Name: aws.String(workflow), IncludeGraph: aws.Bool(true)})
	require.NoError(t, err)
	require.NotNil(t, got.Workflow.Graph)
	assert.Len(t, got.Workflow.Graph.Nodes, 4, "two triggers and two jobs")
	assert.Len(t, got.Workflow.Graph.Edges, 3, "start to first, first to then, then to second")

	started, err := c.StartWorkflowRun(ctx, &glue.StartWorkflowRunInput{Name: aws.String(workflow)})
	require.NoError(t, err)
	original := aws.ToString(started.RunId)
	assert.Equal(t, gluetypes.WorkflowRunStatusCompleted, glueSettledWorkflowRun(t, c, workflow, original).Status)
	withGraph, err := c.GetWorkflowRun(ctx, &glue.GetWorkflowRunInput{Name: aws.String(workflow), RunId: aws.String(original), IncludeGraph: aws.Bool(true)})
	require.NoError(t, err)
	firstNode := glueJobNode(t, withGraph.Run.Graph, first)
	secondNode := glueJobNode(t, withGraph.Run.Graph, second)
	for _, n := range withGraph.Run.Graph.Nodes {
		if n.Type == gluetypes.NodeTypeJob {
			assert.Len(t, n.JobDetails.JobRuns, 1, aws.ToString(n.Name))
		}
	}

	_, err = c.ResumeWorkflowRun(ctx, &glue.ResumeWorkflowRunInput{
		Name: aws.String(workflow), RunId: aws.String(original), NodeIds: []string{"wnode_absent"},
	})
	var invalid *gluetypes.InvalidInputException
	require.ErrorAs(t, err, &invalid)

	for _, tc := range []struct {
		node    string
		actions int32
	}{{firstNode, 2}, {secondNode, 1}} {
		resumed, err := c.ResumeWorkflowRun(ctx, &glue.ResumeWorkflowRunInput{
			Name: aws.String(workflow), RunId: aws.String(original), NodeIds: []string{tc.node},
		})
		require.NoError(t, err)
		assert.Equal(t, []string{tc.node}, resumed.NodeIds)
		run := glueSettledWorkflowRun(t, c, workflow, aws.ToString(resumed.RunId))
		assert.Equal(t, gluetypes.WorkflowRunStatusCompleted, run.Status)
		assert.Equal(t, original, aws.ToString(run.PreviousRunId))
		assert.Equal(t, tc.actions, run.Statistics.TotalActions)
		assert.Equal(t, tc.actions, run.Statistics.SucceededActions)
	}
}
