package secrets_rotation_test

import (
	"encoding/json"
	"testing"

	"github.com/e6qu/sockerless-cloud/simulator-aws/terraform-tests/internal/tfsim"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSecretsManagerRotationTerraform turns on rotation through
// aws_secretsmanager_secret_rotation, whose RotateSecret invokes the rotation
// function's first step as Secrets Manager before it answers, so the
// function's aws_lambda_permission must admit the service, and sets a second
// secret's rotation window from a cron() expression and a Duration. It plans again
// with nothing to change and destroys, which cancels the rotation.
func TestSecretsManagerRotationTerraform(t *testing.T) {
	env := tfsim.Start(t, ".")
	env.Terraform(t, "init")
	env.Terraform(t, "apply", "-auto-approve")
	var outputs map[string]struct {
		Value string `json:"value"`
	}
	require.NoError(t, json.Unmarshal(env.Terraform(t, "output", "-json"), &outputs))
	assert.Equal(t, "true", outputs["rotation_enabled"].Value)
	assert.Equal(t, outputs["function_arn"].Value, outputs["rotation_lambda_arn"].Value)
	assert.Equal(t, "30", outputs["automatically_after_days"].Value)
	assert.Equal(t, "cron(0 10 * * ? *)", outputs["schedule_expression"].Value)
	assert.Equal(t, "2h", outputs["duration"].Value)

	env.Terraform(t, "plan", "-detailed-exitcode")
	env.Terraform(t, "destroy", "-auto-approve")
}
