package azure_sdk_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/network/armnetwork/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A machine allocated on a private subnet has no default outbound access: it
// reaches the outside only through an explicit method, a public IP address on
// its interface here. Making the subnet public again reaches the machine only
// after a deallocation.
func TestNetwork_PrivateSubnetHasNoDefaultOutboundAccess(t *testing.T) {
	t.Parallel()
	const rg, prefix = "vm-private-rg", "vm-private"
	nicID := vmOperationsFixture(t, rg, prefix, "10.252.0.0/16")

	subnetClient, err := armnetwork.NewSubnetsClient(subscriptionID, &clientCredential{}, clientOpts())
	require.NoError(t, err)
	setDefaultOutbound := func(enabled bool) {
		t.Helper()
		subnet, err := subnetClient.Get(ctx, rg, prefix+"-vnet", prefix+"-subnet", nil)
		require.NoError(t, err)
		subnet.Properties.DefaultOutboundAccess = to.Ptr(enabled)
		poller, err := subnetClient.BeginCreateOrUpdate(ctx, rg, prefix+"-vnet", prefix+"-subnet", subnet.Subnet, nil)
		require.NoError(t, err)
		updated, err := poller.PollUntilDone(ctx, nil)
		require.NoError(t, err)
		require.NotNil(t, updated.Properties.DefaultOutboundAccess)
		assert.Equal(t, enabled, *updated.Properties.DefaultOutboundAccess)
	}
	setDefaultOutbound(false)

	outside, _ := outsideListener(t)
	vmClient := createOperationsVM(t, rg, prefix, nicID, nil)
	nicClient, err := armnetwork.NewInterfacesClient(subscriptionID, &clientCredential{}, clientOpts())
	require.NoError(t, err)
	readNIC := func() armnetwork.Interface {
		t.Helper()
		nic, err := nicClient.Get(ctx, rg, prefix+"-nic", nil)
		require.NoError(t, err)
		return nic.Interface
	}
	nic := readNIC()
	require.NotNil(t, nic.Properties.DefaultOutboundConnectivityEnabled)
	assert.False(t, *nic.Properties.DefaultOutboundConnectivityEnabled, "a machine allocated on a private subnet has no default outbound access")

	// The image has bash and no curl, so use bash's own TCP device.
	get := fmt.Sprintf(`bash -c 'if timeout 5 bash -c "exec 3<>/dev/tcp/%s && printf \"GET / HTTP/1.0\\r\\n\\r\\n\" >&3 && cat <&3 >/dev/null"; then echo reach=ok; else echo reach=failed; fi'`, strings.Replace(outside, ":", "/", 1))
	assert.Contains(t, runInGuest(t, rg, prefix, "reach-private", get), "reach=failed", "a machine on a private subnet reached the outside")

	pipClient, err := armnetwork.NewPublicIPAddressesClient(subscriptionID, &clientCredential{}, clientOpts())
	require.NoError(t, err)
	pipPoller, err := pipClient.BeginCreateOrUpdate(ctx, rg, prefix+"-pip", armnetwork.PublicIPAddress{
		Location: to.Ptr("eastus"),
		SKU:      &armnetwork.PublicIPAddressSKU{Name: to.Ptr(armnetwork.PublicIPAddressSKUNameStandard)},
		Properties: &armnetwork.PublicIPAddressPropertiesFormat{
			PublicIPAllocationMethod: to.Ptr(armnetwork.IPAllocationMethodStatic),
		},
	}, nil)
	require.NoError(t, err)
	pip, err := pipPoller.PollUntilDone(ctx, nil)
	require.NoError(t, err)
	attachPublicIP := func(ref *armnetwork.PublicIPAddress) {
		t.Helper()
		nic := readNIC()
		nic.Properties.IPConfigurations[0].Properties.PublicIPAddress = ref
		poller, err := nicClient.BeginCreateOrUpdate(ctx, rg, prefix+"-nic", nic, nil)
		require.NoError(t, err)
		_, err = poller.PollUntilDone(ctx, nil)
		require.NoError(t, err)
	}
	attachPublicIP(&armnetwork.PublicIPAddress{ID: pip.ID})
	assert.Contains(t, runInGuest(t, rg, prefix, "reach-public-ip", get), "reach=ok", "a public IP address on the interface is an explicit outbound method")
	attachPublicIP(nil)
	assert.Contains(t, runInGuest(t, rg, prefix, "reach-detached", get), "reach=failed")

	setDefaultOutbound(true)
	assert.Contains(t, runInGuest(t, rg, prefix, "reach-running", get), "reach=failed", "a running machine keeps the access it was allocated with")
	assert.False(t, *readNIC().Properties.DefaultOutboundConnectivityEnabled)

	deallocate, err := vmClient.BeginDeallocate(ctx, rg, prefix, nil)
	require.NoError(t, err)
	_, err = deallocate.PollUntilDone(ctx, nil)
	require.NoError(t, err)
	start, err := vmClient.BeginStart(ctx, rg, prefix, nil)
	require.NoError(t, err)
	_, err = start.PollUntilDone(ctx, nil)
	require.NoError(t, err)
	assert.True(t, *readNIC().Properties.DefaultOutboundConnectivityEnabled, "a deallocation takes the subnet's change")
	assert.Contains(t, runInGuest(t, rg, prefix, "reach-reallocated", get), "reach=ok")
}
