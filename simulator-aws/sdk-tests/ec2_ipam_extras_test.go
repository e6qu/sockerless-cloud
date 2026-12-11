package aws_sdk_test

import (
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ipamExtrasFixtureIpam creates an IPAM and returns its ID and its private
// default scope; the policy, prefix-list resolver and external token families
// hang off it.
func ipamExtrasFixtureIpam(t *testing.T, c *ec2.Client) (ipamID, scopeID string) {
	t.Helper()
	created, err := c.CreateIpam(ctx, &ec2.CreateIpamInput{
		Description: aws.String("ipam-extras"),
		OperatingRegions: []types.AddIpamOperatingRegion{
			{RegionName: aws.String("us-east-1")},
		},
	})
	require.NoError(t, err)
	ipamID = aws.ToString(created.Ipam.IpamId)
	scopeID = aws.ToString(created.Ipam.PrivateDefaultScopeId)
	require.NotEmpty(t, ipamID)
	t.Cleanup(func() { _, _ = c.DeleteIpam(ctx, &ec2.DeleteIpamInput{IpamId: aws.String(ipamID)}) })
	return ipamID, scopeID
}

func TestEC2_IpamPolicyLifecycleSDK(t *testing.T) {
	t.Parallel()
	c := ec2Client()
	ipamID, _ := ipamExtrasFixtureIpam(t, c)

	pool := ipamExtrasFixturePool(t, c, ipamID)

	created, err := c.CreateIpamPolicy(ctx, &ec2.CreateIpamPolicyInput{
		IpamId: aws.String(ipamID),
		TagSpecifications: []types.TagSpecification{{
			ResourceType: types.ResourceTypeIpamPolicy,
			Tags:         []types.Tag{{Key: aws.String("Name"), Value: aws.String("policy-a")}},
		}},
	})
	require.NoError(t, err)
	require.NotNil(t, created.IpamPolicy)
	policyID := aws.ToString(created.IpamPolicy.IpamPolicyId)
	require.NotEmpty(t, policyID)
	assert.Equal(t, ipamID, aws.ToString(created.IpamPolicy.IpamId))
	assert.NotEmpty(t, aws.ToString(created.IpamPolicy.IpamPolicyArn))
	assert.Equal(t, types.IpamPolicyStateCreateComplete, created.IpamPolicy.State)
	t.Cleanup(func() {
		_, _ = c.DeleteIpamPolicy(ctx, &ec2.DeleteIpamPolicyInput{IpamPolicyId: aws.String(policyID)})
	})

	desc, err := c.DescribeIpamPolicies(ctx, &ec2.DescribeIpamPoliciesInput{
		IpamPolicyIds: []string{policyID},
	})
	require.NoError(t, err)
	require.Len(t, desc.IpamPolicies, 1)
	assert.Equal(t, policyID, aws.ToString(desc.IpamPolicies[0].IpamPolicyId))
	var nameTag string
	for _, tg := range desc.IpamPolicies[0].Tags {
		if aws.ToString(tg.Key) == "Name" {
			nameTag = aws.ToString(tg.Value)
		}
	}
	assert.Equal(t, "policy-a", nameTag)

	mod, err := c.ModifyIpamPolicyAllocationRules(ctx, &ec2.ModifyIpamPolicyAllocationRulesInput{
		IpamPolicyId: aws.String(policyID),
		Locale:       aws.String("us-east-1"),
		ResourceType: types.IpamPolicyResourceTypeEip,
		AllocationRules: []types.IpamPolicyAllocationRuleRequest{
			{SourceIpamPoolId: aws.String(pool)},
		},
	})
	require.NoError(t, err)
	require.NotNil(t, mod.IpamPolicyDocument)
	require.Len(t, mod.IpamPolicyDocument.AllocationRules, 1)
	assert.Equal(t, pool, aws.ToString(mod.IpamPolicyDocument.AllocationRules[0].SourceIpamPoolId))

	rules, err := c.GetIpamPolicyAllocationRules(ctx, &ec2.GetIpamPolicyAllocationRulesInput{
		IpamPolicyId: aws.String(policyID),
	})
	require.NoError(t, err)
	require.Len(t, rules.IpamPolicyDocuments, 1)
	require.Len(t, rules.IpamPolicyDocuments[0].AllocationRules, 1)
	assert.Equal(t, pool, aws.ToString(rules.IpamPolicyDocuments[0].AllocationRules[0].SourceIpamPoolId))
	assert.Equal(t, "us-east-1", aws.ToString(rules.IpamPolicyDocuments[0].Locale))

	en, err := c.EnableIpamPolicy(ctx, &ec2.EnableIpamPolicyInput{IpamPolicyId: aws.String(policyID)})
	require.NoError(t, err)
	assert.Equal(t, policyID, aws.ToString(en.IpamPolicyId))

	got, err := c.GetEnabledIpamPolicy(ctx, &ec2.GetEnabledIpamPolicyInput{})
	require.NoError(t, err)
	assert.True(t, aws.ToBool(got.IpamPolicyEnabled))
	assert.Equal(t, policyID, aws.ToString(got.IpamPolicyId))
	assert.Equal(t, types.IpamPolicyManagedByAccount, got.ManagedBy)

	dis, err := c.DisableIpamPolicy(ctx, &ec2.DisableIpamPolicyInput{IpamPolicyId: aws.String(policyID)})
	require.NoError(t, err)
	assert.True(t, aws.ToBool(dis.Return))

	gotOff, err := c.GetEnabledIpamPolicy(ctx, &ec2.GetEnabledIpamPolicyInput{})
	require.NoError(t, err)
	assert.False(t, aws.ToBool(gotOff.IpamPolicyEnabled))

	// An account-managed policy has no organization targets.
	orgs, err := c.GetIpamPolicyOrganizationTargets(ctx, &ec2.GetIpamPolicyOrganizationTargetsInput{
		IpamPolicyId: aws.String(policyID),
	})
	require.NoError(t, err)
	assert.Empty(t, orgs.OrganizationTargets)
}

// ipamExtrasFixturePool provisions a small pool under the IPAM's private default
// scope for the allocation tests to reference.
func ipamExtrasFixturePool(t *testing.T, c *ec2.Client, ipamID string) string {
	t.Helper()
	ipam, err := c.DescribeIpams(ctx, &ec2.DescribeIpamsInput{IpamIds: []string{ipamID}})
	require.NoError(t, err)
	require.Len(t, ipam.Ipams, 1)
	scopeID := aws.ToString(ipam.Ipams[0].PrivateDefaultScopeId)
	pool, err := c.CreateIpamPool(ctx, &ec2.CreateIpamPoolInput{
		IpamScopeId:   aws.String(scopeID),
		AddressFamily: types.AddressFamilyIpv4,
	})
	require.NoError(t, err)
	poolID := aws.ToString(pool.IpamPool.IpamPoolId)
	require.NotEmpty(t, poolID)
	t.Cleanup(func() { _, _ = c.DeleteIpamPool(ctx, &ec2.DeleteIpamPoolInput{IpamPoolId: aws.String(poolID)}) })
	return poolID
}

func TestEC2_IpamByoasnLifecycleSDK(t *testing.T) {
	t.Parallel()
	c := ec2Client()
	ipamID, _ := ipamExtrasFixtureIpam(t, c)

	const asn = "64512"
	prov, err := c.ProvisionIpamByoasn(ctx, &ec2.ProvisionIpamByoasnInput{
		IpamId: aws.String(ipamID),
		Asn:    aws.String(asn),
		AsnAuthorizationContext: &types.AsnAuthorizationContext{
			Message:   aws.String("authorize-asn"),
			Signature: aws.String("c2lnbmF0dXJl"),
		},
	})
	require.NoError(t, err)
	require.NotNil(t, prov.Byoasn)
	assert.Equal(t, asn, aws.ToString(prov.Byoasn.Asn))
	assert.Equal(t, ipamID, aws.ToString(prov.Byoasn.IpamId))
	t.Cleanup(func() {
		_, _ = c.DeprovisionIpamByoasn(ctx, &ec2.DeprovisionIpamByoasnInput{
			IpamId: aws.String(ipamID),
			Asn:    aws.String(asn),
		})
	})

	desc, err := c.DescribeIpamByoasn(ctx, &ec2.DescribeIpamByoasnInput{})
	require.NoError(t, err)
	var seen bool
	for _, b := range desc.Byoasns {
		if aws.ToString(b.Asn) == asn {
			seen = true
			assert.Equal(t, ipamID, aws.ToString(b.IpamId))
		}
	}
	assert.True(t, seen, "provisioned ASN should be in DescribeIpamByoasn")

	assoc, err := c.AssociateIpamByoasn(ctx, &ec2.AssociateIpamByoasnInput{
		Asn:  aws.String(asn),
		Cidr: aws.String("192.0.2.0/24"),
	})
	require.NoError(t, err)
	require.NotNil(t, assoc.AsnAssociation)
	assert.Equal(t, asn, aws.ToString(assoc.AsnAssociation.Asn))
	assert.Equal(t, "192.0.2.0/24", aws.ToString(assoc.AsnAssociation.Cidr))

	disassoc, err := c.DisassociateIpamByoasn(ctx, &ec2.DisassociateIpamByoasnInput{
		Asn:  aws.String(asn),
		Cidr: aws.String("192.0.2.0/24"),
	})
	require.NoError(t, err)
	require.NotNil(t, disassoc.AsnAssociation)
	assert.Equal(t, asn, aws.ToString(disassoc.AsnAssociation.Asn))
}

// ipamPublicFixturePool creates an IPAM and a BYOIP pool in its public scope.
func ipamPublicFixturePool(t *testing.T, c *ec2.Client, source types.IpamPoolPublicIpSource) (poolID, ownerID string) {
	t.Helper()
	ipamID, _ := ipamExtrasFixtureIpam(t, c)
	ipam, err := c.DescribeIpams(ctx, &ec2.DescribeIpamsInput{IpamIds: []string{ipamID}})
	require.NoError(t, err)
	require.Len(t, ipam.Ipams, 1)
	pool, err := c.CreateIpamPool(ctx, &ec2.CreateIpamPoolInput{
		IpamScopeId:    ipam.Ipams[0].PublicDefaultScopeId,
		AddressFamily:  types.AddressFamilyIpv4,
		Locale:         aws.String("us-east-1"),
		AwsService:     types.IpamPoolAwsServiceEc2,
		PublicIpSource: source,
	})
	require.NoError(t, err)
	poolID = aws.ToString(pool.IpamPool.IpamPoolId)
	t.Cleanup(func() { _, _ = c.DeleteIpamPool(ctx, &ec2.DeleteIpamPoolInput{IpamPoolId: aws.String(poolID)}) })
	return poolID, aws.ToString(pool.IpamPool.OwnerId)
}

// TestEC2_MoveByoipCidrToIpamSDK expects a moved BYOIP CIDR to land in the
// IPAM pool as allocated to the public IPv4 pool that holds its addresses.
func TestEC2_MoveByoipCidrToIpamSDK(t *testing.T) {
	t.Parallel()
	c := ec2Client()
	const cidr = "198.51.100.0/24"
	_, err := c.ProvisionByoipCidr(ctx, &ec2.ProvisionByoipCidrInput{Cidr: aws.String(cidr)})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = c.DeprovisionByoipCidr(ctx, &ec2.DeprovisionByoipCidrInput{Cidr: aws.String(cidr)}) })
	publicPool := publicIpv4PoolHolding(t, c, "198.51.100.0")

	poolID, owner := ipamPublicFixturePool(t, c, types.IpamPoolPublicIpSourceByoip)
	move := &ec2.MoveByoipCidrToIpamInput{Cidr: aws.String(cidr), IpamPoolId: aws.String(poolID), IpamPoolOwner: aws.String(owner)}
	moved, err := c.MoveByoipCidrToIpam(ctx, move)
	require.NoError(t, err)
	assert.Equal(t, cidr, aws.ToString(moved.ByoipCidr.Cidr))
	assert.Equal(t, types.ByoipCidrState("pending-transfer"), moved.ByoipCidr.State)
	again, err := c.MoveByoipCidrToIpam(ctx, move)
	require.NoError(t, err)
	assert.Equal(t, types.ByoipCidrState("complete-transfer"), again.ByoipCidr.State)

	cidrs, err := c.GetIpamPoolCidrs(ctx, &ec2.GetIpamPoolCidrsInput{IpamPoolId: aws.String(poolID)})
	require.NoError(t, err)
	require.Len(t, cidrs.IpamPoolCidrs, 1)
	assert.Equal(t, cidr, aws.ToString(cidrs.IpamPoolCidrs[0].Cidr))
	allocs, err := c.GetIpamPoolAllocations(ctx, &ec2.GetIpamPoolAllocationsInput{IpamPoolId: aws.String(poolID)})
	require.NoError(t, err)
	require.Len(t, allocs.IpamPoolAllocations, 1)
	a := allocs.IpamPoolAllocations[0]
	assert.Equal(t, cidr, aws.ToString(a.Cidr))
	assert.Equal(t, types.IpamPoolAllocationResourceTypeEc2PublicIpv4Pool, a.ResourceType)
	assert.Equal(t, publicPool, aws.ToString(a.ResourceId))

	_, err = c.MoveByoipCidrToIpam(ctx, &ec2.MoveByoipCidrToIpamInput{
		Cidr: aws.String("192.0.2.0/24"), IpamPoolId: aws.String(poolID), IpamPoolOwner: aws.String(owner)})
	require.Error(t, err, "a CIDR the account has not brought cannot move")
}

