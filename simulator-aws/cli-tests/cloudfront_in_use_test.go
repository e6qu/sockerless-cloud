package aws_cli_test

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestCloudFront_CachePolicyInUse_CLI deletes a cache policy a distribution
// uses, then walks list-cache-policies one item a page.
func TestCloudFront_CachePolicyInUse_CLI(t *testing.T) {
	t.Parallel()
	stamp := time.Now().Format("150405.000000000")
	out := runCLI(t, awsCLI("cloudfront", "create-cache-policy", "--output", "json", "--cache-policy-config", fmt.Sprintf(`{
		"Name": "cli-inuse-cp-%s", "MinTTL": 1,
		"ParametersInCacheKeyAndForwardedToOrigin": {
			"EnableAcceptEncodingGzip": true,
			"HeadersConfig": {"HeaderBehavior": "none"},
			"CookiesConfig": {"CookieBehavior": "none"},
			"QueryStringsConfig": {"QueryStringBehavior": "none"}
		}
	}`, stamp)))
	var policy struct {
		CachePolicy struct{ Id string }
		ETag        string
	}
	require.NoError(t, json.Unmarshal([]byte(out), &policy))

	out = runCLI(t, awsCLI("cloudfront", "create-distribution", "--output", "json", "--distribution-config", fmt.Sprintf(`{
		"CallerReference": "cli-inuse-%s", "Comment": "uses a cache policy", "Enabled": true,
		"Origins": {"Quantity": 1, "Items": [{"Id": "o1", "DomainName": "example.com", "CustomOriginConfig": {"HTTPPort": 80, "HTTPSPort": 443, "OriginProtocolPolicy": "http-only"}}]},
		"DefaultCacheBehavior": {"TargetOriginId": "o1", "ViewerProtocolPolicy": "allow-all", "CachePolicyId": "%s"}
	}`, stamp, policy.CachePolicy.Id)))
	var dist struct{ Distribution struct{ Id string } }
	require.NoError(t, json.Unmarshal([]byte(out), &dist))

	refused := runCLIExpectError(t, awsCLI("cloudfront", "delete-cache-policy", "--id", policy.CachePolicy.Id, "--if-match", policy.ETag))
	require.Contains(t, refused, "CachePolicyInUse")

	seen := 0
	marker := ""
	for {
		args := []string{"cloudfront", "list-cache-policies", "--type", "custom", "--max-items", "1", "--output", "json"}
		if marker != "" {
			args = append(args, "--marker", marker)
		}
		var page struct {
			CachePolicyList struct {
				NextMarker string
				Items      []struct{ CachePolicy struct{ Id string } }
			}
		}
		require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI(args...))), &page))
		require.LessOrEqual(t, len(page.CachePolicyList.Items), 1)
		for _, item := range page.CachePolicyList.Items {
			if item.CachePolicy.Id == policy.CachePolicy.Id {
				seen++
			}
		}
		if page.CachePolicyList.NextMarker == "" {
			break
		}
		marker = page.CachePolicyList.NextMarker
	}
	require.Equal(t, 1, seen, "the walk sees the cache policy once")

	cfExtras3DeleteDistributionCLI(dist.Distribution.Id)
	runCLI(t, awsCLI("cloudfront", "delete-cache-policy", "--id", policy.CachePolicy.Id, "--if-match", policy.ETag))
}
