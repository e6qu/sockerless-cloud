package aws_sdk_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudfront"
	cftypes "github.com/aws/aws-sdk-go-v2/service/cloudfront/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func cfExtras3Caller() string {
	return "sdk-extras3-" + time.Now().Format("150405.000000000")
}

// cfExtras3MakeDistribution creates a minimal enabled distribution, returns
// its id and ETag, and registers a cleanup that disables, then deletes it.
func cfExtras3MakeDistribution(t *testing.T, c *cloudfront.Client, ctx context.Context) (string, string) {
	t.Helper()
	caller := cfExtras3Caller()
	out, err := c.CreateDistribution(ctx, &cloudfront.CreateDistributionInput{
		DistributionConfig: &cftypes.DistributionConfig{
			CallerReference: aws.String(caller),
			Comment:         aws.String("sdk extras3"),
			Enabled:         aws.Bool(true),
			Origins: &cftypes.Origins{
				Quantity: aws.Int32(1),
				Items: []cftypes.Origin{{
					Id:         aws.String("o1"),
					DomainName: aws.String("example.com"),
					CustomOriginConfig: &cftypes.CustomOriginConfig{
						HTTPPort:             aws.Int32(80),
						HTTPSPort:            aws.Int32(443),
						OriginProtocolPolicy: cftypes.OriginProtocolPolicyHttpOnly,
						OriginSslProtocols: &cftypes.OriginSslProtocols{
							Quantity: aws.Int32(1),
							Items:    []cftypes.SslProtocol{cftypes.SslProtocolTLSv12},
						},
					},
				}},
			},
			DefaultCacheBehavior: &cftypes.DefaultCacheBehavior{
				TargetOriginId:       aws.String("o1"),
				ViewerProtocolPolicy: cftypes.ViewerProtocolPolicyAllowAll,
				ForwardedValues: &cftypes.ForwardedValues{
					QueryString: aws.Bool(false),
					Cookies:     &cftypes.CookiePreference{Forward: cftypes.ItemSelectionNone},
				},
				MinTTL: aws.Int64(0),
			},
			ViewerCertificate: &cftypes.ViewerCertificate{CloudFrontDefaultCertificate: aws.Bool(true)},
			Restrictions: &cftypes.Restrictions{
				GeoRestriction: &cftypes.GeoRestriction{RestrictionType: cftypes.GeoRestrictionTypeNone, Quantity: aws.Int32(0)},
			},
		},
	})
	require.NoError(t, err)
	id := aws.ToString(out.Distribution.Id)
	etag := aws.ToString(out.ETag)
	t.Cleanup(func() {
		bg := context.Background()
		g, gerr := c.GetDistribution(bg, &cloudfront.GetDistributionInput{Id: aws.String(id)})
		if gerr != nil {
			return
		}
		cfg := *g.Distribution.DistributionConfig
		cfg.Enabled = aws.Bool(false)
		u, uerr := c.UpdateDistribution(bg, &cloudfront.UpdateDistributionInput{Id: aws.String(id), IfMatch: g.ETag, DistributionConfig: &cfg})
		if uerr == nil {
			_, _ = c.DeleteDistribution(bg, &cloudfront.DeleteDistributionInput{Id: aws.String(id), IfMatch: u.ETag})
		}
	})
	return id, etag
}

func TestCloudFront_CopyAndStaging(t *testing.T) {
	t.Parallel()
	c := cfClient()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	id, etag := cfExtras3MakeDistribution(t, c, ctx)

	cp, err := c.CopyDistribution(ctx, &cloudfront.CopyDistributionInput{
		PrimaryDistributionId: aws.String(id),
		IfMatch:               aws.String(etag),
		CallerReference:       aws.String(cfExtras3Caller()),
		Staging:               aws.Bool(true),
	})
	require.NoError(t, err)
	stagingID := aws.ToString(cp.Distribution.Id)
	require.NotEmpty(t, stagingID)
	require.NotEqual(t, id, stagingID)
	t.Cleanup(func() {
		bg := context.Background()
		g, gerr := c.GetDistribution(bg, &cloudfront.GetDistributionInput{Id: aws.String(stagingID)})
		if gerr != nil {
			return
		}
		cfg := *g.Distribution.DistributionConfig
		cfg.Enabled = aws.Bool(false)
		u, uerr := c.UpdateDistribution(bg, &cloudfront.UpdateDistributionInput{Id: aws.String(stagingID), IfMatch: g.ETag, DistributionConfig: &cfg})
		if uerr == nil {
			_, _ = c.DeleteDistribution(bg, &cloudfront.DeleteDistributionInput{Id: aws.String(stagingID), IfMatch: u.ETag})
		}
	})

	get, err := c.GetDistribution(ctx, &cloudfront.GetDistributionInput{Id: aws.String(id)})
	require.NoError(t, err)
	pr, err := c.UpdateDistributionWithStagingConfig(ctx, &cloudfront.UpdateDistributionWithStagingConfigInput{
		Id:                    aws.String(id),
		StagingDistributionId: aws.String(stagingID),
		IfMatch:               get.ETag,
	})
	require.NoError(t, err)
	assert.Equal(t, id, aws.ToString(pr.Distribution.Id))
}

