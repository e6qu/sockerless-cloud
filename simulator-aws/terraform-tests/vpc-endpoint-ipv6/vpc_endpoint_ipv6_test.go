package vpcendpointipv6_test

import (
	"encoding/json"
	"testing"

	"github.com/e6qu/sockerless-cloud/simulator-aws/terraform-tests/internal/tfsim"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestVpcEndpointIPv6Terraform creates a dual-stack aws_vpc_endpoint at
// designated addresses with IPv6 DNS records, reads its interface back
// through aws_network_interface, then moves it to IPv4 in place; each state
// plans clean.
func TestVpcEndpointIPv6Terraform(t *testing.T) {
	env := tfsim.Start(t, ".")
	env.Terraform(t, "init")
	outputs := func() map[string]string {
		var raw map[string]struct {
			Value string `json:"value"`
		}
		require.NoError(t, json.Unmarshal(env.Terraform(t, "output", "-json"), &raw))
		out := map[string]string{}
		for k, v := range raw {
			out[k] = v.Value
		}
		return out
	}

	env.Terraform(t, "apply", "-auto-approve")
	got := outputs()
	assert.Equal(t, "dualstack", got["ip_address_type"])
	assert.Equal(t, "ipv6", got["dns_record_ip_type"])
	assert.Equal(t, "10.239.1.40", got["interface_ipv4"])
	assert.Equal(t, got["designated_ipv6"], got["interface_ipv6"])
	env.Terraform(t, "plan", "-detailed-exitcode")

	moved := []string{"-var", "ip_address_type=ipv4", "-var", "dns_record_ip_type=ipv4"}
	env.Terraform(t, append([]string{"apply", "-auto-approve"}, moved...)...)
	got = outputs()
	assert.Equal(t, "ipv4", got["ip_address_type"])
	assert.Equal(t, "ipv4", got["dns_record_ip_type"])
	assert.Equal(t, "10.239.1.40", got["interface_ipv4"], "the interface keeps its IPv4 address")
	assert.Empty(t, got["interface_ipv6"])
	env.Terraform(t, append([]string{"plan", "-detailed-exitcode"}, moved...)...)

	env.Terraform(t, append([]string{"destroy", "-auto-approve"}, moved...)...)
}
