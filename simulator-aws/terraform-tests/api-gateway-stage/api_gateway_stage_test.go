package apigatewaystage_test

import (
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"regexp"
	"testing"

	"github.com/e6qu/sockerless-cloud/simulator-aws/terraform-tests/internal/tfsim"
	"github.com/stretchr/testify/require"
)

// TestAPIGatewayStageTerraform applies a REST API stage with stage variables,
// X-Ray tracing, a cache cluster, CloudWatch Logs access logging and tags,
// a client certificate, a documentation part and the documentation version
// the stage publishes, a model a method response names, plus method settings
// for every method, and a usage plan with a method throttle on the stage and a
// quota, then checks a second plan is empty, changes the plan's quota and
// method throttle in place, and destroys the stack.
func TestAPIGatewayStageTerraform(t *testing.T) {
	env := tfsim.Start(t, ".")
	env.Terraform(t, "init")
	env.Terraform(t, "apply", "-auto-approve")

	var outputs map[string]struct {
		Value string `json:"value"`
	}
	require.NoError(t, json.Unmarshal(env.Terraform(t, "output", "-json"), &outputs))
	apiID := outputs["api_id"].Value
	require.Regexp(t, regexp.MustCompile(`^[a-z0-9]{10}$`), apiID)
	require.Regexp(t, regexp.MustCompile(`^[a-z0-9]{10}$`), outputs["root_resource_id"].Value)
	require.Regexp(t, regexp.MustCompile(`^[a-z0-9]{6}$`), outputs["model_id"].Value, "the AWS CLI's examples record six-character model and deployment IDs")
	require.Regexp(t, regexp.MustCompile(`^[a-z0-9]{6}$`), outputs["deployment_id"].Value)
	require.Equal(t, "arn:aws:apigateway:us-east-1::/restapis/"+apiID+"/stages/prod", outputs["stage_arn"].Value)
	require.Equal(t, "https://"+apiID+".execute-api.us-east-1.amazonaws.com/prod", outputs["invoke_url"].Value)

	block, _ := pem.Decode([]byte(outputs["client_certificate_pem"].Value))
	require.NotNil(t, block, "pem_encoded_certificate is PEM")
	cert, err := x509.ParseCertificate(block.Bytes)
	require.NoError(t, err)
	require.Equal(t, outputs["client_certificate_id"].Value, cert.Subject.CommonName)

	env.Terraform(t, "plan", "-detailed-exitcode")

	planID := outputs["usage_plan_id"].Value
	changed := []string{"-var", "quota_limit=7000", "-var", "method_rate_limit=8"}
	env.Terraform(t, append([]string{"apply", "-auto-approve"}, changed...)...)
	env.Terraform(t, append([]string{"plan", "-detailed-exitcode"}, changed...)...)
	require.NoError(t, json.Unmarshal(env.Terraform(t, "output", "-json"), &outputs))
	require.Equal(t, planID, outputs["usage_plan_id"].Value, "the quota and throttle change in place")

	env.Terraform(t, append([]string{"destroy", "-auto-approve"}, changed...)...)
}