func TestCloudFront_DistributionTenant(t *testing.T) {
	t.Parallel()
	c := cfClient()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	distID, _ := cfExtras3MakeDistribution(t, c, ctx)
	domain := "tenant-" + time.Now().Format("150405") + ".example.com"

	create, err := c.CreateDistributionTenant(ctx, &cloudfront.CreateDistributionTenantInput{
		DistributionId: aws.String(distID),
		Name:           aws.String("sdk-tenant-" + time.Now().Format("150405")),
		Domains:        []cftypes.DomainItem{{Domain: aws.String(domain)}},
	})
	require.NoError(t, err)
	tenantID := aws.ToString(create.DistributionTenant.Id)
	require.NotEmpty(t, tenantID)
	etag := aws.ToString(create.ETag)
	t.Cleanup(func() {
		bg := context.Background()
		g, gerr := c.GetDistributionTenant(bg, &cloudfront.GetDistributionTenantInput{Identifier: aws.String(tenantID)})
		if gerr == nil {
			_, _ = c.DeleteDistributionTenant(bg, &cloudfront.DeleteDistributionTenantInput{Id: aws.String(tenantID), IfMatch: g.ETag})
		}
	})

	get, err := c.GetDistributionTenant(ctx, &cloudfront.GetDistributionTenantInput{Identifier: aws.String(tenantID)})
	require.NoError(t, err)
	assert.Equal(t, distID, aws.ToString(get.DistributionTenant.DistributionId))

	byDomain, err := c.GetDistributionTenantByDomain(ctx, &cloudfront.GetDistributionTenantByDomainInput{Domain: aws.String(domain)})
	require.NoError(t, err)
	assert.Equal(t, tenantID, aws.ToString(byDomain.DistributionTenant.Id))

	upd, err := c.UpdateDistributionTenant(ctx, &cloudfront.UpdateDistributionTenantInput{
		Id:      aws.String(tenantID),
		IfMatch: aws.String(etag),
		Enabled: aws.Bool(false),
	})
	require.NoError(t, err)
	assert.False(t, aws.ToBool(upd.DistributionTenant.Enabled))
	etag = aws.ToString(upd.ETag)

	list, err := c.ListDistributionTenants(ctx, &cloudfront.ListDistributionTenantsInput{})
	require.NoError(t, err)
	found := false
	for _, s := range list.DistributionTenantList {
		if aws.ToString(s.Id) == tenantID {
			found = true
		}
	}
	assert.True(t, found)

	webACL := "arn:aws:wafv2:us-east-1:111122223333:global/webacl/tenant-" + time.Now().Format("150405.000000000") + "/abc"
	tenantsByWebACL := func() []string {
		t.Helper()
		out, err := c.ListDistributionTenantsByCustomization(ctx, &cloudfront.ListDistributionTenantsByCustomizationInput{WebACLArn: aws.String(webACL)})
		require.NoError(t, err)
		var ids []string
		for _, s := range out.DistributionTenantList {
			ids = append(ids, aws.ToString(s.Id))
		}
		return ids
	}
	assert.Empty(t, tenantsByWebACL(), "no tenant overrides the web ACL yet")

	assoc, err := c.AssociateDistributionTenantWebACL(ctx, &cloudfront.AssociateDistributionTenantWebACLInput{
		Id:        aws.String(tenantID),
		WebACLArn: aws.String(webACL),
		IfMatch:   aws.String(etag),
	})
	require.NoError(t, err)
	assert.Equal(t, tenantID, aws.ToString(assoc.Id))
	etag = aws.ToString(assoc.ETag)
	assert.Equal(t, []string{tenantID}, tenantsByWebACL())
	got, err := c.GetDistributionTenant(ctx, &cloudfront.GetDistributionTenantInput{Identifier: aws.String(tenantID)})
	require.NoError(t, err)
	require.NotNil(t, got.DistributionTenant.Customizations)
	require.NotNil(t, got.DistributionTenant.Customizations.WebAcl)
	assert.Equal(t, cftypes.CustomizationActionTypeOverride, got.DistributionTenant.Customizations.WebAcl.Action)
	assert.Equal(t, webACL, aws.ToString(got.DistributionTenant.Customizations.WebAcl.Arn))

	disassoc, err := c.DisassociateDistributionTenantWebACL(ctx, &cloudfront.DisassociateDistributionTenantWebACLInput{
		Id:      aws.String(tenantID),
		IfMatch: aws.String(etag),
	})
	require.NoError(t, err)
	assert.Equal(t, tenantID, aws.ToString(disassoc.Id))
	assert.Empty(t, tenantsByWebACL(), "disassociating ends the override")

	inv, err := c.CreateInvalidationForDistributionTenant(ctx, &cloudfront.CreateInvalidationForDistributionTenantInput{
		Id: aws.String(tenantID),
		InvalidationBatch: &cftypes.InvalidationBatch{
			CallerReference: aws.String(cfExtras3Caller()),
			Paths:           &cftypes.Paths{Quantity: aws.Int32(1), Items: []string{"/*"}},
		},
	})
	require.NoError(t, err)
	invID := aws.ToString(inv.Invalidation.Id)
	require.NotEmpty(t, invID)

	gi, err := c.GetInvalidationForDistributionTenant(ctx, &cloudfront.GetInvalidationForDistributionTenantInput{
		DistributionTenantId: aws.String(tenantID),
		Id:                   aws.String(invID),
	})
	require.NoError(t, err)
	assert.Equal(t, invID, aws.ToString(gi.Invalidation.Id))

	li, err := c.ListInvalidationsForDistributionTenant(ctx, &cloudfront.ListInvalidationsForDistributionTenantInput{Id: aws.String(tenantID)})
	require.NoError(t, err)
	require.NotNil(t, li.InvalidationList)

	mc, err := c.GetManagedCertificateDetails(ctx, &cloudfront.GetManagedCertificateDetailsInput{Identifier: aws.String(tenantID)})
	require.NoError(t, err)
	require.NotNil(t, mc.ManagedCertificateDetails)
}

