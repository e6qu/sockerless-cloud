package eippools_test

import (
	"encoding/json"
	"testing"

	"github.com/e6qu/sockerless-cloud/simulator-aws/terraform-tests/internal/tfsim"
	"github.com/stretchr/testify/require"
)

// TestEIPFromIpamPoolTerraform allocates aws_eip addresses from a public IPAM
// pool, the first free one and a chosen one, sets one's reverse DNS name, then
// releases them with the pool.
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

	env.Terraform(t, "destroy", "-auto-approve")
}
