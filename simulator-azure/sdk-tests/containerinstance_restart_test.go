package azure_sdk_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/containerinstance/armcontainerinstance"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A restarted persistent simulator takes over a container group's running
// container: its log is the container's own, once, exec reaches it, and its
// own exit afterwards settles its state.
func TestContainerInstances_GroupSurvivesASimulatorRestartSDK(t *testing.T) {
	t.Parallel()
	stateDir := t.TempDir()
	port := holdAzureSimPort(t)
	endpoint := fmt.Sprintf("http://127.0.0.1:%d", port)
	cmd := startPersistentAzureSimulatorOn(t, "docker", stateDir, port)
	t.Cleanup(func() { _ = shutdownAzureSimulator(cmd) })

	rg, name := uniquename.New("sdk-aci-adopt-rg"), uniquename.New("aciadopt")
	bearer, err := fetchAccessTokenFrom(endpoint, "test-client-id", "test-client-secret", "https://management.azure.com/.default")
	require.NoError(t, err)
	resp := restartRawReq(t, "PUT", endpoint, "/subscriptions/"+subscriptionID+"/resourceGroups/"+rg+"?api-version=2023-07-01",
		"", bearer, []byte(`{"location":"eastus"}`), map[string]string{"Content-Type": "application/json"})
	resp.Body.Close()
	require.Contains(t, []int{http.StatusOK, http.StatusCreated}, resp.StatusCode)

	groups, err := armcontainerinstance.NewContainerGroupsClient(subscriptionID, &restartCredential{endpoint: endpoint}, restartClientOpts(endpoint))
	require.NoError(t, err)
	containers, err := armcontainerinstance.NewContainersClient(subscriptionID, &restartCredential{endpoint: endpoint}, restartClientOpts(endpoint))
	require.NoError(t, err)
	cpu, mem := 1.0, 1.0
	poller, err := groups.BeginCreateOrUpdate(ctx, rg, name, armcontainerinstance.ContainerGroup{
		Location: to.Ptr("eastus"),
		Properties: &armcontainerinstance.ContainerGroupProperties{
			OSType:        to.Ptr(armcontainerinstance.OperatingSystemTypesLinux),
			RestartPolicy: to.Ptr(armcontainerinstance.ContainerGroupRestartPolicyNever),
			Containers: []*armcontainerinstance.Container{{
				Name: to.Ptr("main"),
				Properties: &armcontainerinstance.ContainerProperties{
					Image:     to.Ptr(commandImageName),
					Command:   []*string{to.Ptr("/usr/local/bin/container-command"), to.Ptr("log-until"), to.Ptr("aci-adopt-up"), to.Ptr("/adopt-done")},
					Resources: &armcontainerinstance.ResourceRequirements{Requests: &armcontainerinstance.ResourceRequests{CPU: &cpu, MemoryInGB: &mem}},
				},
			}},
		},
	}, nil)
	require.NoError(t, err)
	_, err = poller.PollUntilDone(ctx, nil)
	require.NoError(t, err)
	t.Cleanup(func() {
		if del, err := groups.BeginDelete(ctx, rg, name, nil); err == nil {
			_, _ = del.PollUntilDone(ctx, nil)
		}
	})

	logs := func() string {
		got, err := containers.ListLogs(ctx, rg, name, "main", nil)
		require.NoError(t, err)
		return ptrVal(got.Content)
	}
	// Container Instances offers nothing to wait on for a container's output;
	// the log is the status to read.
	require.Eventually(t, func() bool { return strings.Contains(logs(), "aci-adopt-up") },
		30*time.Second, 250*time.Millisecond)

	require.NoError(t, shutdownAzureSimulator(cmd))
	cmd = startPersistentAzureSimulatorOn(t, "docker", stateDir, port)

	assert.Equal(t, 1, strings.Count(logs(), "aci-adopt-up"), "the adopted container's log is its own, once: %q", logs())
	state := func() *armcontainerinstance.ContainerState {
		got, err := groups.Get(ctx, rg, name, nil)
		require.NoError(t, err)
		require.NotEmpty(t, got.Properties.Containers)
		view := got.Properties.Containers[0].Properties.InstanceView
		require.NotNil(t, view)
		require.NotNil(t, view.CurrentState)
		return view.CurrentState
	}
	assert.Equal(t, "Running", ptrVal(state().State), "the restarted simulator holds the container it ran")

	// Exec reaches the adopted container, and ends its hold.
	exec, err := containers.ExecuteCommand(ctx, rg, name, "main", armcontainerinstance.ContainerExecRequest{
		Command: to.Ptr("/usr/local/bin/container-command touch /adopt-done"),
	}, nil)
	require.NoError(t, err)
	conn, dialResp, err := websocket.DefaultDialer.Dial(ptrVal(exec.WebSocketURI), nil)
	if dialResp != nil {
		dialResp.Body.Close()
	}
	require.NoError(t, err)
	defer conn.Close()
	require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(ptrVal(exec.Password))))
	for {
		if _, _, err := conn.ReadMessage(); err != nil {
			require.True(t, websocket.IsCloseError(err, websocket.CloseNormalClosure), "the exec session ends normally: %v", err)
			break
		}
	}

	// The container's own exit, after the restart, settles its state.
	require.Eventually(t, func() bool { return ptrVal(state().State) == "Terminated" },
		30*time.Second, 250*time.Millisecond)
	assert.Equal(t, int32(0), ptrVal(state().ExitCode))
}