func TestCloudFront_ConnectionGroup(t *testing.T) {
	t.Parallel()
	c := cfClient()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	create, err := c.CreateConnectionGroup(ctx, &cloudfront.CreateConnectionGroupInput{
		Name:    aws.String("sdk-cg-" + time.Now().Format("150405.000")),
		Enabled: aws.Bool(true),
	})
	require.NoError(t, err)
	id := aws.ToString(create.ConnectionGroup.Id)
	require.NotEmpty(t, id)
	etag := aws.ToString(create.ETag)
	endpoint := aws.ToString(create.ConnectionGroup.RoutingEndpoint)
	t.Cleanup(func() {
		bg := context.Background()
		g, gerr := c.GetConnectionGroup(bg, &cloudfront.GetConnectionGroupInput{Identifier: aws.String(id)})
		if gerr == nil {
			_, _ = c.DeleteConnectionGroup(bg, &cloudfront.DeleteConnectionGroupInput{Id: aws.String(id), IfMatch: g.ETag})
		}
	})

	get, err := c.GetConnectionGroup(ctx, &cloudfront.GetConnectionGroupInput{Identifier: aws.String(id)})
	require.NoError(t, err)
	assert.Equal(t, id, aws.ToString(get.ConnectionGroup.Id))

	byEndpoint, err := c.GetConnectionGroupByRoutingEndpoint(ctx, &cloudfront.GetConnectionGroupByRoutingEndpointInput{RoutingEndpoint: aws.String(endpoint)})
	require.NoError(t, err)
	assert.Equal(t, id, aws.ToString(byEndpoint.ConnectionGroup.Id))

	upd, err := c.UpdateConnectionGroup(ctx, &cloudfront.UpdateConnectionGroupInput{
		Id:          aws.String(id),
		IfMatch:     aws.String(etag),
		Ipv6Enabled: aws.Bool(true),
	})
	require.NoError(t, err)
	assert.True(t, aws.ToBool(upd.ConnectionGroup.Ipv6Enabled))

	list, err := c.ListConnectionGroups(ctx, &cloudfront.ListConnectionGroupsInput{})
	require.NoError(t, err)
	found := false
	for _, s := range list.ConnectionGroups {
		if aws.ToString(s.Id) == id {
			found = true
		}
	}
	assert.True(t, found)
}

