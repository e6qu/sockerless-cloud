package aws_sdk_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/service/cloudfront"
	cftypes "github.com/aws/aws-sdk-go-v2/service/cloudfront/types"
	"github.com/aws/smithy-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func cfReferencesConfig(caller string) *cftypes.DistributionConfig {
	return &cftypes.DistributionConfig{
		CallerReference: aws.String(caller),
		Comment:         aws.String("sdk distribution references"),
		Enabled:         aws.Bool(true),
		Origins: &cftypes.Origins{Quantity: aws.Int32(1), Items: []cftypes.Origin{{
			Id:         aws.String("o1"),
			DomainName: aws.String("example.com"),
			CustomOriginConfig: &cftypes.CustomOriginConfig{
				HTTPPort: aws.Int32(80), HTTPSPort: aws.Int32(443), OriginProtocolPolicy: cftypes.OriginProtocolPolicyHttpOnly,
			},
		}}},
		DefaultCacheBehavior: &cftypes.DefaultCacheBehavior{
			TargetOriginId:       aws.String("o1"),
			ViewerProtocolPolicy: cftypes.ViewerProtocolPolicyAllowAll,
			CachePolicyId:        aws.String(cfManagedCachingOptimized),
		},
	}
}

func requireCloudFrontRefusal(t *testing.T, err error, status int, code string) {
	t.Helper()
	var apiErr smithy.APIError
	require.True(t, errors.As(err, &apiErr), "want %s, got %v", code, err)
	assert.Equal(t, code, apiErr.ErrorCode())
	var respErr *awshttp.ResponseError
	require.True(t, errors.As(err, &respErr))
	assert.Equal(t, status, respErr.HTTPStatusCode(), code)
}