// publicIpv4PoolHolding is the public IPv4 pool whose range starts at first.
func publicIpv4PoolHolding(t *testing.T, c *ec2.Client, first string) string {
	t.Helper()
	pools, err := c.DescribePublicIpv4Pools(ctx, &ec2.DescribePublicIpv4PoolsInput{})
	require.NoError(t, err)
	for _, p := range pools.PublicIpv4Pools {
		for _, rng := range p.PoolAddressRanges {
			if aws.ToString(rng.FirstAddress) == first {
				return aws.ToString(p.PoolId)
			}
		}
	}
	require.Failf(t, "no public IPv4 pool", "no pool holds a range starting at %s", first)
	return ""
}

func TestEC2_IpamPrefixListResolverLifecycleSDK(t *testing.T) {
	t.Parallel()
	c := ec2Client()
	ipamID, _ := ipamExtrasFixtureIpam(t, c)

	created, err := c.CreateIpamPrefixListResolver(ctx, &ec2.CreateIpamPrefixListResolverInput{
		IpamId:        aws.String(ipamID),
		Description:   aws.String("resolver-a"),
		AddressFamily: types.AddressFamilyIpv4,
		Rules: []types.IpamPrefixListResolverRuleRequest{
			{
				RuleType:   types.IpamPrefixListResolverRuleTypeStaticCidr,
				StaticCidr: aws.String("10.0.0.0/16"),
			},
		},
	})
	require.NoError(t, err)
	require.NotNil(t, created.IpamPrefixListResolver)
	resolverID := aws.ToString(created.IpamPrefixListResolver.IpamPrefixListResolverId)
	require.NotEmpty(t, resolverID)
	assert.Equal(t, "resolver-a", aws.ToString(created.IpamPrefixListResolver.Description))
	assert.Equal(t, types.IpamPrefixListResolverStateCreateComplete, created.IpamPrefixListResolver.State)
	t.Cleanup(func() {
		_, _ = c.DeleteIpamPrefixListResolver(ctx, &ec2.DeleteIpamPrefixListResolverInput{
			IpamPrefixListResolverId: aws.String(resolverID),
		})
	})

	desc, err := c.DescribeIpamPrefixListResolvers(ctx, &ec2.DescribeIpamPrefixListResolversInput{
		IpamPrefixListResolverIds: []string{resolverID},
	})
	require.NoError(t, err)
	require.Len(t, desc.IpamPrefixListResolvers, 1)
	assert.Equal(t, resolverID, aws.ToString(desc.IpamPrefixListResolvers[0].IpamPrefixListResolverId))

	mod, err := c.ModifyIpamPrefixListResolver(ctx, &ec2.ModifyIpamPrefixListResolverInput{
		IpamPrefixListResolverId: aws.String(resolverID),
		Description:              aws.String("resolver-a-updated"),
	})
	require.NoError(t, err)
	assert.Equal(t, "resolver-a-updated", aws.ToString(mod.IpamPrefixListResolver.Description))

	rules, err := c.GetIpamPrefixListResolverRules(ctx, &ec2.GetIpamPrefixListResolverRulesInput{
		IpamPrefixListResolverId: aws.String(resolverID),
	})
	require.NoError(t, err)
	require.Len(t, rules.Rules, 1)
	assert.Equal(t, "10.0.0.0/16", aws.ToString(rules.Rules[0].StaticCidr))

	versions, err := c.GetIpamPrefixListResolverVersions(ctx, &ec2.GetIpamPrefixListResolverVersionsInput{
		IpamPrefixListResolverId: aws.String(resolverID),
	})
	require.NoError(t, err)
	require.Len(t, versions.IpamPrefixListResolverVersions, 1)
	assert.Equal(t, int64(1), aws.ToInt64(versions.IpamPrefixListResolverVersions[0].Version))

	entries, err := c.GetIpamPrefixListResolverVersionEntries(ctx, &ec2.GetIpamPrefixListResolverVersionEntriesInput{
		IpamPrefixListResolverId:      aws.String(resolverID),
		IpamPrefixListResolverVersion: aws.Int64(1),
	})
	require.NoError(t, err)
	require.Len(t, entries.Entries, 1)
	assert.Equal(t, "10.0.0.0/16", aws.ToString(entries.Entries[0].Cidr))

	tgt, err := c.CreateIpamPrefixListResolverTarget(ctx, &ec2.CreateIpamPrefixListResolverTargetInput{
		IpamPrefixListResolverId: aws.String(resolverID),
		PrefixListId:             aws.String("pl-0123456789abcdef0"),
		PrefixListRegion:         aws.String("us-east-1"),
		TrackLatestVersion:       aws.Bool(true),
	})
	require.NoError(t, err)
	require.NotNil(t, tgt.IpamPrefixListResolverTarget)
	targetID := aws.ToString(tgt.IpamPrefixListResolverTarget.IpamPrefixListResolverTargetId)
	require.NotEmpty(t, targetID)
	assert.Equal(t, "pl-0123456789abcdef0", aws.ToString(tgt.IpamPrefixListResolverTarget.PrefixListId))
	assert.True(t, aws.ToBool(tgt.IpamPrefixListResolverTarget.TrackLatestVersion))
	t.Cleanup(func() {
		_, _ = c.DeleteIpamPrefixListResolverTarget(ctx, &ec2.DeleteIpamPrefixListResolverTargetInput{
			IpamPrefixListResolverTargetId: aws.String(targetID),
		})
	})

	descTgts, err := c.DescribeIpamPrefixListResolverTargets(ctx, &ec2.DescribeIpamPrefixListResolverTargetsInput{
		IpamPrefixListResolverId: aws.String(resolverID),
	})
	require.NoError(t, err)
	require.Len(t, descTgts.IpamPrefixListResolverTargets, 1)
	assert.Equal(t, targetID, aws.ToString(descTgts.IpamPrefixListResolverTargets[0].IpamPrefixListResolverTargetId))

	modTgt, err := c.ModifyIpamPrefixListResolverTarget(ctx, &ec2.ModifyIpamPrefixListResolverTargetInput{
		IpamPrefixListResolverTargetId: aws.String(targetID),
		DesiredVersion:                 aws.Int64(2),
		TrackLatestVersion:             aws.Bool(false),
	})
	require.NoError(t, err)
	assert.Equal(t, int64(2), aws.ToInt64(modTgt.IpamPrefixListResolverTarget.DesiredVersion))
	assert.False(t, aws.ToBool(modTgt.IpamPrefixListResolverTarget.TrackLatestVersion))
}