func TestCloudFront_TrustStore(t *testing.T) {
	t.Parallel()
	c := cfClient()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	create, err := c.CreateTrustStore(ctx, &cloudfront.CreateTrustStoreInput{
		Name: aws.String("sdk-ts-" + time.Now().Format("150405.000")),
		CaCertificatesBundleSource: &cftypes.CaCertificatesBundleSourceMemberCaCertificatesBundleS3Location{
			Value: cftypes.CaCertificatesBundleS3Location{
				Bucket: aws.String("my-bucket"),
				Key:    aws.String("ca-bundle.pem"),
				Region: aws.String("us-east-1"),
			},
		},
	})
	require.NoError(t, err)
	id := aws.ToString(create.TrustStore.Id)
	require.NotEmpty(t, id)
	etag := aws.ToString(create.ETag)
	t.Cleanup(func() {
		bg := context.Background()
		g, gerr := c.GetTrustStore(bg, &cloudfront.GetTrustStoreInput{Identifier: aws.String(id)})
		if gerr == nil {
			_, _ = c.DeleteTrustStore(bg, &cloudfront.DeleteTrustStoreInput{Id: aws.String(id), IfMatch: g.ETag})
		}
	})

	get, err := c.GetTrustStore(ctx, &cloudfront.GetTrustStoreInput{Identifier: aws.String(id)})
	require.NoError(t, err)
	assert.Equal(t, id, aws.ToString(get.TrustStore.Id))

	upd, err := c.UpdateTrustStore(ctx, &cloudfront.UpdateTrustStoreInput{
		Id:      aws.String(id),
		IfMatch: aws.String(etag),
		CaCertificatesBundleSource: &cftypes.CaCertificatesBundleSourceMemberCaCertificatesBundleS3Location{
			Value: cftypes.CaCertificatesBundleS3Location{
				Bucket: aws.String("my-bucket"),
				Key:    aws.String("ca-bundle-2.pem"),
				Region: aws.String("us-east-1"),
			},
		},
	})
	require.NoError(t, err)
	require.NotNil(t, upd.TrustStore)

	list, err := c.ListTrustStores(ctx, &cloudfront.ListTrustStoresInput{})
	require.NoError(t, err)
	found := false
	for _, s := range list.TrustStoreList {
		if aws.ToString(s.Id) == id {
			found = true
		}
	}
	assert.True(t, found)

	distID := cfExtras3MakeReferencingDistribution(t, c, ctx, cftypes.DistributionConfig{
		DefaultCacheBehavior: &cftypes.DefaultCacheBehavior{
			TargetOriginId:       aws.String("o1"),
			ViewerProtocolPolicy: cftypes.ViewerProtocolPolicyHttpsOnly,
			CachePolicyId:        aws.String(cfManagedCachingOptimized),
		},
		ViewerMtlsConfig: &cftypes.ViewerMtlsConfig{
			Mode:             cftypes.ViewerMtlsModeRequired,
			TrustStoreConfig: &cftypes.TrustStoreConfig{TrustStoreId: aws.String(id)},
		},
	})
	byTS, err := c.ListDistributionsByTrustStore(ctx, &cloudfront.ListDistributionsByTrustStoreInput{TrustStoreIdentifier: aws.String(id)})
	require.NoError(t, err)
	require.NotNil(t, byTS.DistributionList)
	var tsIDs []string
	for _, d := range byTS.DistributionList.Items {
		tsIDs = append(tsIDs, aws.ToString(d.Id))
		if aws.ToString(d.Id) == distID {
			require.NotNil(t, d.ViewerMtlsConfig)
			assert.Equal(t, id, aws.ToString(d.ViewerMtlsConfig.TrustStoreConfig.TrustStoreId))
		}
	}
	assert.Equal(t, []string{distID}, tsIDs)

	_, err = c.ListDistributionsByTrustStore(ctx, &cloudfront.ListDistributionsByTrustStoreInput{TrustStoreIdentifier: aws.String("ts-never-created")})
	var notFound *cftypes.EntityNotFound
	require.ErrorAs(t, err, &notFound)
}

func TestCloudFront_ResourcePolicy(t *testing.T) {
	t.Parallel()
	c := cfClient()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	arn := "arn:aws:cloudfront::111122223333:distribution-tenant/DT" + time.Now().Format("150405")
	doc := `{"Version":"2012-10-17","Statement":[]}`

	put, err := c.PutResourcePolicy(ctx, &cloudfront.PutResourcePolicyInput{
		ResourceArn:    aws.String(arn),
		PolicyDocument: aws.String(doc),
	})
	require.NoError(t, err)
	assert.Equal(t, arn, aws.ToString(put.ResourceArn))

	get, err := c.GetResourcePolicy(ctx, &cloudfront.GetResourcePolicyInput{ResourceArn: aws.String(arn)})
	require.NoError(t, err)
	assert.Equal(t, doc, aws.ToString(get.PolicyDocument))

	_, err = c.DeleteResourcePolicy(ctx, &cloudfront.DeleteResourcePolicyInput{ResourceArn: aws.String(arn)})
	require.NoError(t, err)

	_, err = c.GetResourcePolicy(ctx, &cloudfront.GetResourcePolicyInput{ResourceArn: aws.String(arn)})
	require.Error(t, err)
}

