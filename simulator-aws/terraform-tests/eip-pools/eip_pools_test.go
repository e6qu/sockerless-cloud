package eippools_test

import (
	"encoding/json"
	"net"
	"testing"

	"github.com/e6qu/sockerless-cloud/simulator-aws/terraform-tests/internal/tfsim"
	"github.com/stretchr/testify/require"
)

// TestEIPFromIpamPoolTerraform allocates aws_eip addresses from a public IPAM
// pool, the first free one and a chosen one, sets one's reverse DNS name, hands
// the chosen one to a NAT gateway whose requester-managed network interface
// carries it, then releases them with the pool. A pool whose public IP source
// is amazon takes a block of Amazon's addresses by netmask, and a pool with a
// source pool takes its CIDR from that pool.
func TestEIPFromIpamPoolTerraform(t *testing.T) {
	env := tfsim.Start(t, ".")
	env.Terraform(t, "init")
	env.Terraform(t, "apply", "-auto-approve")

	var outputs map[string]struct {
		Value string `json:"value"`
	}
	require.NoError(t, json.Unmarshal(env.Terraform(t, "output", "-json"), &outputs))
	require.Equal(t, "198.18.44.0", outputs["sequential_ip"].Value)
	require.Equal(t, outputs["pool_id"].Value, outputs["sequential_pool"].Value)
	require.Equal(t, "198.18.44.5", outputs["chosen_ip"].Value)
	require.Equal(t, "mail.example.com.", outputs["ptr_record"].Value)
	require.Equal(t, "nat_gateway", outputs["nat_interface_type"].Value)
	require.Equal(t, "amazon-aws", outputs["nat_attachment_owner"].Value)
	require.Equal(t, "198.18.44.5", outputs["nat_public_ip"].Value)

	_, block, err := net.ParseCIDR(outputs["amazon_cidr"].Value)
	require.NoError(t, err)
	require.Equal(t, block.String(), outputs["amazon_cidr"].Value, "the Amazon-owned CIDR is a block of its own")
	ones, _ := block.Mask.Size()
	require.Equal(t, 30, ones)
	require.Equal(t, block.IP.String(), outputs["amazon_owned_ip"].Value)
	require.Equal(t, "10.92.0.0/20", outputs["child_cidr"].Value)

	env.Terraform(t, "destroy", "-auto-approve")
}
