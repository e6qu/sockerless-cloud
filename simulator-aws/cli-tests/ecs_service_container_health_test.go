package aws_cli_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A service created with `aws ecs create-service` whose essential container
// fails its health check has the unhealthy task replaced: `aws ecs wait
// tasks-stopped` returns for it, and `describe-tasks` reports the container
// health check's stopped reason. Amazon ECS offers no wait for a service's
// first task, so the test lists the service's tasks until one appears.
func TestECS_CLI_ServiceReplacesATaskWhoseContainerHealthCheckFails(t *testing.T) {
	t.Parallel()
	const cluster = "cli-container-health"
	const service = "cli-container-health-svc"
	runCLI(t, awsCLI("ecs", "create-cluster", "--cluster-name", cluster))
	t.Cleanup(func() { runCLI(t, awsCLI("ecs", "delete-cluster", "--cluster", cluster)) })
	var registered struct {
		TaskDefinition struct {
			TaskDefinitionArn string `json:"taskDefinitionArn"`
		} `json:"taskDefinition"`
	}
	parseJSON(t, runCLI(t, awsCLI("ecs", "register-task-definition", "--family", "cli-container-health",
		"--container-definitions", `[{"name":"app","image":"mirror.gcr.io/library/busybox:latest","memory":64,"essential":true,`+
			`"stopTimeout":2,"command":["sleep","3600"],`+
			`"healthCheck":{"command":["CMD-SHELL","exit 1"],"interval":5,"timeout":2,"retries":1}}]`,
		"--output", "json")), &registered)
	runCLI(t, awsCLI("ecs", "create-service", "--cluster", cluster, "--service-name", service,
		"--task-definition", registered.TaskDefinition.TaskDefinitionArn, "--desired-count", "1"))
	t.Cleanup(func() {
		runCLI(t, awsCLI("ecs", "delete-service", "--cluster", cluster, "--service", service, "--force"))
		runCLI(t, awsCLI("ecs", "wait", "services-inactive", "--cluster", cluster, "--services", service))
	})

	var listed struct {
		TaskArns []string `json:"taskArns"`
	}
	require.Eventually(t, func() bool {
		parseJSON(t, runCLI(t, awsCLI("ecs", "list-tasks", "--cluster", cluster, "--service-name", service, "--output", "json")), &listed)
		return len(listed.TaskArns) > 0
	}, 60*time.Second, time.Second, "the service started no task")
	first := listed.TaskArns[0]

	runCLI(t, awsCLI("ecs", "wait", "tasks-stopped", "--cluster", cluster, "--tasks", first))
	var described struct {
		Tasks []struct {
			StoppedReason string `json:"stoppedReason"`
			StopCode      string `json:"stopCode"`
			HealthStatus  string `json:"healthStatus"`
		} `json:"tasks"`
	}
	parseJSON(t, runCLI(t, awsCLI("ecs", "describe-tasks", "--cluster", cluster, "--tasks", first, "--output", "json")), &described)
	require.Len(t, described.Tasks, 1)
	assert.Equal(t, "Task failed container health checks", described.Tasks[0].StoppedReason)
	assert.Equal(t, "ServiceSchedulerInitiated", described.Tasks[0].StopCode)
	assert.Equal(t, "UNHEALTHY", described.Tasks[0].HealthStatus)
}