func TestCloudFront_DistributionWebACLAndAlias(t *testing.T) {
	t.Parallel()
	c := cfClient()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	id, etag := cfExtras3MakeDistribution(t, c, ctx)

	assoc, err := c.AssociateDistributionWebACL(ctx, &cloudfront.AssociateDistributionWebACLInput{
		Id:        aws.String(id),
		WebACLArn: aws.String("arn:aws:wafv2:us-east-1:111122223333:global/webacl/dist/abc"),
		IfMatch:   aws.String(etag),
	})
	require.NoError(t, err)
	assert.Equal(t, id, aws.ToString(assoc.Id))
	etag = aws.ToString(assoc.ETag)

	disassoc, err := c.DisassociateDistributionWebACL(ctx, &cloudfront.DisassociateDistributionWebACLInput{
		Id:      aws.String(id),
		IfMatch: aws.String(etag),
	})
	require.NoError(t, err)
	assert.Equal(t, id, aws.ToString(disassoc.Id))

	alias := "alias-" + time.Now().Format("150405") + ".example.com"
	_, err = c.AssociateAlias(ctx, &cloudfront.AssociateAliasInput{
		TargetDistributionId: aws.String(id),
		Alias:                aws.String(alias),
	})
	require.NoError(t, err)

	// A second distribution claiming the alias conflicts, and the conflict names
	// the alias and the distribution holding it.
	other, _ := cfExtras3MakeDistribution(t, c, ctx)
	conf, err := c.ListConflictingAliases(ctx, &cloudfront.ListConflictingAliasesInput{
		DistributionId: aws.String(other),
		Alias:          aws.String(alias),
	})
	require.NoError(t, err)
	require.NotNil(t, conf.ConflictingAliasesList)
	require.NotEmpty(t, conf.ConflictingAliasesList.Items,
		"the alias another distribution holds must be reported as conflicting")
	assert.Equal(t, len(conf.ConflictingAliasesList.Items), int(aws.ToInt32(conf.ConflictingAliasesList.Quantity)))
	conflicting := conf.ConflictingAliasesList.Items[0]
	assert.Equal(t, alias, aws.ToString(conflicting.Alias))
	assert.Equal(t, id, aws.ToString(conflicting.DistributionId),
		"the conflict must name the distribution that holds the alias")

	// An alias nobody holds conflicts with nothing.
	free, err := c.ListConflictingAliases(ctx, &cloudfront.ListConflictingAliasesInput{
		DistributionId: aws.String(other),
		Alias:          aws.String("unclaimed-" + alias),
	})
	require.NoError(t, err)
	require.NotNil(t, free.ConflictingAliasesList)
	assert.Empty(t, free.ConflictingAliasesList.Items)

	dc, err := c.ListDomainConflicts(ctx, &cloudfront.ListDomainConflictsInput{
		Domain:                          aws.String(alias),
		DomainControlValidationResource: &cftypes.DistributionResourceId{DistributionId: aws.String(id)},
	})
	require.NoError(t, err)
	require.NotEmpty(t, dc.DomainConflicts, "the domain this distribution holds must be reported")
	assert.Equal(t, alias, aws.ToString(dc.DomainConflicts[0].Domain))

	uda, err := c.UpdateDomainAssociation(ctx, &cloudfront.UpdateDomainAssociationInput{
		Domain:         aws.String(alias),
		TargetResource: &cftypes.DistributionResourceId{DistributionId: aws.String(id)},
	})
	require.NoError(t, err)
	assert.Equal(t, alias, aws.ToString(uda.Domain))

	vdc, err := c.VerifyDnsConfiguration(ctx, &cloudfront.VerifyDnsConfigurationInput{
		Identifier: aws.String(id),
		Domain:     aws.String(alias),
	})
	require.NoError(t, err)
	require.NotNil(t, vdc.DnsConfigurationList)
}