func TestEC2_IpamExternalResourceVerificationTokenSDK(t *testing.T) {
	t.Parallel()
	c := ec2Client()
	ipamID, _ := ipamExtrasFixtureIpam(t, c)

	created, err := c.CreateIpamExternalResourceVerificationToken(ctx, &ec2.CreateIpamExternalResourceVerificationTokenInput{
		IpamId: aws.String(ipamID),
		TagSpecifications: []types.TagSpecification{{
			ResourceType: types.ResourceTypeIpamExternalResourceVerificationToken,
			Tags:         []types.Tag{{Key: aws.String("Name"), Value: aws.String("token-a")}},
		}},
	})
	require.NoError(t, err)
	require.NotNil(t, created.IpamExternalResourceVerificationToken)
	tokenID := aws.ToString(created.IpamExternalResourceVerificationToken.IpamExternalResourceVerificationTokenId)
	require.NotEmpty(t, tokenID)
	assert.NotEmpty(t, aws.ToString(created.IpamExternalResourceVerificationToken.TokenValue))
	assert.Equal(t, types.TokenStateValid, created.IpamExternalResourceVerificationToken.Status)
	t.Cleanup(func() {
		_, _ = c.DeleteIpamExternalResourceVerificationToken(ctx, &ec2.DeleteIpamExternalResourceVerificationTokenInput{
			IpamExternalResourceVerificationTokenId: aws.String(tokenID),
		})
	})

	desc, err := c.DescribeIpamExternalResourceVerificationTokens(ctx, &ec2.DescribeIpamExternalResourceVerificationTokensInput{
		IpamExternalResourceVerificationTokenIds: []string{tokenID},
	})
	require.NoError(t, err)
	require.Len(t, desc.IpamExternalResourceVerificationTokens, 1)
	assert.Equal(t, ipamID, aws.ToString(desc.IpamExternalResourceVerificationTokens[0].IpamId))
}

