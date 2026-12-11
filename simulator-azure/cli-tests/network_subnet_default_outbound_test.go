package azure_cli_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// `az network vnet subnet create --default-outbound false` makes a private
// subnet, and `az network vnet subnet update --default-outbound true` makes it
// public again; a subnet that never set the property leaves it out.
//
//	PUT /subscriptions/{subscriptionId}/resourceGroups/{resourceGroupName}/providers/Microsoft.Network/virtualNetworks/{virtualNetworkName}/subnets/{subnetName}
//	GET /subscriptions/{subscriptionId}/resourceGroups/{resourceGroupName}/providers/Microsoft.Network/virtualNetworks/{virtualNetworkName}/subnets/{subnetName}
func TestNetwork_SubnetDefaultOutboundAccessCLI(t *testing.T) {
	t.Parallel()
	env := startAzLoginSimulator(t)
	tagCLILogin(t, env, "sockerless-subnet-default-outbound")

	const rg, vnet = "cli-default-outbound-rg", "cli-default-outbound-vnet"
	runCLI(t, env.command("group", "create", "-n", rg, "-l", "eastus", "-o", "json"))
	runCLI(t, env.command("network", "vnet", "create", "-g", rg, "-n", vnet, "-l", "eastus",
		"--address-prefixes", "10.112.0.0/16", "-o", "json"))

	type subnet struct {
		DefaultOutboundAccess *bool `json:"defaultOutboundAccess"`
	}
	var private subnet
	parseJSON(t, runCLI(t, env.command("network", "vnet", "subnet", "create", "-g", rg, "--vnet-name", vnet, "-n", "private",
		"--address-prefixes", "10.112.1.0/24", "--default-outbound", "false", "-o", "json")), &private)
	require.NotNil(t, private.DefaultOutboundAccess)
	assert.False(t, *private.DefaultOutboundAccess)

	var shown subnet
	parseJSON(t, runCLI(t, env.command("network", "vnet", "subnet", "show", "-g", rg, "--vnet-name", vnet, "-n", "private", "-o", "json")), &shown)
	require.NotNil(t, shown.DefaultOutboundAccess)
	assert.False(t, *shown.DefaultOutboundAccess)

	var public subnet
	parseJSON(t, runCLI(t, env.command("network", "vnet", "subnet", "update", "-g", rg, "--vnet-name", vnet, "-n", "private",
		"--default-outbound", "true", "-o", "json")), &public)
	require.NotNil(t, public.DefaultOutboundAccess)
	assert.True(t, *public.DefaultOutboundAccess)

	var unset subnet
	parseJSON(t, runCLI(t, env.command("network", "vnet", "subnet", "create", "-g", rg, "--vnet-name", vnet, "-n", "unset",
		"--address-prefixes", "10.112.2.0/24", "-o", "json")), &unset)
	assert.Nil(t, unset.DefaultOutboundAccess, "a subnet that never set the property implicitly allows default outbound access")
}
