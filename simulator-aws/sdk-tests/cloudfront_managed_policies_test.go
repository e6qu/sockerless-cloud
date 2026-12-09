package aws_sdk_test

import (
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudfront"
	cftypes "github.com/aws/aws-sdk-go-v2/service/cloudfront/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCloudFront_ManagedPolicies_SDK reads the AWS managed cache, origin
// request and response headers policies under the IDs the CloudFront
// Developer Guide publishes, lists them under Type=managed, and sees CloudFront
// refuse to update or delete one.
func TestCloudFront_ManagedPolicies_SDK(t *testing.T) {
	t.Parallel()
	c := cfClient()

	optimized, err := c.GetCachePolicy(ctx, &cloudfront.GetCachePolicyInput{Id: aws.String("658327ea-f89d-4fab-a63d-7e88639e58f6")})
	require.NoError(t, err)
	cfg := optimized.CachePolicy.CachePolicyConfig
	assert.Equal(t, "Managed-CachingOptimized", aws.ToString(cfg.Name))
	assert.Equal(t, int64(1), aws.ToInt64(cfg.MinTTL))
	assert.Equal(t, int64(86400), aws.ToInt64(cfg.DefaultTTL))
	assert.Equal(t, int64(31536000), aws.ToInt64(cfg.MaxTTL))
	assert.True(t, aws.ToBool(cfg.ParametersInCacheKeyAndForwardedToOrigin.EnableAcceptEncodingGzip))
	assert.True(t, aws.ToBool(cfg.ParametersInCacheKeyAndForwardedToOrigin.EnableAcceptEncodingBrotli))
	assert.Equal(t, cftypes.CachePolicyHeaderBehaviorNone, cfg.ParametersInCacheKeyAndForwardedToOrigin.HeadersConfig.HeaderBehavior)

	media, err := c.GetCachePolicyConfig(ctx, &cloudfront.GetCachePolicyConfigInput{Id: aws.String("08627262-05a9-4f76-9ded-b50ca2e3a84f")})
	require.NoError(t, err)
	params := media.CachePolicyConfig.ParametersInCacheKeyAndForwardedToOrigin
	assert.True(t, aws.ToBool(params.EnableAcceptEncodingGzip))
	assert.False(t, aws.ToBool(params.EnableAcceptEncodingBrotli), "Elemental-MediaPackage caches compressed objects for Gzip only")
	assert.Equal(t, cftypes.CachePolicyQueryStringBehaviorWhitelist, params.QueryStringsConfig.QueryStringBehavior)
	assert.Equal(t, []string{"aws.manifestfilter", "start", "end", "m"}, params.QueryStringsConfig.QueryStrings.Items)

	managed := map[string]string{}
	var marker *string
	for {
		out, err := c.ListCachePolicies(ctx, &cloudfront.ListCachePoliciesInput{Type: cftypes.CachePolicyTypeManaged, Marker: marker, MaxItems: aws.Int32(3)})
		require.NoError(t, err)
		for _, item := range out.CachePolicyList.Items {
			assert.Equal(t, cftypes.CachePolicyTypeManaged, item.Type)
			managed[aws.ToString(item.CachePolicy.Id)] = aws.ToString(item.CachePolicy.CachePolicyConfig.Name)
		}
		if out.CachePolicyList.NextMarker == nil {
			break
		}
		marker = out.CachePolicyList.NextMarker
	}
	assert.Len(t, managed, 7)
	assert.Equal(t, "UseOriginCacheControlHeaders", managed["83da9c7e-98b4-4e11-a168-04f0df8e2c65"])
	assert.Equal(t, "Managed-CachingDisabled", managed["4135ea2d-6df8-44a3-9df3-4b5a84be39ad"])

	_, err = c.UpdateCachePolicy(ctx, &cloudfront.UpdateCachePolicyInput{
		Id: optimized.CachePolicy.Id, IfMatch: optimized.ETag, CachePolicyConfig: cfg,
	})
	var illegalUpdate *cftypes.IllegalUpdate
	require.ErrorAs(t, err, &illegalUpdate)
	_, err = c.DeleteCachePolicy(ctx, &cloudfront.DeleteCachePolicyInput{Id: optimized.CachePolicy.Id, IfMatch: optimized.ETag})
	var illegalDelete *cftypes.IllegalDelete
	require.ErrorAs(t, err, &illegalDelete)

	exceptHost, err := c.GetOriginRequestPolicy(ctx, &cloudfront.GetOriginRequestPolicyInput{Id: aws.String("b689b0a8-53d0-40ab-baf2-68738e2966ac")})
	require.NoError(t, err)
	orp := exceptHost.OriginRequestPolicy.OriginRequestPolicyConfig
	assert.Equal(t, "Managed-AllViewerExceptHostHeader", aws.ToString(orp.Name))
	assert.Equal(t, cftypes.OriginRequestPolicyHeaderBehaviorAllExcept, orp.HeadersConfig.HeaderBehavior)
	assert.Equal(t, []string{"Host"}, orp.HeadersConfig.Headers.Items)
	assert.Equal(t, cftypes.OriginRequestPolicyCookieBehaviorAll, orp.CookiesConfig.CookieBehavior)
	orps, err := c.ListOriginRequestPolicies(ctx, &cloudfront.ListOriginRequestPoliciesInput{Type: cftypes.OriginRequestPolicyTypeManaged})
	require.NoError(t, err)
	assert.Len(t, orps.OriginRequestPolicyList.Items, 8)
	_, err = c.DeleteOriginRequestPolicy(ctx, &cloudfront.DeleteOriginRequestPolicyInput{Id: exceptHost.OriginRequestPolicy.Id, IfMatch: exceptHost.ETag})
	require.ErrorAs(t, err, &illegalDelete)

	security, err := c.GetResponseHeadersPolicy(ctx, &cloudfront.GetResponseHeadersPolicyInput{Id: aws.String("67f7725c-6f97-4210-82d7-5512b31e9d03")})
	require.NoError(t, err)
	headers := security.ResponseHeadersPolicy.ResponseHeadersPolicyConfig.SecurityHeadersConfig
	assert.Equal(t, "Managed-SecurityHeadersPolicy", aws.ToString(security.ResponseHeadersPolicy.ResponseHeadersPolicyConfig.Name))
	assert.Equal(t, cftypes.ReferrerPolicyListStrictOriginWhenCrossOrigin, headers.ReferrerPolicy.ReferrerPolicy)
	assert.Equal(t, int32(31536000), aws.ToInt32(headers.StrictTransportSecurity.AccessControlMaxAgeSec))
	assert.True(t, aws.ToBool(headers.ContentTypeOptions.Override), "X-Content-Type-Options is the one header the policy overrides")
	assert.False(t, aws.ToBool(headers.FrameOptions.Override))
	assert.Equal(t, cftypes.FrameOptionsListSameorigin, headers.FrameOptions.FrameOption)
	rhps, err := c.ListResponseHeadersPolicies(ctx, &cloudfront.ListResponseHeadersPoliciesInput{Type: cftypes.ResponseHeadersPolicyTypeManaged})
	require.NoError(t, err)
	assert.Len(t, rhps.ResponseHeadersPolicyList.Items, 5)
	_, err = c.UpdateResponseHeadersPolicy(ctx, &cloudfront.UpdateResponseHeadersPolicyInput{
		Id: security.ResponseHeadersPolicy.Id, IfMatch: security.ETag, ResponseHeadersPolicyConfig: security.ResponseHeadersPolicy.ResponseHeadersPolicyConfig,
	})
	require.ErrorAs(t, err, &illegalUpdate)
}