// TestEC2_IpamDiscoveredResourcesSDK expects the read-only discovery probes to
// return empty sets: nothing discovers across accounts.
func TestEC2_IpamDiscoveredResourcesSDK(t *testing.T) {
	t.Parallel()
	c := ec2Client()
	ipamID, _ := ipamExtrasFixtureIpam(t, c)
	desc, err := c.DescribeIpams(ctx, &ec2.DescribeIpamsInput{IpamIds: []string{ipamID}})
	require.NoError(t, err)
	require.Len(t, desc.Ipams, 1)
	discoID := aws.ToString(desc.Ipams[0].DefaultResourceDiscoveryId)
	require.NotEmpty(t, discoID)

	accts, err := c.GetIpamDiscoveredAccounts(ctx, &ec2.GetIpamDiscoveredAccountsInput{
		IpamResourceDiscoveryId: aws.String(discoID),
		DiscoveryRegion:         aws.String("us-east-1"),
	})
	require.NoError(t, err)
	assert.Empty(t, accts.IpamDiscoveredAccounts)

	addrs, err := c.GetIpamDiscoveredPublicAddresses(ctx, &ec2.GetIpamDiscoveredPublicAddressesInput{
		IpamResourceDiscoveryId: aws.String(discoID),
		AddressRegion:           aws.String("us-east-1"),
	})
	require.NoError(t, err)
	assert.Empty(t, addrs.IpamDiscoveredPublicAddresses)

	cidrs, err := c.GetIpamDiscoveredResourceCidrs(ctx, &ec2.GetIpamDiscoveredResourceCidrsInput{
		IpamResourceDiscoveryId: aws.String(discoID),
		ResourceRegion:          aws.String("us-east-1"),
	})
	require.NoError(t, err)
	assert.Empty(t, cidrs.IpamDiscoveredResourceCidrs)
}

