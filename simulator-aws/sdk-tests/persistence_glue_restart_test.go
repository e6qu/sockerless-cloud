package aws_sdk_test

import (
	"bytes"
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs"
	"github.com/aws/aws-sdk-go-v2/service/glue"
	gluetypes "github.com/aws/aws-sdk-go-v2/service/glue/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestRunningAWSGlueJobRunSurvivesSimulatorRestart_SDK restarts a persistent
// simulator while a Python shell job run sleeps between two lines of output.
// The restarted simulator adopts the run's environment: the run succeeds, and
// its output stream holds each line once.
func TestRunningAWSGlueJobRunSurvivesSimulatorRestart_SDK(t *testing.T) {
	t.Parallel()
	ensureGluePythonShellImage(t)
	stateDir := t.TempDir()
	tcpPort, udpPort := persistentSimulatorPorts(t)
	endpoint := fmt.Sprintf("http://127.0.0.1:%d", tcpPort)
	cmd := startPersistentSimulator(t, stateDir, tcpPort, udpPort, "docker")
	t.Cleanup(func() { shutdownSimulator(cmd) })

	cfg := persistentSDKConfig()
	clients := func() (*glue.Client, *cloudwatchlogs.Client) {
		return glue.NewFromConfig(cfg, func(o *glue.Options) { o.BaseEndpoint = aws.String(endpoint) }),
			cloudwatchlogs.NewFromConfig(cfg, func(o *cloudwatchlogs.Options) {
				o.BaseEndpoint = aws.String(fmt.Sprintf("http://logs.localhost:%d", tcpPort))
			})
	}
	glueAPI, logsAPI := clients()
	s3API := s3.NewFromConfig(cfg, func(o *s3.Options) { o.BaseEndpoint = aws.String(endpoint) })
	testCtx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()

	const bucket, jobName = "persistent-glue-scripts", "persistent-glue-job"
	_, err := s3API.CreateBucket(testCtx, &s3.CreateBucketInput{Bucket: aws.String(bucket)})
	require.NoError(t, err)
	_, err = s3API.PutObject(testCtx, &s3.PutObjectInput{
		Bucket: aws.String(bucket),
		Key:    aws.String("script.py"),
		Body: bytes.NewReader([]byte("import time\nprint('glue-restart-started', flush=True)\n" +
			"time.sleep(8)\nprint('glue-restart-finished', flush=True)\n")),
	})
	require.NoError(t, err)
	_, err = glueAPI.CreateJob(testCtx, &glue.CreateJobInput{
		Name: aws.String(jobName),
		Role: aws.String(persistentServiceRole(t, endpoint, "persistent-glue-job", "glue.amazonaws.com", "s3:GetObject")),
		Command: &gluetypes.JobCommand{
			Name:           aws.String("pythonshell"),
			ScriptLocation: aws.String("s3://" + bucket + "/script.py"),
		},
	})
	require.NoError(t, err)
	started, err := glueAPI.StartJobRun(testCtx, &glue.StartJobRunInput{JobName: aws.String(jobName)})
	require.NoError(t, err)
	runID := aws.ToString(started.JobRunId)

	output := func() []string {
		events, err := logsAPI.GetLogEvents(testCtx, &cloudwatchlogs.GetLogEventsInput{
			LogGroupName:  aws.String("/aws-glue/jobs/output"),
			LogStreamName: aws.String(runID),
			StartFromHead: aws.Bool(true),
		})
		if err != nil {
			return nil
		}
		var lines []string
		for _, e := range events.Events {
			lines = append(lines, aws.ToString(e.Message))
		}
		return lines
	}
	// Restart once the script prints its first line, so the run's environment
	// is up and still sleeping.
	require.Eventually(t, func() bool { return len(output()) > 0 }, workloadRestartBudget, waiterMinDelay,
		"the job run never wrote its first line")

	shutdownSimulator(cmd)
	cmd = startPersistentSimulator(t, stateDir, tcpPort, udpPort, "docker")
	glueAPI, logsAPI = clients()

	var state gluetypes.JobRunState
	require.Eventually(t, func() bool {
		run, err := glueAPI.GetJobRun(testCtx, &glue.GetJobRunInput{JobName: aws.String(jobName), RunId: aws.String(runID)})
		if err != nil {
			return false
		}
		state = run.JobRun.JobRunState
		return state != gluetypes.JobRunStateRunning
	}, workloadRestartBudget, waiterMinDelay, "the job run never ended after the restart")
	assert.Equal(t, gluetypes.JobRunStateSucceeded, state)
	assert.Equal(t, []string{"glue-restart-started", "glue-restart-finished"}, output())
}
