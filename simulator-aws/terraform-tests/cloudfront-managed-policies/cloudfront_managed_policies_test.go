package cloudfront_managed_policies_test

import (
	"encoding/json"
	"testing"

	"github.com/e6qu/sockerless-cloud/simulator-aws/terraform-tests/internal/tfsim"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCloudFrontManagedPoliciesTerraform reads AWS managed cache, origin
// request and response headers policies through the provider's data sources,
// by the Managed- names they carry and by a published ID.
func TestCloudFrontManagedPoliciesTerraform(t *testing.T) {
	env := tfsim.Start(t, ".")
	env.Terraform(t, "init")
	env.Terraform(t, "apply", "-auto-approve")

	var raw map[string]struct {
		Value json.RawMessage `json:"value"`
	}
	require.NoError(t, json.Unmarshal(env.Terraform(t, "output", "-json"), &raw))
	assert.JSONEq(t, `"658327ea-f89d-4fab-a63d-7e88639e58f6"`, string(raw["optimized_id"].Value))
	assert.JSONEq(t, `86400`, string(raw["optimized_default_ttl"].Value))
	assert.JSONEq(t, `"UseOriginCacheControlHeaders"`, string(raw["origin_headers_name"].Value))
	assert.JSONEq(t, `"all"`, string(raw["origin_headers_cookies"].Value))
	assert.JSONEq(t, `"88a5eaf4-2fd4-4709-b370-b4c650ea3fcf"`, string(raw["cors_s3_id"].Value))
	assert.JSONEq(t, `["Access-Control-Request-Headers","Access-Control-Request-Method","Origin"]`, string(raw["cors_s3_headers"].Value))
	assert.JSONEq(t, `"67f7725c-6f97-4210-82d7-5512b31e9d03"`, string(raw["security_id"].Value))
	assert.JSONEq(t, `"SAMEORIGIN"`, string(raw["security_frame_option"].Value))
	env.Terraform(t, "plan", "-detailed-exitcode")
	env.Terraform(t, "destroy", "-auto-approve")
}
