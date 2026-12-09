package cloudfront_distribution_references_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/e6qu/sockerless-cloud/simulator-aws/terraform-tests/internal/tfsim"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCloudFrontDistributionReferencesTerraform applies an
// aws_cloudfront_distribution whose cache behavior names the AWS managed
// policies and a key group, plans no drift, and sees CloudFront refuse an
// update to a cache policy that does not exist while the distribution keeps
// the one it had.
func TestCloudFrontDistributionReferencesTerraform(t *testing.T) {
	env := tfsim.Start(t, ".")
	env.Terraform(t, "init")
	env.Terraform(t, "apply", "-auto-approve")

	var raw map[string]struct {
		Value json.RawMessage `json:"value"`
	}
	require.NoError(t, json.Unmarshal(env.Terraform(t, "output", "-json"), &raw))
	assert.JSONEq(t, `"658327ea-f89d-4fab-a63d-7e88639e58f6"`, string(raw["cache_policy_id"].Value))
	var keyGroups []string
	require.NoError(t, json.Unmarshal(raw["trusted_key_groups"].Value, &keyGroups))
	require.Len(t, keyGroups, 1)
	env.Terraform(t, "plan", "-detailed-exitcode")

	out := env.TerraformFails(t, "apply", "-auto-approve", "-no-color", "-var", "cache_policy_id=00000000-0000-0000-0000-000000000000")
	assert.Contains(t, strings.Join(strings.Fields(strings.ReplaceAll(string(out), "│", " ")), " "), "NoSuchCachePolicy")

	env.Terraform(t, "apply", "-auto-approve", "-refresh-only")
	require.NoError(t, json.Unmarshal(env.Terraform(t, "output", "-json"), &raw))
	assert.JSONEq(t, `"658327ea-f89d-4fab-a63d-7e88639e58f6"`, string(raw["cache_policy_id"].Value), "the refused update leaves the cache policy in place")

	env.Terraform(t, "destroy", "-auto-approve")
}
