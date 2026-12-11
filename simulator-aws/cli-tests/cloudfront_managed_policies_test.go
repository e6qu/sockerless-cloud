package aws_cli_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCloudFront_ManagedPolicies_CLI reads AWS managed CloudFront policies by
// their published IDs, lists the managed origin request policies, and sees
// CloudFront refuse to delete a managed response headers policy.
func TestCloudFront_ManagedPolicies_CLI(t *testing.T) {
	t.Parallel()
	var cache struct {
		CachePolicy struct {
			CachePolicyConfig struct {
				Name       string `json:"Name"`
				MinTTL     int64  `json:"MinTTL"`
				MaxTTL     int64  `json:"MaxTTL"`
				DefaultTTL int64  `json:"DefaultTTL"`
			} `json:"CachePolicyConfig"`
		} `json:"CachePolicy"`
	}
	parseJSON(t, runCLI(t, awsCLI("cloudfront", "get-cache-policy", "--id", "4135ea2d-6df8-44a3-9df3-4b5a84be39ad", "--output", "json")), &cache)
	assert.Equal(t, "Managed-CachingDisabled", cache.CachePolicy.CachePolicyConfig.Name)
	assert.Zero(t, cache.CachePolicy.CachePolicyConfig.MaxTTL)

	var orps struct {
		OriginRequestPolicyList struct {
			Items []struct {
				Type                string `json:"Type"`
				OriginRequestPolicy struct {
					Id string `json:"Id"`
				} `json:"OriginRequestPolicy"`
			} `json:"Items"`
		} `json:"OriginRequestPolicyList"`
	}
	parseJSON(t, runCLI(t, awsCLI("cloudfront", "list-origin-request-policies", "--type", "managed", "--output", "json")), &orps)
	require.Len(t, orps.OriginRequestPolicyList.Items, 8)
	for _, item := range orps.OriginRequestPolicyList.Items {
		assert.Equal(t, "managed", item.Type)
	}

	var rhp struct {
		ETag                  string `json:"ETag"`
		ResponseHeadersPolicy struct {
			ResponseHeadersPolicyConfig struct {
				Name       string `json:"Name"`
				CorsConfig struct {
					AccessControlAllowOrigins struct {
						Items []string `json:"Items"`
					} `json:"AccessControlAllowOrigins"`
				} `json:"CorsConfig"`
			} `json:"ResponseHeadersPolicyConfig"`
		} `json:"ResponseHeadersPolicy"`
	}
	parseJSON(t, runCLI(t, awsCLI("cloudfront", "get-response-headers-policy", "--id", "60669652-455b-4ae9-85a4-c4c02393f86c", "--output", "json")), &rhp)
	assert.Equal(t, "Managed-SimpleCORS", rhp.ResponseHeadersPolicy.ResponseHeadersPolicyConfig.Name)
	assert.Equal(t, []string{"*"}, rhp.ResponseHeadersPolicy.ResponseHeadersPolicyConfig.CorsConfig.AccessControlAllowOrigins.Items)
	assert.Contains(t, runCLIExpectError(t, awsCLI("cloudfront", "delete-response-headers-policy",
		"--id", "60669652-455b-4ae9-85a4-c4c02393f86c", "--if-match", rhp.ETag)), "IllegalDelete")
}
