package aws_sdk_test

import (
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestEC2_Ipv6ByoipPoolSDK expects a provisioned IPv6 range to become an IPv6
// pool that CreateVpc and AssociateVpcCidrBlock take VPC blocks from, which
// GetAssociatedIpv6PoolCidrs lists until the VPC gives them back.
func TestEC2_Ipv6ByoipPoolSDK(t *testing.T) {
	t.Parallel()
	c := ec2Client()
	const cidr = "2001:db8:4119::/48"

	prov, err := c.ProvisionByoipCidr(ctx, &ec2.ProvisionByoipCidrInput{
		Cidr:        aws.String(cidr),
		Description: aws.String("ipv6-byoip"),
		PoolTagSpecifications: []types.TagSpecification{{
			ResourceType: types.ResourceTypeIpv6poolEc2,
			Tags:         []types.Tag{{Key: aws.String("range"), Value: aws.String("sdk")}},
		}},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = c.DeprovisionByoipCidr(ctx, &ec2.DeprovisionByoipCidrInput{Cidr: aws.String(cidr)}) })
	poolID := aws.ToString(prov.ByoipCidr.StatusMessage)
	require.Regexp(t, `^ipv6pool-ec2-[0-9a-f]+$`, poolID, "the status message carries the pool ID")

	pools, err := c.DescribeIpv6Pools(ctx, &ec2.DescribeIpv6PoolsInput{
		Filters: []types.Filter{{Name: aws.String("tag:range"), Values: []string{"sdk"}}},
	})
	require.NoError(t, err)
	require.Len(t, pools.Ipv6Pools, 1)
	pool := pools.Ipv6Pools[0]
	assert.Equal(t, poolID, aws.ToString(pool.PoolId))
	assert.Equal(t, "ipv6-byoip", aws.ToString(pool.Description))
	require.Len(t, pool.PoolCidrBlocks, 1)
	assert.Equal(t, cidr, aws.ToString(pool.PoolCidrBlocks[0].Cidr))

	chosen, err := c.CreateVpc(ctx, &ec2.CreateVpcInput{CidrBlock: aws.String("10.119.0.0/16"), Ipv6Pool: aws.String(poolID)})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = c.DeleteVpc(ctx, &ec2.DeleteVpcInput{VpcId: chosen.Vpc.VpcId}) })
	require.Len(t, chosen.Vpc.Ipv6CidrBlockAssociationSet, 1)
	assert.Equal(t, "2001:db8:4119::/56", aws.ToString(chosen.Vpc.Ipv6CidrBlockAssociationSet[0].Ipv6CidrBlock),
		"Amazon chooses the first free /56 of the pool")
	assert.Equal(t, poolID, aws.ToString(chosen.Vpc.Ipv6CidrBlockAssociationSet[0].Ipv6Pool))

	named, err := c.CreateVpc(ctx, &ec2.CreateVpcInput{
		CidrBlock: aws.String("10.120.0.0/16"), Ipv6Pool: aws.String(poolID), Ipv6CidrBlock: aws.String("2001:db8:4119:ff00::/56"),
	})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = c.DeleteVpc(ctx, &ec2.DeleteVpcInput{VpcId: named.Vpc.VpcId}) })
	assert.Equal(t, "2001:db8:4119:ff00::/56", aws.ToString(named.Vpc.Ipv6CidrBlockAssociationSet[0].Ipv6CidrBlock))

	_, err = c.CreateVpc(ctx, &ec2.CreateVpcInput{
		CidrBlock: aws.String("10.121.0.0/16"), Ipv6Pool: aws.String(poolID), Ipv6CidrBlock: aws.String("2001:db8:4119::/56"),
	})
	assert.Equal(t, "InvalidParameterValue", errCode(t, err), "a block another VPC holds is refused")
	_, err = c.CreateVpc(ctx, &ec2.CreateVpcInput{
		CidrBlock: aws.String("10.121.0.0/16"), Ipv6Pool: aws.String(poolID), Ipv6CidrBlock: aws.String("2001:db8:5119::/56"),
	})
	assert.Equal(t, "InvalidParameterValue", errCode(t, err), "a block outside the pool is refused")

	assoc, err := c.AssociateVpcCidrBlock(ctx, &ec2.AssociateVpcCidrBlockInput{VpcId: named.Vpc.VpcId, Ipv6Pool: aws.String(poolID)})
	require.NoError(t, err)
	assert.Equal(t, "2001:db8:4119:100::/56", aws.ToString(assoc.Ipv6CidrBlockAssociation.Ipv6CidrBlock))
	assert.Equal(t, poolID, aws.ToString(assoc.Ipv6CidrBlockAssociation.Ipv6Pool))

	held := func() []string {
		t.Helper()
		out, err := c.GetAssociatedIpv6PoolCidrs(ctx, &ec2.GetAssociatedIpv6PoolCidrsInput{PoolId: aws.String(poolID)})
		require.NoError(t, err)
		var cidrs []string
		for _, a := range out.Ipv6CidrAssociations {
			cidrs = append(cidrs, aws.ToString(a.Ipv6Cidr)+" "+aws.ToString(a.AssociatedResource))
		}
		return cidrs
	}
	assert.ElementsMatch(t, []string{
		"2001:db8:4119::/56 " + aws.ToString(chosen.Vpc.VpcId),
		"2001:db8:4119:ff00::/56 " + aws.ToString(named.Vpc.VpcId),
		"2001:db8:4119:100::/56 " + aws.ToString(named.Vpc.VpcId),
	}, held())

	_, err = c.DisassociateVpcCidrBlock(ctx, &ec2.DisassociateVpcCidrBlockInput{AssociationId: assoc.Ipv6CidrBlockAssociation.AssociationId})
	require.NoError(t, err)
	_, err = c.DeleteVpc(ctx, &ec2.DeleteVpcInput{VpcId: chosen.Vpc.VpcId})
	require.NoError(t, err)
	assert.Equal(t, []string{"2001:db8:4119:ff00::/56 " + aws.ToString(named.Vpc.VpcId)}, held(),
		"a disassociated block and a deleted VPC's block return to the pool")
}

// TestEC2_ProvisionByoipCidrRefusesMoreSpecificRanges expects the most
// specific range ProvisionByoipCidr takes to be a /24 for IPv4, a /48 for
// IPv6, and a /56 for IPv6 that is not publicly advertisable.
func TestEC2_ProvisionByoipCidrRefusesMoreSpecificRanges(t *testing.T) {
	t.Parallel()
	c := ec2Client()
	for _, cidr := range []string{"198.18.119.0/25", "2001:db8:4219::/52"} {
		_, err := c.ProvisionByoipCidr(ctx, &ec2.ProvisionByoipCidrInput{Cidr: aws.String(cidr)})
		assert.Equal(t, "InvalidParameterValue", errCode(t, err), cidr)
	}
	const private = "2001:db8:4219:100::/56"
	_, err := c.ProvisionByoipCidr(ctx, &ec2.ProvisionByoipCidrInput{Cidr: aws.String(private), PubliclyAdvertisable: aws.Bool(false)})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = c.DeprovisionByoipCidr(ctx, &ec2.DeprovisionByoipCidrInput{Cidr: aws.String(private)}) })
}