// TestCloudFront_ListDistributionsByResource asserts each ListDistributionsBy*
// projection against the resource the distribution carries and against one it
// does not, so a projection ignoring its filter fails one arm. Each list's
// Quantity matches its items, the wire contract a paginating client reads.
func TestCloudFront_ListDistributionsByResource(t *testing.T) {
	t.Parallel()
	c := cfClient()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	stamp := time.Now().Format("150405.000000000")
	cachePolicy := cfManagedCachingOptimized
	originPolicy := cfManagedCORSS3Origin
	headersPolicy := cfManagedSimpleCORS
	keyGroup := cfCreateKeyGroup(t, ctx, c, "by-resource-"+stamp)
	anycastIPList := "aipl-" + stamp
	webACL := "arn:aws:wafv2:us-east-1:000000000000:global/webacl/sdk-" + stamp + "/1"

	vpcOrigin := "vo_" + strings.ReplaceAll(stamp, ".", "")
	id := cfExtras3MakeReferencingDistribution(t, c, ctx, cftypes.DistributionConfig{
		Origins: &cftypes.Origins{
			Quantity: aws.Int32(1),
			Items: []cftypes.Origin{{
				Id:              aws.String("o1"),
				DomainName:      aws.String("internal-alb.example.com"),
				VpcOriginConfig: &cftypes.VpcOriginConfig{VpcOriginId: aws.String(vpcOrigin)},
			}},
		},
		AnycastIpListId: aws.String(anycastIPList),
		ConnectionMode:  cftypes.ConnectionModeTenantOnly,
		WebACLId:        aws.String(webACL),
		DefaultCacheBehavior: &cftypes.DefaultCacheBehavior{
			TargetOriginId:          aws.String("o1"),
			ViewerProtocolPolicy:    cftypes.ViewerProtocolPolicyAllowAll,
			CachePolicyId:           aws.String(cachePolicy),
			OriginRequestPolicyId:   aws.String(originPolicy),
			ResponseHeadersPolicyId: aws.String(headersPolicy),
			TrustedKeyGroups: &cftypes.TrustedKeyGroups{
				Enabled:  aws.Bool(true),
				Quantity: aws.Int32(1),
				Items:    []string{keyGroup},
			},
		},
	})

	idsOf := func(list *cftypes.DistributionIdList) []string {
		require.NotNil(t, list)
		require.Equal(t, len(list.Items), int(aws.ToInt32(list.Quantity)),
			"Quantity must count the identifiers returned")
		return list.Items
	}
	summariesOf := func(list *cftypes.DistributionList) []string {
		require.NotNil(t, list)
		require.Equal(t, len(list.Items), int(aws.ToInt32(list.Quantity)),
			"Quantity must count the distributions returned")
		ids := make([]string, 0, len(list.Items))
		for _, item := range list.Items {
			ids = append(ids, aws.ToString(item.Id))
		}
		return ids
	}

	byCache, err := c.ListDistributionsByCachePolicyId(ctx, &cloudfront.ListDistributionsByCachePolicyIdInput{CachePolicyId: aws.String(cachePolicy)})
	require.NoError(t, err)
	assert.Contains(t, idsOf(byCache.DistributionIdList), id)
	byOtherCache, err := c.ListDistributionsByCachePolicyId(ctx, &cloudfront.ListDistributionsByCachePolicyIdInput{CachePolicyId: aws.String("cp-other-" + stamp)})
	require.NoError(t, err)
	assert.NotContains(t, idsOf(byOtherCache.DistributionIdList), id)

	byOrigin, err := c.ListDistributionsByOriginRequestPolicyId(ctx, &cloudfront.ListDistributionsByOriginRequestPolicyIdInput{OriginRequestPolicyId: aws.String(originPolicy)})
	require.NoError(t, err)
	assert.Contains(t, idsOf(byOrigin.DistributionIdList), id)
	byOtherOrigin, err := c.ListDistributionsByOriginRequestPolicyId(ctx, &cloudfront.ListDistributionsByOriginRequestPolicyIdInput{OriginRequestPolicyId: aws.String("orp-other-" + stamp)})
	require.NoError(t, err)
	assert.NotContains(t, idsOf(byOtherOrigin.DistributionIdList), id)

	byResp, err := c.ListDistributionsByResponseHeadersPolicyId(ctx, &cloudfront.ListDistributionsByResponseHeadersPolicyIdInput{ResponseHeadersPolicyId: aws.String(headersPolicy)})
	require.NoError(t, err)
	assert.Contains(t, idsOf(byResp.DistributionIdList), id)
	byOtherResp, err := c.ListDistributionsByResponseHeadersPolicyId(ctx, &cloudfront.ListDistributionsByResponseHeadersPolicyIdInput{ResponseHeadersPolicyId: aws.String("rhp-other-" + stamp)})
	require.NoError(t, err)
	assert.NotContains(t, idsOf(byOtherResp.DistributionIdList), id)

	byKG, err := c.ListDistributionsByKeyGroup(ctx, &cloudfront.ListDistributionsByKeyGroupInput{KeyGroupId: aws.String(keyGroup)})
	require.NoError(t, err)
	assert.Contains(t, idsOf(byKG.DistributionIdList), id)
	byOtherKG, err := c.ListDistributionsByKeyGroup(ctx, &cloudfront.ListDistributionsByKeyGroupInput{KeyGroupId: aws.String("kg-other-" + stamp)})
	require.NoError(t, err)
	assert.NotContains(t, idsOf(byOtherKG.DistributionIdList), id)

	byAnycast, err := c.ListDistributionsByAnycastIpListId(ctx, &cloudfront.ListDistributionsByAnycastIpListIdInput{AnycastIpListId: aws.String(anycastIPList)})
	require.NoError(t, err)
	assert.Contains(t, summariesOf(byAnycast.DistributionList), id)
	byOtherAnycast, err := c.ListDistributionsByAnycastIpListId(ctx, &cloudfront.ListDistributionsByAnycastIpListIdInput{AnycastIpListId: aws.String("aipl-other-" + stamp)})
	require.NoError(t, err)
	assert.NotContains(t, summariesOf(byOtherAnycast.DistributionList), id)

	byWebACL, err := c.ListDistributionsByWebACLId(ctx, &cloudfront.ListDistributionsByWebACLIdInput{WebACLId: aws.String(webACL)})
	require.NoError(t, err)
	assert.Contains(t, summariesOf(byWebACL.DistributionList), id)
	byOtherWebACL, err := c.ListDistributionsByWebACLId(ctx, &cloudfront.ListDistributionsByWebACLIdInput{WebACLId: aws.String(webACL + "-other")})
	require.NoError(t, err)
	assert.NotContains(t, summariesOf(byOtherWebACL.DistributionList), id)

	// The distribution is tenant-only, so it appears under that mode and not under
	// direct.
	byTenantOnly, err := c.ListDistributionsByConnectionMode(ctx, &cloudfront.ListDistributionsByConnectionModeInput{ConnectionMode: cftypes.ConnectionModeTenantOnly})
	require.NoError(t, err)
	assert.Contains(t, summariesOf(byTenantOnly.DistributionList), id)
	byDirect, err := c.ListDistributionsByConnectionMode(ctx, &cloudfront.ListDistributionsByConnectionModeInput{ConnectionMode: cftypes.ConnectionModeDirect})
	require.NoError(t, err)
	assert.NotContains(t, summariesOf(byDirect.DistributionList), id)

	byVpc, err := c.ListDistributionsByVpcOriginId(ctx, &cloudfront.ListDistributionsByVpcOriginIdInput{VpcOriginId: aws.String(vpcOrigin)})
	require.NoError(t, err)
	assert.Contains(t, idsOf(byVpc.DistributionIdList), id)
	byOtherVpc, err := c.ListDistributionsByVpcOriginId(ctx, &cloudfront.ListDistributionsByVpcOriginIdInput{VpcOriginId: aws.String(vpcOrigin + "x")})
	require.NoError(t, err)
	assert.NotContains(t, idsOf(byOtherVpc.DistributionIdList), id)

	// It names no real-time log configuration and owns no other account's
	// resource, so neither projects it.

	byRTL, err := c.ListDistributionsByRealtimeLogConfig(ctx, &cloudfront.ListDistributionsByRealtimeLogConfigInput{RealtimeLogConfigName: aws.String("rtl-" + stamp)})
	require.NoError(t, err)
	assert.NotContains(t, summariesOf(byRTL.DistributionList), id)

	byOwned, err := c.ListDistributionsByOwnedResource(ctx, &cloudfront.ListDistributionsByOwnedResourceInput{ResourceArn: aws.String("arn:aws:wafv2:us-east-1:111122223333:global/webacl/x/y")})
	require.NoError(t, err)
	require.NotNil(t, byOwned.DistributionList)
	assert.Equal(t, len(byOwned.DistributionList.Items), int(aws.ToInt32(byOwned.DistributionList.Quantity)))
	for _, owner := range byOwned.DistributionList.Items {
		assert.NotEqual(t, id, aws.ToString(owner.DistributionId))
	}
}

