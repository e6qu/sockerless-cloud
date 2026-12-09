package aws_cli_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestCloudFront_DistributionRefusesMissingReferences_CLI creates
// distributions whose cache behavior names an origin, a policy or a key group
// that does not exist, and expects the refusal the CloudFront model names.
func TestCloudFront_DistributionRefusesMissingReferences_CLI(t *testing.T) {
	t.Parallel()
	stamp := time.Now().Format("150405.000000000")
	missing := "00000000-0000-0000-0000-000000000000"
	for _, tc := range []struct {
		name, behavior, code string
	}{
		{"target-origin", `"TargetOriginId":"o2","CachePolicyId":"` + cfManagedCachingOptimizedCLI + `"`, "NoSuchOrigin"},
		{"cache-policy", `"TargetOriginId":"o1","CachePolicyId":"` + missing + `"`, "NoSuchCachePolicy"},
		{"origin-request-policy", `"TargetOriginId":"o1","CachePolicyId":"` + cfManagedCachingOptimizedCLI + `","OriginRequestPolicyId":"` + missing + `"`, "NoSuchOriginRequestPolicy"},
		{"response-headers-policy", `"TargetOriginId":"o1","CachePolicyId":"` + cfManagedCachingOptimizedCLI + `","ResponseHeadersPolicyId":"` + missing + `"`, "NoSuchResponseHeadersPolicy"},
		{"key-group", `"TargetOriginId":"o1","CachePolicyId":"` + cfManagedCachingOptimizedCLI + `","TrustedKeyGroups":{"Enabled":true,"Quantity":1,"Items":["` + missing + `"]}`, "TrustedKeyGroupDoesNotExist"},
	} {
		conf := fmt.Sprintf(`{
			"CallerReference":"cli-refs-%s-%s","Comment":"cli references","Enabled":true,
			"Origins":{"Quantity":1,"Items":[%s]},
			"DefaultCacheBehavior":{"ViewerProtocolPolicy":"allow-all",%s}
		}`, tc.name, stamp, cfCustomOriginCLI, tc.behavior)
		out := runCLIExpectError(t, awsCLI("cloudfront", "create-distribution", "--distribution-config", conf))
		require.Containsf(t, out, tc.code, "a distribution naming a missing %s", tc.name)
	}

	keyGroup := cfCreateKeyGroupCLI(t, "cli-refs-"+stamp)
	distID := cfCreateReferencingDistributionCLI(t, cfCustomOriginCLI, "")
	require.NotEmpty(t, distID)
	conf := fmt.Sprintf(`{
		"CallerReference":"cli-refs-valid-%s","Comment":"cli references","Enabled":true,
		"Origins":{"Quantity":1,"Items":[%s]},
		"DefaultCacheBehavior":{"TargetOriginId":"o1","ViewerProtocolPolicy":"allow-all","CachePolicyId":"%s","OriginRequestPolicyId":"%s","ResponseHeadersPolicyId":"%s","TrustedKeyGroups":{"Enabled":true,"Quantity":1,"Items":["%s"]}}
	}`, stamp, cfCustomOriginCLI, cfManagedCachingOptimizedCLI, cfManagedCORSS3OriginCLI, cfManagedSimpleCORSCLI, keyGroup)
	var created struct{ Distribution struct{ Id string } }
	parseJSON(t, runCLI(t, awsCLI("cloudfront", "create-distribution", "--output", "json", "--distribution-config", conf)), &created)
	t.Cleanup(func() { cfExtras3DeleteDistributionCLI(created.Distribution.Id) })
	require.NotEmpty(t, created.Distribution.Id, "a distribution whose references all exist is created")
}
