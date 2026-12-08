package s3accountpublicaccess_test

import (
	"encoding/json"
	"testing"

	"github.com/e6qu/sockerless-cloud/simulator-aws/terraform-tests/internal/tfsim"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestS3AccountPublicAccessTerraform applies an
// aws_s3_account_public_access_block and two access points, one with its
// Block Public Access settings off and one left at the defaults, which turn
// every setting on; the provider reads all three back unchanged.
func TestS3AccountPublicAccessTerraform(t *testing.T) {
	tfsim.WithoutHTTPSGateway(t)
	env := tfsim.Start(t, ".")
	env.RouteHostPrefixedRequests()
	env.Terraform(t, "init")
	env.Terraform(t, "apply", "-auto-approve")
	env.Terraform(t, "plan", "-detailed-exitcode")

	var outputs map[string]struct {
		Value any `json:"value"`
	}
	require.NoError(t, json.Unmarshal(env.Terraform(t, "output", "-json"), &outputs))
	assert.Equal(t, true, outputs["account_block_public_policy"].Value)
	assert.Equal(t, false, outputs["open_block_public_policy"].Value)

	// The provider plans an omitted public_access_block_configuration as an
	// empty list, so an output over it stays empty until the next apply; the
	// state holds what the provider read back after creating the access point.
	var state struct {
		Values struct {
			RootModule struct {
				Resources []struct {
					Address string `json:"address"`
					Values  struct {
						PublicAccessBlock []struct {
							BlockPublicPolicy bool `json:"block_public_policy"`
						} `json:"public_access_block_configuration"`
					} `json:"values"`
				} `json:"resources"`
			} `json:"root_module"`
		} `json:"values"`
	}
	require.NoError(t, json.Unmarshal(env.Terraform(t, "show", "-json", env.State), &state))
	var guarded []bool
	for _, resource := range state.Values.RootModule.Resources {
		if resource.Address == "aws_s3_access_point.guarded" {
			for _, block := range resource.Values.PublicAccessBlock {
				guarded = append(guarded, block.BlockPublicPolicy)
			}
		}
	}
	assert.Equal(t, []bool{true}, guarded, "an access point created without settings blocks public access")

	env.Terraform(t, "destroy", "-auto-approve")
}
