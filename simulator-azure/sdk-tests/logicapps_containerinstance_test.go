package azure_sdk_test

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/containerinstance/armcontainerinstance"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/logic/armlogic"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLogicApps_WorkflowLifecycleSDK(t *testing.T) {
	t.Parallel()
	ensureRG(t, "sdk-rg-73bd")
	client, err := armlogic.NewWorkflowsClient(subscriptionID, &clientCredential{}, clientOpts())
	require.NoError(t, err)
	triggers, err := armlogic.NewWorkflowTriggersClient(subscriptionID, &clientCredential{}, clientOpts())
	require.NoError(t, err)
	runs, err := armlogic.NewWorkflowRunsClient(subscriptionID, &clientCredential{}, clientOpts())
	require.NoError(t, err)

	definition := map[string]any{
		"$schema":        "https://schema.management.azure.com/providers/Microsoft.Logic/schemas/2016-06-01/workflowdefinition.json#",
		"contentVersion": "1.0.0.0",
		"triggers":       map[string]any{"manual": map[string]any{"type": "Request", "kind": "Http"}},
		"actions":        map[string]any{},
		"outputs":        map[string]any{},
	}
	created, err := client.CreateOrUpdate(ctx, "sdk-rg-73bd", "sdk-logic", armlogic.Workflow{
		Location: to.Ptr("eastus"),
		Tags:     map[string]*string{"env": to.Ptr("sdk")},
		Properties: &armlogic.WorkflowProperties{
			Definition: definition,
			Parameters: map[string]*armlogic.WorkflowParameter{},
		},
	}, nil)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = client.Delete(ctx, "sdk-rg-73bd", "sdk-logic", nil)
	})
	require.NotNil(t, created.Properties)
	assert.Equal(t, "sdk-logic", ptrVal(created.Name))
	assert.Equal(t, armlogic.WorkflowStateEnabled, ptrVal(created.Properties.State))
	assert.Equal(t, armlogic.WorkflowProvisioningStateSucceeded, ptrVal(created.Properties.ProvisioningState))

	_, err = client.ValidateByResourceGroup(ctx, "sdk-rg-73bd", "sdk-logic", armlogic.Workflow{
		Location:   to.Ptr("eastus"),
		Properties: &armlogic.WorkflowProperties{Definition: definition},
	}, nil)
	require.NoError(t, err)

	_, err = client.Disable(ctx, "sdk-rg-73bd", "sdk-logic", nil)
	require.NoError(t, err)
	got, err := client.Get(ctx, "sdk-rg-73bd", "sdk-logic", nil)
	require.NoError(t, err)
	require.NotNil(t, got.Properties)
	assert.Equal(t, armlogic.WorkflowStateDisabled, ptrVal(got.Properties.State))

	_, err = client.Enable(ctx, "sdk-rg-73bd", "sdk-logic", nil)
	require.NoError(t, err)
	got, err = client.Get(ctx, "sdk-rg-73bd", "sdk-logic", nil)
	require.NoError(t, err)
	assert.Equal(t, armlogic.WorkflowStateEnabled, ptrVal(got.Properties.State))

	runName := fireLogicTrigger(t, triggers, "sdk-rg-73bd", "sdk-logic", "manual")
	run := awaitLogicRun(t, runs, "sdk-rg-73bd", "sdk-logic", runName)
	assert.Equal(t, armlogic.WorkflowStatusSucceeded, ptrVal(run.Properties.Status))
	runPager := runs.NewListPager("sdk-rg-73bd", "sdk-logic", nil)
	require.True(t, runPager.More())
	runPage, err := runPager.NextPage(ctx)
	require.NoError(t, err)
	require.NotEmpty(t, runPage.Value)
	assert.Equal(t, runName, ptrVal(runPage.Value[0].Name))
	assert.Equal(t, armlogic.WorkflowStatusSucceeded, ptrVal(runPage.Value[0].Properties.Status))
	_, err = runs.Cancel(ctx, "sdk-rg-73bd", "sdk-logic", runName, nil)
	var cancelErr *azcore.ResponseError
	require.ErrorAs(t, err, &cancelErr, "a finished run refuses a cancel")
	assert.Equal(t, http.StatusConflict, cancelErr.StatusCode)

	pager := client.NewListByResourceGroupPager("sdk-rg-73bd", nil)
	found := false
	for pager.More() {
		page, err := pager.NextPage(ctx)
		require.NoError(t, err)
		for _, wf := range page.Value {
			if ptrVal(wf.Name) == "sdk-logic" {
				found = true
			}
		}
	}
	assert.True(t, found)
}

