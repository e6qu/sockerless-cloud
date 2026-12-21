package azure_sdk_test

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/appcontainers/armappcontainers/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestContainerApps_CreateJob(t *testing.T) {
	t.Parallel()
	rgBody := `{"location":"eastus"}`
	rgReq, _ := http.NewRequestWithContext(ctx, "PUT",
		baseURL+"/subscriptions/"+subscriptionID+"/resourceGroups/aca-rg?api-version=2023-07-01",
		strings.NewReader(rgBody))
	rgReq.Header.Set("Content-Type", "application/json")
	rgReq.Header.Set("Authorization", simARMBearer)
	rgResp, err := http.DefaultClient.Do(rgReq)
	require.NoError(t, err)
	rgResp.Body.Close()

	job := map[string]any{
		"location": "eastus",
		"properties": map[string]any{
			"configuration": map[string]any{
				"triggerType":    "Manual",
				"replicaTimeout": 1,
			},
			"template": map[string]any{
				"containers": []map[string]any{
					{
						"name":  "worker",
						"image": "mirror.gcr.io/library/alpine:latest",
					},
				},
			},
		},
	}
	body, _ := json.Marshal(job)

	req, _ := http.NewRequestWithContext(ctx, "PUT",
		baseURL+"/subscriptions/"+subscriptionID+"/resourceGroups/aca-rg/providers/Microsoft.App/jobs/test-job?api-version=2024-03-01",
		strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", simARMBearer)

	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Contains(t, []int{200, 201}, resp.StatusCode)

	var result map[string]any
	data, _ := io.ReadAll(resp.Body)
	json.Unmarshal(data, &result)
	assert.Equal(t, "test-job", result["name"])
}

func TestContainerApps_StartJobInjectsLogs(t *testing.T) {
	t.Parallel()
	rgBody := `{"location":"eastus"}`
	rgReq, _ := http.NewRequestWithContext(ctx, "PUT",
		baseURL+"/subscriptions/"+subscriptionID+"/resourceGroups/aca-log-rg?api-version=2023-07-01",
		strings.NewReader(rgBody))
	rgReq.Header.Set("Content-Type", "application/json")
	rgReq.Header.Set("Authorization", simARMBearer)
	rgResp, err := http.DefaultClient.Do(rgReq)
	require.NoError(t, err)
	rgResp.Body.Close()

	job := map[string]any{
		"location": "eastus",
		"properties": map[string]any{
			"environmentId": acaLogsEnvironmentID(t),
			"configuration": map[string]any{
				"triggerType":    "Manual",
				"replicaTimeout": 60,
			},
			"template": map[string]any{
				"containers": []map[string]any{
					{"name": "worker", "image": "mirror.gcr.io/library/alpine:latest"},
				},
			},
		},
	}
	body, _ := json.Marshal(job)
	createReq, _ := http.NewRequestWithContext(ctx, "PUT",
		baseURL+"/subscriptions/"+subscriptionID+"/resourceGroups/aca-log-rg/providers/Microsoft.App/jobs/log-test-job?api-version=2024-03-01",
		strings.NewReader(string(body)))
	createReq.Header.Set("Content-Type", "application/json")
	createReq.Header.Set("Authorization", simARMBearer)
	createResp, err := http.DefaultClient.Do(createReq)
	require.NoError(t, err)
	createResp.Body.Close()

	startReq, _ := http.NewRequestWithContext(ctx, "POST",
		baseURL+"/subscriptions/"+subscriptionID+"/resourceGroups/aca-log-rg/providers/Microsoft.App/jobs/log-test-job/start?api-version=2024-03-01",
		strings.NewReader("{}"))
	startReq.Header.Set("Content-Type", "application/json")
	startReq.Header.Set("Authorization", simARMBearer)
	startResp, err := http.DefaultClient.Do(startReq)
	require.NoError(t, err)
	startResp.Body.Close()
	require.Equal(t, http.StatusAccepted, startResp.StatusCode)

	// Ingestion is asynchronous.
	kql := `ContainerAppSystemLogs_CL | where JobName_s == "log-test-job"`
	var result queryResponse
	require.Eventually(t, func() bool {
		result = queryWorkspace(t, acaLogsCustomerID(t), kql)
		return len(result.Tables) == 1 && len(result.Tables[0].Rows) >= 2
	}, 60*time.Second, 200*time.Millisecond)

	require.Len(t, result.Tables, 1)
	table := result.Tables[0]
	require.GreaterOrEqual(t, len(table.Rows), 2, "should have at least start and completion entries")

	logIdx := -1
	for i, col := range table.Columns {
		if col.Name == "Log_s" {
			logIdx = i
			break
		}
	}
	require.GreaterOrEqual(t, logIdx, 0)

	assert.True(t, strings.HasPrefix(table.Rows[0][logIdx].(string), "Started container '"),
		"the first event is the replica's container starting, got %v", table.Rows[0][logIdx])
	assert.Equal(t, "Execution completed successfully", table.Rows[1][logIdx])
}

func TestContainerApps_MultiContainerJobSharesLocalhost(t *testing.T) {
	t.Parallel()
	rg := "aca-pod-rg"
	rgBody := `{"location":"eastus"}`
	rgReq, _ := http.NewRequestWithContext(ctx, "PUT",
		baseURL+"/subscriptions/"+subscriptionID+"/resourceGroups/"+rg+"?api-version=2023-07-01",
		strings.NewReader(rgBody))
	rgReq.Header.Set("Content-Type", "application/json")
	rgReq.Header.Set("Authorization", simARMBearer)
	rgResp, err := http.DefaultClient.Do(rgReq)
	require.NoError(t, err)
	rgResp.Body.Close()

	jobName := "aca-pod-localhost"
	job := map[string]any{
		"location": "eastus",
		"properties": map[string]any{
			"environmentId": acaLogsEnvironmentID(t),
			"configuration": map[string]any{
				"triggerType":    "Manual",
				"replicaTimeout": 30,
			},
			"template": map[string]any{
				"containers": []map[string]any{
					{
						"name":  "main",
						"image": httpProbeImageName,
						"args":  []string{"probe-once", "aca-sidecar-ok"},
					},
					{
						"name":  "sidecar",
						"image": httpProbeImageName,
						"args":  []string{"server"},
					},
				},
			},
		},
	}
	body, _ := json.Marshal(job)
	createReq, _ := http.NewRequestWithContext(ctx, "PUT",
		baseURL+"/subscriptions/"+subscriptionID+"/resourceGroups/"+rg+"/providers/Microsoft.App/jobs/"+jobName+"?api-version=2024-03-01",
		strings.NewReader(string(body)))
	createReq.Header.Set("Content-Type", "application/json")
	createReq.Header.Set("Authorization", simARMBearer)
	createResp, err := http.DefaultClient.Do(createReq)
	require.NoError(t, err)
	createResp.Body.Close()

	startReq, _ := http.NewRequestWithContext(ctx, "POST",
		baseURL+"/subscriptions/"+subscriptionID+"/resourceGroups/"+rg+"/providers/Microsoft.App/jobs/"+jobName+"/start?api-version=2024-03-01",
		strings.NewReader("{}"))
	startReq.Header.Set("Content-Type", "application/json")
	startReq.Header.Set("Authorization", simARMBearer)
	startResp, err := http.DefaultClient.Do(startReq)
	require.NoError(t, err)
	startResp.Body.Close()
	require.Less(t, startResp.StatusCode, 400)

	require.Eventually(t, func() bool {
		result := queryWorkspace(t, acaLogsCustomerID(t), `ContainerAppConsoleLogs_CL | where ContainerGroupName_s == "`+jobName+`"`)
		if len(result.Tables) == 0 {
			return false
		}
		for _, row := range result.Tables[0].Rows {
			for _, cell := range row {
				if s, ok := cell.(string); ok && strings.Contains(s, "aca-sidecar-ok") {
					return true
				}
			}
		}
		return false
	}, 20*time.Second, 500*time.Millisecond)
}

func acaCreateJob(t *testing.T, rg, jobName string) {
	t.Helper()

	rgBody := `{"location":"eastus"}`
	rgReq, _ := http.NewRequestWithContext(ctx, "PUT",
		baseURL+"/subscriptions/"+subscriptionID+"/resourceGroups/"+rg+"?api-version=2023-07-01",
		strings.NewReader(rgBody))
	rgReq.Header.Set("Content-Type", "application/json")
	rgReq.Header.Set("Authorization", simARMBearer)
	rgResp, err := http.DefaultClient.Do(rgReq)
	require.NoError(t, err)
	rgResp.Body.Close()

	job := map[string]any{
		"location": "eastus",
		"properties": map[string]any{
			"environmentId": acaLogsEnvironmentID(t),
			"configuration": map[string]any{
				"triggerType":    "Manual",
				"replicaTimeout": 60,
			},
			"template": map[string]any{
				"containers": []map[string]any{
					{"name": "worker", "image": "mirror.gcr.io/library/alpine:latest"},
				},
			},
		},
	}
	body, _ := json.Marshal(job)
	req, _ := http.NewRequestWithContext(ctx, "PUT",
		baseURL+"/subscriptions/"+subscriptionID+"/resourceGroups/"+rg+"/providers/Microsoft.App/jobs/"+jobName+"?api-version=2024-03-01",
		strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", simARMBearer)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	resp.Body.Close()
	require.Contains(t, []int{200, 201}, resp.StatusCode)
}

// acaStartExecution starts an execution and returns its name.
func acaStartExecution(t *testing.T, rg, jobName string) string {
	t.Helper()
	req, _ := http.NewRequestWithContext(ctx, "POST",
		baseURL+"/subscriptions/"+subscriptionID+"/resourceGroups/"+rg+"/providers/Microsoft.App/jobs/"+jobName+"/start?api-version=2024-03-01",
		strings.NewReader("{}"))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", simARMBearer)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusAccepted, resp.StatusCode)

	var result map[string]any
	data, _ := io.ReadAll(resp.Body)
	require.NoError(t, json.Unmarshal(data, &result))
	return result["name"].(string)
}

// acaWaitExecution polls the execution until it is terminal (endTime set).
func acaWaitExecution(t *testing.T, rg, jobName, execName string) map[string]any {
	t.Helper()
	var exec map[string]any
	require.Eventually(t, func() bool {
		exec = acaGetExecution(t, rg, jobName, execName)
		props, _ := exec["properties"].(map[string]any)
		if props == nil {
			return false
		}
		et, _ := props["endTime"].(string)
		return et != ""
	}, 60*time.Second, 200*time.Millisecond)
	return exec
}

func acaGetExecution(t *testing.T, rg, jobName, execName string) map[string]any {
	t.Helper()
	req, _ := http.NewRequestWithContext(ctx, "GET",
		baseURL+"/subscriptions/"+subscriptionID+"/resourceGroups/"+rg+"/providers/Microsoft.App/jobs/"+jobName+"/executions/"+execName+"?api-version=2024-03-01",
		nil)
	req.Header.Set("Authorization", simARMBearer)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	var result map[string]any
	data, _ := io.ReadAll(resp.Body)
	require.NoError(t, json.Unmarshal(data, &result))
	return result
}

// TestContainerApps_ExecutionRunningState: an execution reports Running while
// its replica runs, and that observation tracks the workload. The container
// sleeps so Running is deterministic; reaching a terminal state afterwards
// proves the status is not frozen.
func TestContainerApps_ExecutionRunningState(t *testing.T) {
	t.Parallel()
	// The replica answers the SIGTERM its replicaTimeout sends, so the execution
	// ends at the timeout, not after the termination grace.
	acaCreateJobWithCommand(t, "status-rg", "running-job", []string{"sh", "-c", "trap 'exit 143' TERM; sleep 30 & wait $!"})
	execName := acaStartExecution(t, "status-rg", "running-job")

	var props map[string]any
	require.Eventually(t, func() bool {
		exec := acaGetExecution(t, "status-rg", "running-job", execName)
		props, _ = exec["properties"].(map[string]any)
		return props != nil && props["status"] == "Running"
	}, 60*time.Second, 200*time.Millisecond,
		"an execution whose replica sleeps must report Running; last properties were %v", props)
	assert.NotEmpty(t, props["startTime"], "a running execution reports when its replica started")
	assert.Empty(t, props["endTime"], "a running execution has not ended")

	// A status frozen at Running would pass the check above, so the execution must
	// terminate.
	terminal := acaWaitExecution(t, "status-rg", "running-job", execName)
	terminalProps := terminal["properties"].(map[string]any)
	assert.NotEqual(t, "Running", terminalProps["status"],
		"the execution must leave Running once its replica stops; the status is not a constant")
}

func TestContainerApps_ExecutionSucceededState(t *testing.T) {
	t.Parallel()
	acaCreateJob(t, "status-rg-2270", "succeed-job")
	execName := acaStartExecution(t, "status-rg-2270", "succeed-job")

	exec := acaWaitExecution(t, "status-rg-2270", "succeed-job", execName)
	props := exec["properties"].(map[string]any)
	assert.Equal(t, "Succeeded", props["status"])
	assert.NotEmpty(t, props["endTime"])
}

func TestContainerApps_ExecutionStoppedState(t *testing.T) {
	t.Parallel()
	rg := "status-rg-088d"
	acaCreateJobUntilStopped(t, rg, "stop-job")
	execName := acaStartExecution(t, rg, "stop-job")

	stopReq, _ := http.NewRequestWithContext(ctx, "POST",
		baseURL+"/subscriptions/"+subscriptionID+"/resourceGroups/"+rg+"/providers/Microsoft.App/jobs/stop-job/executions/"+execName+"/stop?api-version=2024-03-01",
		strings.NewReader("{}"))
	stopReq.Header.Set("Content-Type", "application/json")
	stopReq.Header.Set("Authorization", simARMBearer)
	stopResp, err := http.DefaultClient.Do(stopReq)
	require.NoError(t, err)
	stopResp.Body.Close()
	require.Equal(t, http.StatusOK, stopResp.StatusCode)

	exec := acaGetExecution(t, rg, "stop-job", execName)
	props := exec["properties"].(map[string]any)
	assert.Equal(t, "Stopped", props["status"])
	assert.NotEmpty(t, props["endTime"])
}

func acaCreateJobWithCommand(t *testing.T, rg, jobName string, cmd []string) {
	acaCreateJobWithImageAndCommand(t, rg, jobName, "mirror.gcr.io/library/alpine:latest", cmd)
}

func acaCreateJobWithImageAndCommand(t *testing.T, rg, jobName, image string, cmd []string) {
	t.Helper()
	acaCreateJobWithReplicaTimeout(t, rg, jobName, image, cmd, 5)
}

// acaCreateJobUntilStopped creates a job whose replica runs until the execution
// is stopped: it answers SIGTERM at once and otherwise outlasts any test, within
// the 1800-second replicaTimeout Azure Container Apps defaults to.
func acaCreateJobUntilStopped(t *testing.T, rg, jobName string) {
	t.Helper()
	acaCreateJobWithReplicaTimeout(t, rg, jobName, "mirror.gcr.io/library/alpine:latest",
		[]string{"sh", "-c", "trap 'exit 143' TERM; sleep 1800 & wait $!"}, 1800)
}

func acaCreateJobWithReplicaTimeout(t *testing.T, rg, jobName, image string, cmd []string, replicaTimeout int) {
	t.Helper()

	rgBody := `{"location":"eastus"}`
	rgReq, _ := http.NewRequestWithContext(ctx, "PUT",
		baseURL+"/subscriptions/"+subscriptionID+"/resourceGroups/"+rg+"?api-version=2023-07-01",
		strings.NewReader(rgBody))
	rgReq.Header.Set("Content-Type", "application/json")
	rgReq.Header.Set("Authorization", simARMBearer)
	rgResp, err := http.DefaultClient.Do(rgReq)
	require.NoError(t, err)
	rgResp.Body.Close()

	container := map[string]any{
		"name":  "worker",
		"image": image,
		"args":  cmd,
	}
	job := map[string]any{
		"location": "eastus",
		"properties": map[string]any{
			"environmentId": acaLogsEnvironmentID(t),
			"configuration": map[string]any{
				"triggerType":    "Manual",
				"replicaTimeout": replicaTimeout,
			},
			"template": map[string]any{
				"containers": []map[string]any{container},
			},
		},
	}
	body, _ := json.Marshal(job)
	req, _ := http.NewRequestWithContext(ctx, "PUT",
		baseURL+"/subscriptions/"+subscriptionID+"/resourceGroups/"+rg+"/providers/Microsoft.App/jobs/"+jobName+"?api-version=2024-03-01",
		strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", simARMBearer)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	resp.Body.Close()
	require.Contains(t, []int{200, 201}, resp.StatusCode)
}

func TestContainerApps_ExecutionRunsCommand(t *testing.T) {
	t.Parallel()
	acaCreateJobWithCommand(t, "exec-rg-19e7", "exec-cmd-job", []string{"echo", "hello"})
	execName := acaStartExecution(t, "exec-rg-19e7", "exec-cmd-job")

	exec := acaWaitExecution(t, "exec-rg-19e7", "exec-cmd-job", execName)
	props := exec["properties"].(map[string]any)
	assert.Equal(t, "Succeeded", props["status"])
	assert.NotEmpty(t, props["endTime"])
}

func TestContainerApps_ExecutionFailedStatus(t *testing.T) {
	t.Parallel()
	acaCreateJobWithCommand(t, "exec-rg", "exec-fail-job", []string{"sh", "-c", "exit 1"})
	execName := acaStartExecution(t, "exec-rg", "exec-fail-job")

	exec := acaWaitExecution(t, "exec-rg", "exec-fail-job", execName)
	props := exec["properties"].(map[string]any)
	assert.Equal(t, "Failed", props["status"])
	assert.NotEmpty(t, props["endTime"])
}

func TestContainerApps_ExecutionLogsRealOutput(t *testing.T) {
	t.Parallel()
	acaCreateJobWithCommand(t, "exec-rg-b3ff", "exec-log-job", []string{"sh", "-c",
		`echo "real aca output"; echo "job=$CONTAINER_APP_JOB_NAME execution=$CONTAINER_APP_JOB_EXECUTION_NAME"`})
	execName := acaStartExecution(t, "exec-rg-b3ff", "exec-log-job")
	exec := acaWaitExecution(t, "exec-rg-b3ff", "exec-log-job", execName)
	require.Equal(t, "Succeeded", exec["properties"].(map[string]any)["status"], "the execution ran before its output is looked for")

	// Ingestion is asynchronous.
	kql := `ContainerAppConsoleLogs_CL | where ContainerGroupName_s == "exec-log-job"`
	var result queryResponse
	require.Eventually(t, func() bool {
		result = queryWorkspace(t, acaLogsCustomerID(t), kql)
		if len(result.Tables) != 1 {
			return false
		}
		for _, row := range result.Tables[0].Rows {
			for _, cell := range row {
				if s, ok := cell.(string); ok && s == "real aca output" {
					return true
				}
			}
		}
		return false
	}, 60*time.Second, 200*time.Millisecond)

	require.Len(t, result.Tables, 1)
	table := result.Tables[0]

	logIdx := -1
	for i, col := range table.Columns {
		if col.Name == "Log_s" {
			logIdx = i
			break
		}
	}
	require.GreaterOrEqual(t, logIdx, 0)

	// At least the container's start and "real aca output".
	var logs []string
	for _, row := range table.Rows {
		logs = append(logs, row[logIdx].(string))
	}
	assert.Contains(t, logs, "real aca output", "process stdout should appear in Log Analytics")
	assert.Contains(t, logs, "job=exec-log-job execution="+execName,
		"Container Apps sets the job and execution names in a job's environment")
}

// TestContainerApps_GetJob reads back a job it creates itself, so it does not
// depend on test order.
func TestContainerApps_GetJob(t *testing.T) {
	t.Parallel()
	acaCreateJob(t, "aca-get-rg", "get-job")

	req, _ := http.NewRequestWithContext(ctx, "GET",
		baseURL+"/subscriptions/"+subscriptionID+"/resourceGroups/aca-get-rg/providers/Microsoft.App/jobs/get-job?api-version=2024-03-01",
		nil)
	req.Header.Set("Authorization", simARMBearer)

	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	var result map[string]any
	data, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(data, &result), "decode the job: %s", data)
	assert.Equal(t, "get-job", result["name"])
	assert.Equal(t, "eastus", result["location"])
	assert.Equal(t, "Microsoft.App/jobs", result["type"])
	assert.Equal(t,
		"/subscriptions/"+subscriptionID+"/resourceGroups/aca-get-rg/providers/Microsoft.App/jobs/get-job",
		result["id"], "the job reports its own canonical Azure Resource Manager id")

	// The configuration the create sent comes back, not just the name.
	properties, ok := result["properties"].(map[string]any)
	require.True(t, ok, "the job carries a properties object: %s", data)
	configuration, ok := properties["configuration"].(map[string]any)
	require.True(t, ok, "the job carries its configuration: %s", data)
	assert.Equal(t, "Manual", configuration["triggerType"])
	template, ok := properties["template"].(map[string]any)
	require.True(t, ok, "the job carries its template: %s", data)
	containers, ok := template["containers"].([]any)
	require.True(t, ok, "the job's template carries its containers: %s", data)
	require.Len(t, containers, 1)
	container, ok := containers[0].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "worker", container["name"])
	assert.Equal(t, "mirror.gcr.io/library/alpine:latest", container["image"])
}

func ensureRG(t *testing.T, rg string) {
	t.Helper()
	ensureRGIn(t, subscriptionID, rg)
}

func ensureRGIn(t *testing.T, subscription, rg string) {
	t.Helper()
	rgBody := `{"location":"eastus"}`
	rgReq, _ := http.NewRequestWithContext(ctx, "PUT",
		baseURL+"/subscriptions/"+subscription+"/resourceGroups/"+rg+"?api-version=2023-07-01",
		strings.NewReader(rgBody))
	rgReq.Header.Set("Content-Type", "application/json")
	rgReq.Header.Set("Authorization", simARMBearer)
	rgResp, err := http.DefaultClient.Do(rgReq)
	require.NoError(t, err)
	defer rgResp.Body.Close()
	require.Contains(t, []int{http.StatusOK, http.StatusCreated}, rgResp.StatusCode, "create resource group %s", rg)
}

func TestSDK_ContainerApps_CreateAndGetJob(t *testing.T) {
	t.Parallel()
	rg := "sdk-aca-create-rg"
	ensureRG(t, rg)

	cred := &clientCredential{}
	client, err := armappcontainers.NewJobsClient(subscriptionID, cred, clientOpts())
	require.NoError(t, err)

	poller, err := client.BeginCreateOrUpdate(ctx, rg, "sdk-test-job", armappcontainers.Job{
		Location: to.Ptr("eastus"),
		Properties: &armappcontainers.JobProperties{
			Configuration: &armappcontainers.JobConfiguration{
				TriggerType:    to.Ptr(armappcontainers.TriggerTypeManual),
				ReplicaTimeout: to.Ptr[int32](5),
			},
			Template: &armappcontainers.JobTemplate{
				Containers: []*armappcontainers.Container{
					{
						Name:  to.Ptr("worker"),
						Image: to.Ptr("mirror.gcr.io/library/alpine:latest"),
					},
				},
			},
		},
	}, nil)
	require.NoError(t, err)

	job, err := poller.PollUntilDone(ctx, nil)
	require.NoError(t, err)
	assert.Equal(t, "sdk-test-job", *job.Name)
	assert.Equal(t, "Succeeded", string(*job.Properties.ProvisioningState))
	assert.Equal(t, "eastus", *job.Location)

	getResp, err := client.Get(ctx, rg, "sdk-test-job", nil)
	require.NoError(t, err)
	assert.Equal(t, "sdk-test-job", *getResp.Name)
}

func TestSDK_ContainerApps_StartAndListExecutions(t *testing.T) {
	t.Parallel()
	rg := "sdk-aca-exec-rg"
	ensureRG(t, rg)

	cred := &clientCredential{}
	jobsClient, err := armappcontainers.NewJobsClient(subscriptionID, cred, clientOpts())
	require.NoError(t, err)

	poller, err := jobsClient.BeginCreateOrUpdate(ctx, rg, "sdk-exec-job", armappcontainers.Job{
		Location: to.Ptr("eastus"),
		Properties: &armappcontainers.JobProperties{
			Configuration: &armappcontainers.JobConfiguration{
				TriggerType:    to.Ptr(armappcontainers.TriggerTypeManual),
				ReplicaTimeout: to.Ptr[int32](2),
			},
			Template: &armappcontainers.JobTemplate{
				Containers: []*armappcontainers.Container{
					{
						Name:    to.Ptr("worker"),
						Image:   to.Ptr("mirror.gcr.io/library/alpine:latest"),
						Command: []*string{to.Ptr("echo"), to.Ptr("sdk-hello")},
					},
				},
			},
		},
	}, nil)
	require.NoError(t, err)
	_, err = poller.PollUntilDone(ctx, nil)
	require.NoError(t, err)

	startPoller, err := jobsClient.BeginStart(ctx, rg, "sdk-exec-job", nil)
	require.NoError(t, err)

	execResp, err := startPoller.PollUntilDone(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, execResp.Name)
	execName := *execResp.Name
	assert.NotEmpty(t, execName)

	// Completion is asynchronous.
	execClient, err := armappcontainers.NewJobsExecutionsClient(subscriptionID, cred, clientOpts())
	require.NoError(t, err)

	found := false
	require.Eventually(t, func() bool {
		pager := execClient.NewListPager(rg, "sdk-exec-job", nil)
		for pager.More() {
			page, perr := pager.NextPage(ctx)
			if perr != nil {
				return false
			}
			for _, e := range page.Value {
				if e.Name != nil && *e.Name == execName && e.Properties != nil &&
					e.Properties.Status != nil && string(*e.Properties.Status) == "Succeeded" {
					found = true
					return true
				}
			}
		}
		return false
	}, 60*time.Second, 200*time.Millisecond)
	assert.True(t, found, "expected to find execution %s as Succeeded in list", execName)
}

func TestSDK_ContainerApps_ListByResourceGroup(t *testing.T) {
	t.Parallel()
	rg := "sdk-aca-list-rg"
	ensureRG(t, rg)

	cred := &clientCredential{}
	client, err := armappcontainers.NewJobsClient(subscriptionID, cred, clientOpts())
	require.NoError(t, err)

	for _, name := range []string{"sdk-list-job-a", "sdk-list-job-b"} {
		p, err := client.BeginCreateOrUpdate(ctx, rg, name, armappcontainers.Job{
			Location: to.Ptr("eastus"),
			Properties: &armappcontainers.JobProperties{
				Configuration: &armappcontainers.JobConfiguration{
					TriggerType:    to.Ptr(armappcontainers.TriggerTypeManual),
					ReplicaTimeout: to.Ptr[int32](1),
				},
				Template: &armappcontainers.JobTemplate{
					Containers: []*armappcontainers.Container{
						{Name: to.Ptr("w"), Image: to.Ptr("mirror.gcr.io/library/alpine:latest")},
					},
				},
			},
		}, nil)
		require.NoError(t, err)
		_, err = p.PollUntilDone(ctx, nil)
		require.NoError(t, err)
	}

	pager := client.NewListByResourceGroupPager(rg, nil)
	var jobs []*armappcontainers.Job
	for pager.More() {
		page, err := pager.NextPage(ctx)
		require.NoError(t, err)
		jobs = append(jobs, page.Value...)
	}

	names := make(map[string]bool)
	for _, j := range jobs {
		names[*j.Name] = true
	}
	assert.True(t, names["sdk-list-job-a"], "job A should be in list")
	assert.True(t, names["sdk-list-job-b"], "job B should be in list")
}

func TestSDK_ContainerApps_DeleteJob(t *testing.T) {
	t.Parallel()
	rg := "sdk-aca-del-rg"
	ensureRG(t, rg)

	cred := &clientCredential{}
	client, err := armappcontainers.NewJobsClient(subscriptionID, cred, clientOpts())
	require.NoError(t, err)

	p, err := client.BeginCreateOrUpdate(ctx, rg, "sdk-del-job", armappcontainers.Job{
		Location: to.Ptr("eastus"),
		Properties: &armappcontainers.JobProperties{
			Configuration: &armappcontainers.JobConfiguration{
				TriggerType:    to.Ptr(armappcontainers.TriggerTypeManual),
				ReplicaTimeout: to.Ptr[int32](1),
			},
			Template: &armappcontainers.JobTemplate{
				Containers: []*armappcontainers.Container{
					{Name: to.Ptr("w"), Image: to.Ptr("mirror.gcr.io/library/alpine:latest")},
				},
			},
		},
	}, nil)
	require.NoError(t, err)
	_, err = p.PollUntilDone(ctx, nil)
	require.NoError(t, err)

	delPoller, err := client.BeginDelete(ctx, rg, "sdk-del-job", nil)
	require.NoError(t, err)
	_, err = delPoller.PollUntilDone(ctx, nil)
	require.NoError(t, err)

	_, err = client.Get(ctx, rg, "sdk-del-job", nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ResourceNotFound")
}

func TestSDK_ContainerApps_GetNonExistentJob(t *testing.T) {
	t.Parallel()
	rg := "sdk-aca-err-rg-0372"
	ensureRG(t, rg)

	cred := &clientCredential{}
	client, err := armappcontainers.NewJobsClient(subscriptionID, cred, clientOpts())
	require.NoError(t, err)

	_, err = client.Get(ctx, rg, "does-not-exist", nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ResourceNotFound")
}

func TestSDK_ContainerApps_StartNonExistentJob(t *testing.T) {
	t.Parallel()
	rg := "sdk-aca-err-rg-c594"
	ensureRG(t, rg)

	cred := &clientCredential{}
	client, err := armappcontainers.NewJobsClient(subscriptionID, cred, clientOpts())
	require.NoError(t, err)

	_, err = client.BeginStart(ctx, rg, "does-not-exist", nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ResourceNotFound")
}

func TestContainerApps_StopNonExistentExecution(t *testing.T) {
	t.Parallel()
	rg := "sdk-aca-err-rg"
	ensureRG(t, rg)

	// Create the job so the stop fails on the execution, not the job.
	acaCreateJob(t, rg, "stop-err-job")

	req, _ := http.NewRequestWithContext(ctx, "POST",
		baseURL+"/subscriptions/"+subscriptionID+"/resourceGroups/"+rg+"/providers/Microsoft.App/jobs/stop-err-job/executions/nonexistent/stop?api-version=2024-03-01",
		strings.NewReader("{}"))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", simARMBearer)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusNotFound, resp.StatusCode)

	var errResp map[string]any
	data, _ := io.ReadAll(resp.Body)
	require.NoError(t, json.Unmarshal(data, &errResp))
	errObj := errResp["error"].(map[string]any)
	assert.Equal(t, "ResourceNotFound", errObj["code"])
}
