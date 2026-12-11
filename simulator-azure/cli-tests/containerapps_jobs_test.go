package azure_cli_test

import (
	"fmt"
	"os/exec"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestContainerAppsCLI_JobExecutionRunsItsReplicas drives `az containerapp
// job show`, `job start` and `job execution show` against a manual job with a
// parallelism, a replica completion count and a retry limit: `job show` reads
// the settings back, and the execution succeeds once its replicas complete.
func TestContainerAppsCLI_JobExecutionRunsItsReplicas(t *testing.T) {
	t.Parallel()
	env := startAzTLSSimulator(t)
	runCLI(t, env.command("cloud", "register", "-n", "sockerless-aca-jobs",
		"--endpoint-resource-manager", env.baseURL,
		"--endpoint-active-directory", env.baseURL+"/adfs",
		"--endpoint-active-directory-resource-id", "https://management.azure.com/",
		"--endpoint-active-directory-graph-resource-id", env.baseURL))
	runCLI(t, env.command("cloud", "set", "-n", "sockerless-aca-jobs"))
	runCLI(t, env.command("login", "--service-principal",
		"-u", "test-client-id", "-p", "test-client-secret",
		"--tenant", azLoginTenantID, "--allow-no-subscriptions"))
	t.Cleanup(func() { runCLI(t, env.command("logout")) })

	rg, job := "aca-jobs-cli-rg", "aca-jobs-cli-job"
	runCLI(t, env.command("group", "create", "-n", rg, "-l", "eastus", "-o", "json"))
	rest := func(method, url, body string, extra ...string) *exec.Cmd {
		args := []string{"rest", "--method", method, "--url", url, "-o", "json"}
		if body != "" {
			args = append(args, "--body", body)
		}
		return env.command(append(args, extra...)...)
	}
	jobURL := fmt.Sprintf("%s/subscriptions/%s/resourceGroups/%s/providers/Microsoft.App/jobs/%s?api-version=%s",
		env.baseURL, subscriptionID, rg, job, acaAPIVersion)
	azLongRunning(t, rest, "PUT", jobURL, `{
		"location": "eastus",
		"properties": {
			"configuration": {
				"triggerType": "Manual",
				"replicaTimeout": 60,
				"replicaRetryLimit": 1,
				"manualTriggerConfig": {"parallelism": 2, "replicaCompletionCount": 2}
			},
			"template": {
				"containers": [{"name": "worker", "image": "mirror.gcr.io/library/alpine:latest",
					"command": ["sh", "-c", "echo replica $HOSTNAME"]}]
			}
		}
	}`)
	t.Cleanup(func() { azLongRunning(t, rest, "DELETE", jobURL, "") })

	var shown struct {
		Properties struct {
			Configuration struct {
				ReplicaRetryLimit   int `json:"replicaRetryLimit"`
				ManualTriggerConfig struct {
					Parallelism            int `json:"parallelism"`
					ReplicaCompletionCount int `json:"replicaCompletionCount"`
				} `json:"manualTriggerConfig"`
			} `json:"configuration"`
		} `json:"properties"`
	}
	parseJSON(t, runCLI(t, env.command("containerapp", "job", "show", "-g", rg, "-n", job, "-o", "json")), &shown)
	assert.Equal(t, 1, shown.Properties.Configuration.ReplicaRetryLimit)
	assert.Equal(t, 2, shown.Properties.Configuration.ManualTriggerConfig.Parallelism)
	assert.Equal(t, 2, shown.Properties.Configuration.ManualTriggerConfig.ReplicaCompletionCount)

	var started struct {
		Name string `json:"name"`
	}
	parseJSON(t, runCLI(t, env.command("containerapp", "job", "start", "-g", rg, "-n", job, "-o", "json")), &started)
	require.NotEmpty(t, started.Name)

	var execution struct {
		Properties struct {
			Status  string `json:"status"`
			EndTime string `json:"endTime"`
		} `json:"properties"`
	}
	require.Eventually(t, func() bool {
		parseJSON(t, runCLI(t, env.command("containerapp", "job", "execution", "show", "-g", rg, "-n", job,
			"--job-execution-name", started.Name, "-o", "json")), &execution)
		return execution.Properties.EndTime != ""
	}, 2*time.Minute, time.Second, "the execution never ended")
	assert.Equal(t, "Succeeded", execution.Properties.Status)
}

// TestContainerAppsCLI_EventJobKeepsItsMinimumExecutions drives `az containerapp
// job show` and `job execution list` against an event-driven job whose scale
// keeps one execution running: `job show` reads the scale back, and the job
// starts that execution on its polling interval with no event to trigger it.
func TestContainerAppsCLI_EventJobKeepsItsMinimumExecutions(t *testing.T) {
	t.Parallel()
	env := startAzTLSSimulator(t)
	runCLI(t, env.command("cloud", "register", "-n", "sockerless-aca-event-jobs",
		"--endpoint-resource-manager", env.baseURL,
		"--endpoint-active-directory", env.baseURL+"/adfs",
		"--endpoint-active-directory-resource-id", "https://management.azure.com/",
		"--endpoint-active-directory-graph-resource-id", env.baseURL))
	runCLI(t, env.command("cloud", "set", "-n", "sockerless-aca-event-jobs"))
	runCLI(t, env.command("login", "--service-principal",
		"-u", "test-client-id", "-p", "test-client-secret",
		"--tenant", azLoginTenantID, "--allow-no-subscriptions"))
	t.Cleanup(func() { runCLI(t, env.command("logout")) })

	rg, job := "aca-event-jobs-cli-rg", "aca-event-jobs-cli-job"
	runCLI(t, env.command("group", "create", "-n", rg, "-l", "eastus", "-o", "json"))
	rest := func(method, url, body string, extra ...string) *exec.Cmd {
		args := []string{"rest", "--method", method, "--url", url, "-o", "json"}
		if body != "" {
			args = append(args, "--body", body)
		}
		return env.command(append(args, extra...)...)
	}
	jobURL := fmt.Sprintf("%s/subscriptions/%s/resourceGroups/%s/providers/Microsoft.App/jobs/%s?api-version=%s",
		env.baseURL, subscriptionID, rg, job, acaAPIVersion)
	azLongRunning(t, rest, "PUT", jobURL, `{
		"location": "eastus",
		"properties": {
			"configuration": {
				"triggerType": "Event",
				"replicaTimeout": 600,
				"eventTriggerConfig": {
					"parallelism": 1,
					"replicaCompletionCount": 1,
					"scale": {"minExecutions": 1, "maxExecutions": 2, "pollingInterval": 1}
				}
			},
			"template": {
				"containers": [{"name": "worker", "image": "mirror.gcr.io/library/alpine:latest",
					"command": ["sleep", "600"]}]
			}
		}
	}`)
	t.Cleanup(func() { azLongRunning(t, rest, "DELETE", jobURL, "") })

	var shown struct {
		Properties struct {
			Configuration struct {
				TriggerType        string `json:"triggerType"`
				EventTriggerConfig struct {
					Scale struct {
						MinExecutions   int `json:"minExecutions"`
						MaxExecutions   int `json:"maxExecutions"`
						PollingInterval int `json:"pollingInterval"`
					} `json:"scale"`
				} `json:"eventTriggerConfig"`
			} `json:"configuration"`
		} `json:"properties"`
	}
	parseJSON(t, runCLI(t, env.command("containerapp", "job", "show", "-g", rg, "-n", job, "-o", "json")), &shown)
	assert.Equal(t, "Event", shown.Properties.Configuration.TriggerType)
	assert.Equal(t, 1, shown.Properties.Configuration.EventTriggerConfig.Scale.MinExecutions)
	assert.Equal(t, 2, shown.Properties.Configuration.EventTriggerConfig.Scale.MaxExecutions)
	assert.Equal(t, 1, shown.Properties.Configuration.EventTriggerConfig.Scale.PollingInterval)

	var executions []struct {
		Properties struct {
			Status string `json:"status"`
		} `json:"properties"`
	}
	// Container Apps reports what the job started only through the execution
	// list, which the job changes on its polling interval.
	require.Eventually(t, func() bool {
		parseJSON(t, runCLI(t, env.command("containerapp", "job", "execution", "list", "-g", rg, "-n", job, "-o", "json")), &executions)
		return len(executions) > 0
	}, 2*time.Minute, time.Second, "the job never started its minimum execution")
	require.Len(t, executions, 1, "the job keeps one execution running, its minimum")
	assert.Equal(t, "Running", executions[0].Properties.Status)
}
