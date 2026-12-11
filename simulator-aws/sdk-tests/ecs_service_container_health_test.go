package aws_sdk_test

import (
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ecs"
	ecstypes "github.com/aws/aws-sdk-go-v2/service/ecs/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestECS_ServiceReplacesATaskWhoseContainerHealthCheckFails runs a service
// whose essential container fails its health check: the service scheduler
// starts a replacement and stops the unhealthy task with the container health
// check's stopped reason. Amazon ECS offers no waiter for a service's first
// task, so the test lists the service's tasks until one appears.
func TestECS_ServiceReplacesATaskWhoseContainerHealthCheckFails(t *testing.T) {
	t.Parallel()
	client := ecsClient()
	const cluster = "container-health-cluster"
	const serviceName = "container-health-svc"
	_, err := client.CreateCluster(ctx, &ecs.CreateClusterInput{ClusterName: aws.String(cluster)})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = client.DeleteCluster(ctx, &ecs.DeleteClusterInput{Cluster: aws.String(cluster)})
	})
	registered, err := client.RegisterTaskDefinition(ctx, &ecs.RegisterTaskDefinitionInput{
		Family: aws.String("container-health-task"),
		ContainerDefinitions: []ecstypes.ContainerDefinition{{
			StopTimeout: aws.Int32(2),
			Name:        aws.String("app"),
			Image:       aws.String(ecsDependencyImage),
			Command:     []string{"sleep", "3600"},
			Essential:   aws.Bool(true),
			Memory:      aws.Int32(64),
			HealthCheck: &ecstypes.HealthCheck{
				Command:  []string{"CMD-SHELL", "exit 1"},
				Interval: aws.Int32(5),
				Timeout:  aws.Int32(2),
				Retries:  aws.Int32(1),
			},
		}},
	})
	require.NoError(t, err)
	_, err = client.CreateService(ctx, &ecs.CreateServiceInput{
		Cluster:        aws.String(cluster),
		ServiceName:    aws.String(serviceName),
		TaskDefinition: registered.TaskDefinition.TaskDefinitionArn,
		DesiredCount:   aws.Int32(1),
	})
	require.NoError(t, err)
	cleanupECSService(t, client, cluster, serviceName)

	var first string
	require.Eventually(t, func() bool {
		listed, err := client.ListTasks(ctx, &ecs.ListTasksInput{Cluster: aws.String(cluster), ServiceName: aws.String(serviceName)})
		require.NoError(t, err)
		if len(listed.TaskArns) == 0 {
			return false
		}
		first = listed.TaskArns[0]
		return true
	}, 60*time.Second, time.Second, "the service started no task")

	stopped, err := ecs.NewTasksStoppedWaiter(client, func(o *ecs.TasksStoppedWaiterOptions) {
		o.MinDelay = waiterMinDelay
		o.MaxDelay = waiterMaxDelay
	}).WaitForOutput(ctx, &ecs.DescribeTasksInput{Cluster: aws.String(cluster), Tasks: []string{first}}, 3*time.Minute)
	require.NoError(t, err)
	require.Len(t, stopped.Tasks, 1)
	task := stopped.Tasks[0]
	assert.Equal(t, "Task failed container health checks", aws.ToString(task.StoppedReason))
	assert.Equal(t, ecstypes.TaskStopCodeServiceSchedulerInitiated, task.StopCode)
	assert.Equal(t, ecstypes.HealthStatusUnhealthy, task.HealthStatus)
}