// The AWS managed policies every account holds.
const (
	cfManagedCachingOptimized = "658327ea-f89d-4fab-a63d-7e88639e58f6"
	cfManagedCORSS3Origin     = "88a5eaf4-2fd4-4709-b370-b4c650ea3fcf"
	cfManagedSimpleCORS       = "60669652-455b-4ae9-85a4-c4c02393f86c"
)

// cfCreateKeyGroup creates a key group over a new public key and removes both
// when the test ends.
func cfCreateKeyGroup(t *testing.T, ctx context.Context, c *cloudfront.Client, name string) string {
	t.Helper()
	pk, err := c.CreatePublicKey(ctx, &cloudfront.CreatePublicKeyInput{PublicKeyConfig: &cftypes.PublicKeyConfig{
		CallerReference: aws.String(name), Name: aws.String(name), EncodedKey: aws.String(cfTestPublicKeyPEM),
	}})
	require.NoError(t, err)
	kg, err := c.CreateKeyGroup(ctx, &cloudfront.CreateKeyGroupInput{KeyGroupConfig: &cftypes.KeyGroupConfig{
		Name: aws.String(name), Items: []string{aws.ToString(pk.PublicKey.Id)},
	}})
	require.NoError(t, err)
	t.Cleanup(func() {
		bg := context.Background()
		if g, err := c.GetKeyGroup(bg, &cloudfront.GetKeyGroupInput{Id: kg.KeyGroup.Id}); err == nil {
			_, _ = c.DeleteKeyGroup(bg, &cloudfront.DeleteKeyGroupInput{Id: kg.KeyGroup.Id, IfMatch: g.ETag})
		}
		if g, err := c.GetPublicKey(bg, &cloudfront.GetPublicKeyInput{Id: pk.PublicKey.Id}); err == nil {
			_, _ = c.DeletePublicKey(bg, &cloudfront.DeletePublicKeyInput{Id: pk.PublicKey.Id, IfMatch: g.ETag})
		}
	})
	return aws.ToString(kg.KeyGroup.Id)
}

