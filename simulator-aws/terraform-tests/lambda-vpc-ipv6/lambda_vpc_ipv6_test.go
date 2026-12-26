package lambdavpcipv6_test

import (
	"encoding/json"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/e6qu/sockerless-cloud/simulator-aws/terraform-tests/internal/tfsim"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestLambdaVpcIPv6Terraform joins a function to a dual-stack subnet with
// ipv6_allowed_for_dual_stack, reads the option back, and plans clean.
func TestLambdaVpcIPv6Terraform(t *testing.T) {
	handler, err := filepath.Abs("../../../testdata/lambda-runtime-handler")
	require.NoError(t, err)
	tfsim.BuildGoScratchImage(t, "sockerless-lambda-runtime-handler:aws-terraform", handler, "lambda-runtime-handler")
	architecture := "x86_64"
	if runtime.GOARCH == "arm64" {
		architecture = "arm64"
	}
	vars := []string{"-var", "lambda_architecture=" + architecture}

	env := tfsim.Start(t, ".")
	env.Terraform(t, "init")
	env.Terraform(t, append([]string{"apply", "-auto-approve"}, vars...)...)
	var outputs map[string]struct {
		Value string `json:"value"`
	}
	require.NoError(t, json.Unmarshal(env.Terraform(t, "output", "-json"), &outputs))
	assert.Equal(t, "true", outputs["ipv6_allowed_for_dual_stack"].Value)
	assert.Equal(t, outputs["expected_vpc_id"].Value, outputs["vpc_id"].Value)
	env.Terraform(t, append([]string{"plan", "-detailed-exitcode"}, vars...)...)

	env.Terraform(t, append([]string{"destroy", "-auto-approve"}, vars...)...)
}