// TestCloudFront_DistributionRefusesMissingReferences_SDK creates and updates
// distributions whose origins and cache behaviors name resources that do not
// exist, and expects the refusal the CloudFront model names for each.
func TestCloudFront_DistributionRefusesMissingReferences_SDK(t *testing.T) {
	t.Parallel()
	c := cfClient()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	stamp := time.Now().Format("150405.000000000")

	cases := []struct {
		name   string
		mutate func(*cftypes.DistributionConfig)
		status int
		code   string
	}{
		{"target origin", func(d *cftypes.DistributionConfig) { d.DefaultCacheBehavior.TargetOriginId = aws.String("o2") }, 404, "NoSuchOrigin"},
		{"origin group member", func(d *cftypes.DistributionConfig) {
			d.OriginGroups = &cftypes.OriginGroups{Quantity: aws.Int32(1), Items: []cftypes.OriginGroup{{
				Id: aws.String("group"),
				FailoverCriteria: &cftypes.OriginGroupFailoverCriteria{StatusCodes: &cftypes.StatusCodes{
					Quantity: aws.Int32(1), Items: []int32{503},
				}},
				Members: &cftypes.OriginGroupMembers{Quantity: aws.Int32(2), Items: []cftypes.OriginGroupMember{
					{OriginId: aws.String("o1")}, {OriginId: aws.String("o2")},
				}},
			}}}
		}, 404, "NoSuchOrigin"},
		{"cache policy", func(d *cftypes.DistributionConfig) {
			d.DefaultCacheBehavior.CachePolicyId = aws.String("00000000-0000-0000-0000-000000000000")
		}, 404, "NoSuchCachePolicy"},
		{"ordered behavior cache policy", func(d *cftypes.DistributionConfig) {
			d.CacheBehaviors = &cftypes.CacheBehaviors{Quantity: aws.Int32(1), Items: []cftypes.CacheBehavior{{
				PathPattern:          aws.String("/api/*"),
				TargetOriginId:       aws.String("o1"),
				ViewerProtocolPolicy: cftypes.ViewerProtocolPolicyHttpsOnly,
				CachePolicyId:        aws.String("00000000-0000-0000-0000-000000000000"),
			}}}
		}, 404, "NoSuchCachePolicy"},
		{"origin request policy", func(d *cftypes.DistributionConfig) {
			d.DefaultCacheBehavior.OriginRequestPolicyId = aws.String("00000000-0000-0000-0000-000000000000")
		}, 404, "NoSuchOriginRequestPolicy"},
		{"response headers policy", func(d *cftypes.DistributionConfig) {
			d.DefaultCacheBehavior.ResponseHeadersPolicyId = aws.String("00000000-0000-0000-0000-000000000000")
		}, 404, "NoSuchResponseHeadersPolicy"},
		{"field-level encryption", func(d *cftypes.DistributionConfig) {
			d.DefaultCacheBehavior.FieldLevelEncryptionId = aws.String("C0000000000000")
		}, 404, "NoSuchFieldLevelEncryptionConfig"},
		{"real-time log configuration", func(d *cftypes.DistributionConfig) {
			d.DefaultCacheBehavior.RealtimeLogConfigArn = aws.String("arn:aws:cloudfront::000000000000:realtime-log-config/missing-" + stamp)
		}, 404, "NoSuchRealtimeLogConfig"},
		{"trusted key group", func(d *cftypes.DistributionConfig) {
			d.DefaultCacheBehavior.TrustedKeyGroups = &cftypes.TrustedKeyGroups{Enabled: aws.Bool(true), Quantity: aws.Int32(1), Items: []string{"00000000-0000-0000-0000-000000000000"}}
		}, 400, "TrustedKeyGroupDoesNotExist"},
		{"origin access identity", func(d *cftypes.DistributionConfig) {
			d.Origins.Items[0].CustomOriginConfig = nil
			d.Origins.Items[0].DomainName = aws.String("refs.s3.us-east-1.amazonaws.com")
			d.Origins.Items[0].S3OriginConfig = &cftypes.S3OriginConfig{OriginAccessIdentity: aws.String("origin-access-identity/cloudfront/E0000000000000")}
		}, 400, "InvalidOriginAccessIdentity"},
		{"origin access control", func(d *cftypes.DistributionConfig) {
			d.Origins.Items[0].CustomOriginConfig = nil
			d.Origins.Items[0].DomainName = aws.String("refs.s3.us-east-1.amazonaws.com")
			d.Origins.Items[0].S3OriginConfig = &cftypes.S3OriginConfig{OriginAccessIdentity: aws.String("")}
			d.Origins.Items[0].OriginAccessControlId = aws.String("E0000000000000")
		}, 400, "InvalidOriginAccessControl"},
		{"continuous deployment policy", func(d *cftypes.DistributionConfig) {
			d.ContinuousDeploymentPolicyId = aws.String("00000000-0000-0000-0000-000000000000")
		}, 404, "NoSuchContinuousDeploymentPolicy"},
	}
	for _, tc := range cases {
		cfg := cfReferencesConfig("refs-" + tc.name + "-" + stamp)
		tc.mutate(cfg)
		_, err := c.CreateDistribution(ctx, &cloudfront.CreateDistributionInput{DistributionConfig: cfg})
		requireCloudFrontRefusal(t, err, tc.status, tc.code)
	}

	keyGroup := cfCreateKeyGroup(t, ctx, c, "refs-"+stamp)
	valid := cfReferencesConfig("refs-valid-" + stamp)
	valid.DefaultCacheBehavior.OriginRequestPolicyId = aws.String(cfManagedCORSS3Origin)
	valid.DefaultCacheBehavior.ResponseHeadersPolicyId = aws.String(cfManagedSimpleCORS)
	valid.DefaultCacheBehavior.TrustedKeyGroups = &cftypes.TrustedKeyGroups{Enabled: aws.Bool(true), Quantity: aws.Int32(1), Items: []string{keyGroup}}
	created, err := c.CreateDistribution(ctx, &cloudfront.CreateDistributionInput{DistributionConfig: valid})
	require.NoError(t, err, "a distribution whose references all exist is created")
	id := created.Distribution.Id
	t.Cleanup(func() {
		bg := context.Background()
		g, err := c.GetDistribution(bg, &cloudfront.GetDistributionInput{Id: id})
		if err != nil {
			return
		}
		cfg := *g.Distribution.DistributionConfig
		cfg.Enabled = aws.Bool(false)
		if u, err := c.UpdateDistribution(bg, &cloudfront.UpdateDistributionInput{Id: id, IfMatch: g.ETag, DistributionConfig: &cfg}); err == nil {
			_, _ = c.DeleteDistribution(bg, &cloudfront.DeleteDistributionInput{Id: id, IfMatch: u.ETag})
		}
	})

	cfg := *created.Distribution.DistributionConfig
	behavior := *cfg.DefaultCacheBehavior
	behavior.CachePolicyId = aws.String("00000000-0000-0000-0000-000000000000")
	cfg.DefaultCacheBehavior = &behavior
	_, err = c.UpdateDistribution(ctx, &cloudfront.UpdateDistributionInput{Id: id, IfMatch: created.ETag, DistributionConfig: &cfg})
	requireCloudFrontRefusal(t, err, 404, "NoSuchCachePolicy")

	got, err := c.GetDistributionConfig(ctx, &cloudfront.GetDistributionConfigInput{Id: id})
	require.NoError(t, err)
	assert.Equal(t, aws.ToString(created.ETag), aws.ToString(got.ETag), "a refused update leaves the distribution as it was")
	assert.Equal(t, cfManagedCachingOptimized, aws.ToString(got.DistributionConfig.DefaultCacheBehavior.CachePolicyId))
}