func TestContainerInstances_GroupLogsExecSDK(t *testing.T) {
	t.Parallel()
	ensureRG(t, "sdk-rg")
	groups, err := armcontainerinstance.NewContainerGroupsClient(subscriptionID, &clientCredential{}, clientOpts())
	require.NoError(t, err)
	containers, err := armcontainerinstance.NewContainersClient(subscriptionID, &clientCredential{}, clientOpts())
	require.NoError(t, err)

	createACIGroup := func(name string, command []*string) {
		t.Helper()
		cpu := 1.0
		mem := 1.0
		poller, err := groups.BeginCreateOrUpdate(ctx, "sdk-rg", name, armcontainerinstance.ContainerGroup{
			Location: to.Ptr("eastus"),
			Properties: &armcontainerinstance.ContainerGroupProperties{
				OSType:        to.Ptr(armcontainerinstance.OperatingSystemTypesLinux),
				RestartPolicy: to.Ptr(armcontainerinstance.ContainerGroupRestartPolicyNever),
				Containers: []*armcontainerinstance.Container{{
					Name: to.Ptr("main"),
					Properties: &armcontainerinstance.ContainerProperties{
						Image:   to.Ptr(commandImageName),
						Command: command,
						Resources: &armcontainerinstance.ResourceRequirements{
							Requests: &armcontainerinstance.ResourceRequests{
								CPU:        &cpu,
								MemoryInGB: &mem,
							},
						},
					},
				}},
			},
			Tags: map[string]*string{"env": to.Ptr("sdk")},
		}, nil)
		require.NoError(t, err)
		created, err := poller.PollUntilDone(ctx, nil)
		require.NoError(t, err)
		require.NotNil(t, created.Properties)
		assert.Equal(t, "Succeeded", ptrVal(created.Properties.ProvisioningState))
		require.NotEmpty(t, created.Properties.Containers)
		require.NotNil(t, created.Properties.Containers[0].Properties)
		require.NotNil(t, created.Properties.Containers[0].Properties.Resources)
		require.NotNil(t, created.Properties.Containers[0].Properties.Resources.Requests)
		assert.Equal(t, cpu, ptrVal(created.Properties.Containers[0].Properties.Resources.Requests.CPU))
		assert.Equal(t, mem, ptrVal(created.Properties.Containers[0].Properties.Resources.Requests.MemoryInGB))
		require.NotNil(t, created.Properties.Containers[0].Properties.Ports)
		assert.Empty(t, created.Properties.Containers[0].Properties.Ports)
		require.NotNil(t, created.Properties.Containers[0].Properties.EnvironmentVariables)
		assert.Empty(t, created.Properties.Containers[0].Properties.EnvironmentVariables)
	}

	createACIGroup("sdk-aci-logs", []*string{to.Ptr("/usr/local/bin/container-command"), to.Ptr("log"), to.Ptr("aci-sdk-ready")})
	t.Cleanup(func() {
		deletePoller, err := groups.BeginDelete(ctx, "sdk-rg", "sdk-aci-logs", nil)
		if err == nil {
			_, _ = deletePoller.PollUntilDone(ctx, nil)
		}
	})
	require.Eventually(t, func() bool {
		logs, err := containers.ListLogs(ctx, "sdk-rg", "sdk-aci-logs", "main", &armcontainerinstance.ContainersClientListLogsOptions{
			Tail: to.Ptr[int32](20),
		})
		return err == nil && logs.Content != nil && strings.Contains(ptrVal(logs.Content), "aci-sdk-ready")
		// The deadline covers a slow container start on a loaded runner.
	}, 30*time.Second, 250*time.Millisecond)

	createACIGroup("sdk-aci", []*string{to.Ptr("/usr/local/bin/container-command"), to.Ptr("hold")})
	t.Cleanup(func() {
		deletePoller, err := groups.BeginDelete(ctx, "sdk-rg", "sdk-aci", nil)
		if err == nil {
			_, _ = deletePoller.PollUntilDone(ctx, nil)
		}
	})

	execResp, err := containers.ExecuteCommand(ctx, "sdk-rg", "sdk-aci", "main", armcontainerinstance.ContainerExecRequest{
		Command: to.Ptr("/usr/local/bin/container-command print aci-sdk-exec"),
	}, nil)
	require.NoError(t, err)
	require.NotEmpty(t, ptrVal(execResp.WebSocketURI))
	require.NotEmpty(t, ptrVal(execResp.Password))

	conn, resp, err := websocket.DefaultDialer.Dial(ptrVal(execResp.WebSocketURI), nil)
	var respBody []byte
	if resp != nil {
		respBody, _ = io.ReadAll(resp.Body)
		defer resp.Body.Close()
	}
	require.NoError(t, err, "websocket dial status=%v body=%s uri=%s", func() any {
		if resp == nil {
			return nil
		}
		return resp.Status
	}(), string(respBody), ptrVal(execResp.WebSocketURI))
	defer conn.Close()
	// The Azure CLI sends the password as the session's first message.
	require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(ptrVal(execResp.Password))))
	_, msg, err := conn.ReadMessage()
	require.NoError(t, err)
	assert.Contains(t, string(msg), "aci-sdk-exec")

	// The command runs on a terminal of the requested size: the terminal
	// echoes the input, the command copies it, and an end-of-file character
	// ends its input.
	echo, err := containers.ExecuteCommand(ctx, "sdk-rg", "sdk-aci", "main", armcontainerinstance.ContainerExecRequest{
		Command:      to.Ptr("/usr/local/bin/container-command stdin-echo"),
		TerminalSize: &armcontainerinstance.ContainerExecRequestTerminalSize{Rows: to.Ptr[int32](24), Cols: to.Ptr[int32](80)},
	}, nil)
	require.NoError(t, err)
	session, _, err := websocket.DefaultDialer.Dial(ptrVal(echo.WebSocketURI), nil)
	require.NoError(t, err)
	defer session.Close()
	require.NoError(t, session.WriteMessage(websocket.TextMessage, []byte(ptrVal(echo.Password))))
	require.NoError(t, session.WriteMessage(websocket.BinaryMessage, []byte("typed-line\n\x04")))
	var output strings.Builder
	for {
		_, chunk, err := session.ReadMessage()
		if err != nil {
			var closed *websocket.CloseError
			require.ErrorAs(t, err, &closed, "the session ended without a close; output %q", output.String())
			require.Equal(t, websocket.CloseNormalClosure, closed.Code, "output %q", output.String())
			break
		}
		output.WriteString(string(chunk))
	}
	assert.Equal(t, 2, strings.Count(output.String(), "typed-line"), "the terminal's echo and the command's copy: %q", output.String())
	assert.NotContains(t, output.String(), ptrVal(echo.Password), "the password reached the command's input")

	// A wrong password closes the session before any command runs.
	refused, err := containers.ExecuteCommand(ctx, "sdk-rg", "sdk-aci", "main", armcontainerinstance.ContainerExecRequest{
		Command: to.Ptr("/usr/local/bin/container-command print never-runs"),
	}, nil)
	require.NoError(t, err)
	wrong, _, err := websocket.DefaultDialer.Dial(ptrVal(refused.WebSocketURI), nil)
	require.NoError(t, err)
	defer wrong.Close()
	require.NoError(t, wrong.WriteMessage(websocket.TextMessage, []byte("not-the-password")))
	_, _, err = wrong.ReadMessage()
	var closed *websocket.CloseError
	require.ErrorAs(t, err, &closed)
	assert.Equal(t, websocket.ClosePolicyViolation, closed.Code)

	// An attach session streams what the container writes after the client
	// attached, and closes once the container exits.
	createACIGroup("sdk-aci-attach", []*string{to.Ptr("/usr/local/bin/container-command"), to.Ptr("log-after"), to.Ptr("/attach-go"), to.Ptr("aci-sdk-attached")})
	t.Cleanup(func() {
		deletePoller, err := groups.BeginDelete(ctx, "sdk-rg", "sdk-aci-attach", nil)
		if err == nil {
			_, _ = deletePoller.PollUntilDone(ctx, nil)
		}
	})
	attach, err := containers.Attach(ctx, "sdk-rg", "sdk-aci-attach", "main", nil)
	require.NoError(t, err)
	attached, _, err := websocket.DefaultDialer.Dial(ptrVal(attach.WebSocketURI), nil)
	require.NoError(t, err)
	defer attached.Close()
	require.NoError(t, attached.WriteMessage(websocket.TextMessage, []byte(ptrVal(attach.Password))))

	release, err := containers.ExecuteCommand(ctx, "sdk-rg", "sdk-aci-attach", "main", armcontainerinstance.ContainerExecRequest{
		Command: to.Ptr("/usr/local/bin/container-command touch /attach-go"),
	}, nil)
	require.NoError(t, err)
	releaser, _, err := websocket.DefaultDialer.Dial(ptrVal(release.WebSocketURI), nil)
	require.NoError(t, err)
	defer releaser.Close()
	require.NoError(t, releaser.WriteMessage(websocket.TextMessage, []byte(ptrVal(release.Password))))
	for {
		if _, _, err := releaser.ReadMessage(); err != nil {
			require.ErrorAs(t, err, &closed)
			require.Equal(t, websocket.CloseNormalClosure, closed.Code)
			break
		}
	}

	var streamed strings.Builder
	for {
		_, chunk, err := attached.ReadMessage()
		if err != nil {
			require.ErrorAs(t, err, &closed, "the attach ended without a close; streamed %q", streamed.String())
			require.Equal(t, websocket.CloseNormalClosure, closed.Code)
			break
		}
		streamed.WriteString(string(chunk))
	}
	assert.Equal(t, "aci-sdk-attached\n", streamed.String())
}

func ptrVal[T any](p *T) T {
	if p == nil {
		var zero T
		return zero
	}
	return *p
}
