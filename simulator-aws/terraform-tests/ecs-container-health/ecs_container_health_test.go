package ecscontainerhealth_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/ecs"
	ecstypes "github.com/aws/aws-sdk-go-v2/service/ecs/types"
	"github.com/e6qu/sockerless-cloud/simulator-aws/terraform-tests/internal/tfsim"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestECSServiceContainerHealthTerraform applies an aws_ecs_service whose
// essential container's healthCheck always fails: the service scheduler
// stops the unhealthy task with the container health check's stopped reason.
// Amazon ECS offers no waiter for a service's first task, so the test lists
// the service's tasks until one appears.
func TestECSServiceContainerHealthTerraform(t *testing.T) {
	env := tfsim.Start(t, ".")
	ctx := context.Background()
	client := ecs.New(ecs.Options{Region: "us-east-1", BaseEndpoint: aws.String(env.Endpoint), HTTPClient: env.Client,
		Credentials: credentials.NewStaticCredentialsProvider("test", "test", "")})

	env.Terraform(t, "init")
	env.Terraform(t, "apply", "-auto-approve")
	t.Cleanup(func() { env.Terraform(t, "destroy", "-auto-approve") })
	var outputs map[string]struct {
		Value string `json:"value"`
	}
	require.NoError(t, json.Unmarshal(env.Terraform(t, "output", "-json"), &outputs))
	cluster, service := outputs["cluster"].Value, outputs["service"].Value

	var first string
	require.Eventually(t, func() bool {
		listed, err := client.ListTasks(ctx, &ecs.ListTasksInput{Cluster: aws.String(cluster), ServiceName: aws.String(service)})
		require.NoError(t, err)
		if len(listed.TaskArns) == 0 {
			return false
		}
		first = listed.TaskArns[0]
		return true
	}, 60*time.Second, time.Second, "the service started no task")

	stopped, err := ecs.NewTasksStoppedWaiter(client).WaitForOutput(ctx,
		&ecs.DescribeTasksInput{Cluster: aws.String(cluster), Tasks: []string{first}}, 3*time.Minute)
	require.NoError(t, err)
	require.Len(t, stopped.Tasks, 1)
	assert.Equal(t, "Task failed container health checks", aws.ToString(stopped.Tasks[0].StoppedReason))
	assert.Equal(t, ecstypes.TaskStopCodeServiceSchedulerInitiated, stopped.Tasks[0].StopCode)
}