func TestEC2_IpamModifyPoolAllocationSDK(t *testing.T) {
	t.Parallel()
	c := ec2Client()
	ipamID, _ := ipamExtrasFixtureIpam(t, c)
	poolID := ipamExtrasFixturePool(t, c, ipamID)

	_, err := c.ProvisionIpamPoolCidr(ctx, &ec2.ProvisionIpamPoolCidrInput{
		IpamPoolId: aws.String(poolID),
		Cidr:       aws.String("10.0.0.0/16"),
	})
	require.NoError(t, err)

	alloc, err := c.AllocateIpamPoolCidr(ctx, &ec2.AllocateIpamPoolCidrInput{
		IpamPoolId:    aws.String(poolID),
		NetmaskLength: aws.Int32(24),
		Description:   aws.String("alloc-a"),
	})
	require.NoError(t, err)
	require.NotNil(t, alloc.IpamPoolAllocation)
	allocID := aws.ToString(alloc.IpamPoolAllocation.IpamPoolAllocationId)
	require.NotEmpty(t, allocID)

	mod, err := c.ModifyIpamPoolAllocation(ctx, &ec2.ModifyIpamPoolAllocationInput{
		IpamPoolAllocationId: aws.String(allocID),
		Description:          aws.String("alloc-a-updated"),
	})
	require.NoError(t, err)
	require.NotNil(t, mod.IpamPoolAllocation)
	assert.Equal(t, allocID, aws.ToString(mod.IpamPoolAllocation.IpamPoolAllocationId))
	assert.Equal(t, "alloc-a-updated", aws.ToString(mod.IpamPoolAllocation.Description))
}