// cfExtras3MakeReferencingDistribution creates a distribution carrying the
// caller's references over the minimal origin and returns its id.
func cfExtras3MakeReferencingDistribution(t *testing.T, c *cloudfront.Client, ctx context.Context, overrides cftypes.DistributionConfig) string {
	t.Helper()
	config := &cftypes.DistributionConfig{
		CallerReference:               aws.String(cfExtras3Caller()),
		Comment:                       aws.String("sdk extras3 by-resource"),
		Enabled:                       aws.Bool(true),
		ViewerMtlsConfig:              overrides.ViewerMtlsConfig,
		ConnectionFunctionAssociation: overrides.ConnectionFunctionAssociation,
		Origins: &cftypes.Origins{
			Quantity: aws.Int32(1),
			Items: []cftypes.Origin{{
				Id:         aws.String("o1"),
				DomainName: aws.String("example.com"),
				CustomOriginConfig: &cftypes.CustomOriginConfig{
					HTTPPort:             aws.Int32(80),
					HTTPSPort:            aws.Int32(443),
					OriginProtocolPolicy: cftypes.OriginProtocolPolicyHttpOnly,
					OriginSslProtocols: &cftypes.OriginSslProtocols{
						Quantity: aws.Int32(1),
						Items:    []cftypes.SslProtocol{cftypes.SslProtocolTLSv12},
					},
				},
			}},
		},
		DefaultCacheBehavior: overrides.DefaultCacheBehavior,
		AnycastIpListId:      overrides.AnycastIpListId,
		ConnectionMode:       overrides.ConnectionMode,
		WebACLId:             overrides.WebACLId,
		ViewerCertificate:    &cftypes.ViewerCertificate{CloudFrontDefaultCertificate: aws.Bool(true)},
		Restrictions: &cftypes.Restrictions{
			GeoRestriction: &cftypes.GeoRestriction{RestrictionType: cftypes.GeoRestrictionTypeNone, Quantity: aws.Int32(0)},
		},
	}
	if overrides.Origins != nil {
		config.Origins = overrides.Origins
	}
	out, err := c.CreateDistribution(ctx, &cloudfront.CreateDistributionInput{DistributionConfig: config})
	require.NoError(t, err)
	id := aws.ToString(out.Distribution.Id)
	require.NotEmpty(t, id)
	t.Cleanup(func() {
		bg := context.Background()
		g, gerr := c.GetDistribution(bg, &cloudfront.GetDistributionInput{Id: aws.String(id)})
		if gerr != nil {
			return
		}
		cfg := *g.Distribution.DistributionConfig
		cfg.Enabled = aws.Bool(false)
		u, uerr := c.UpdateDistribution(bg, &cloudfront.UpdateDistributionInput{Id: aws.String(id), IfMatch: g.ETag, DistributionConfig: &cfg})
		if uerr == nil {
			_, _ = c.DeleteDistribution(bg, &cloudfront.DeleteDistributionInput{Id: aws.String(id), IfMatch: u.ETag})
		}
	})
	return id
}

func TestCloudFront_UpdateAnycastIpList(t *testing.T) {
	t.Parallel()
	c := cfClient()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	create, err := c.CreateAnycastIpList(ctx, &cloudfront.CreateAnycastIpListInput{
		Name:    aws.String("sdk-aipl-" + time.Now().Format("150405.000")),
		IpCount: aws.Int32(2),
	})
	require.NoError(t, err)
	id := aws.ToString(create.AnycastIpList.Id)
	require.NotEmpty(t, id)
	etag := aws.ToString(create.ETag)
	t.Cleanup(func() {
		bg := context.Background()
		g, gerr := c.GetAnycastIpList(bg, &cloudfront.GetAnycastIpListInput{Id: aws.String(id)})
		if gerr == nil {
			_, _ = c.DeleteAnycastIpList(bg, &cloudfront.DeleteAnycastIpListInput{Id: aws.String(id), IfMatch: g.ETag})
		}
	})

	require.NotNil(t, create.AnycastIpList)
	assert.Len(t, create.AnycastIpList.AnycastIps, 2, "IpCount addresses are allocated")

	// The update carries a change, so an update that echoed the stored list fails
	// both the response and the later read.
	upd, err := c.UpdateAnycastIpList(ctx, &cloudfront.UpdateAnycastIpListInput{
		Id:            aws.String(id),
		IfMatch:       aws.String(etag),
		IpAddressType: cftypes.IpAddressTypeDualStack,
	})
	require.NoError(t, err)
	assert.Equal(t, id, aws.ToString(upd.AnycastIpList.Id))
	assert.Equal(t, cftypes.IpAddressTypeDualStack, upd.AnycastIpList.IpAddressType)
	assert.NotEqual(t, etag, aws.ToString(upd.ETag), "an update issues a new entity tag")

	reread, err := c.GetAnycastIpList(ctx, &cloudfront.GetAnycastIpListInput{Id: aws.String(id)})
	require.NoError(t, err)
	assert.Equal(t, cftypes.IpAddressTypeDualStack, reread.AnycastIpList.IpAddressType,
		"the change must be what a later read returns")

	// A stale entity tag is refused.
	_, err = c.UpdateAnycastIpList(ctx, &cloudfront.UpdateAnycastIpListInput{
		Id:            aws.String(id),
		IfMatch:       aws.String(etag),
		IpAddressType: cftypes.IpAddressTypeIpv4,
	})
	assert.Equal(t, "PreconditionFailed", errCode(t, err))
}
