package ec2fleet_test

import (
	"encoding/json"
	"testing"

	"github.com/e6qu/sockerless-cloud/simulator-aws/terraform-tests/internal/tfsim"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestEC2FleetTerraform creates an EC2 Fleet, a Spot Fleet request and a Spot
// Instance request, and expects each to launch real instances of the AMI and
// instance type it names into the subnet it names.
func TestEC2FleetTerraform(t *testing.T) {
	env := tfsim.Start(t, ".")
	env.Terraform(t, "init")
	env.Terraform(t, "apply", "-auto-approve")

	var outputs map[string]struct {
		Value string `json:"value"`
	}
	require.NoError(t, json.Unmarshal(env.Terraform(t, "output", "-json"), &outputs))
	assert.Equal(t, "active", outputs["fleet_state"].Value)
	assert.Equal(t, "2", outputs["fleet_fulfilled_capacity"].Value)
	assert.Equal(t, "2", outputs["fleet_instance_count"].Value)
	assert.Equal(t, "t3.small", outputs["fleet_instance_type"].Value)
	assert.Equal(t, outputs["ami_id"].Value, outputs["fleet_instance_ami"].Value)
	assert.Equal(t, outputs["subnet_id"].Value, outputs["fleet_instance_subnet"].Value)
	assert.Equal(t, "active", outputs["spot_fleet_state"].Value)
	assert.Equal(t, "active", outputs["spot_request_state"].Value)
	assert.Regexp(t, `^i-`, outputs["spot_instance_id"].Value)
	env.Terraform(t, "plan", "-detailed-exitcode")

	env.Terraform(t, "destroy", "-auto-approve")
}
