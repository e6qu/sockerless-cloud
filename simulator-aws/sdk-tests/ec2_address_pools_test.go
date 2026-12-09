package aws_sdk_test

import (
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func publicIpv4PoolAvailable(t *testing.T, c *ec2.Client, poolID string) int32 {
	t.Helper()
	pools, err := c.DescribePublicIpv4Pools(ctx, &ec2.DescribePublicIpv4PoolsInput{PoolIds: []string{poolID}})
	require.NoError(t, err)
	require.Len(t, pools.PublicIpv4Pools, 1)
	return aws.ToInt32(pools.PublicIpv4Pools[0].TotalAvailableAddressCount)
}

// TestEC2_AllocateAddressFromPublicIpv4Pool expects AllocateAddress to hand
// out the addresses of a BYOIP pool, one at a time, and the pool to count them.
func TestEC2_AllocateAddressFromPublicIpv4Pool(t *testing.T) {
	t.Parallel()
	c := ec2Client()
	const cidr = "198.18.40.0/24"
	_, err := c.ProvisionByoipCidr(ctx, &ec2.ProvisionByoipCidrInput{Cidr: aws.String(cidr)})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = c.DeprovisionByoipCidr(ctx, &ec2.DeprovisionByoipCidrInput{Cidr: aws.String(cidr)}) })
	pool := publicIpv4PoolHolding(t, c, "198.18.40.0")
	assert.Equal(t, int32(256), publicIpv4PoolAvailable(t, c, pool))

	allocate := func(in *ec2.AllocateAddressInput) *ec2.AllocateAddressOutput {
		t.Helper()
		out, err := c.AllocateAddress(ctx, in)
		require.NoError(t, err)
		t.Cleanup(func() { _, _ = c.ReleaseAddress(ctx, &ec2.ReleaseAddressInput{AllocationId: out.AllocationId}) })
		return out
	}
	first := allocate(&ec2.AllocateAddressInput{PublicIpv4Pool: aws.String(pool)})
	assert.Equal(t, "198.18.40.0", aws.ToString(first.PublicIp))
	assert.Equal(t, pool, aws.ToString(first.PublicIpv4Pool))
	second := allocate(&ec2.AllocateAddressInput{PublicIpv4Pool: aws.String(pool)})
	assert.Equal(t, "198.18.40.1", aws.ToString(second.PublicIp))
	chosen := allocate(&ec2.AllocateAddressInput{PublicIpv4Pool: aws.String(pool), Address: aws.String("198.18.40.7")})
	assert.Equal(t, "198.18.40.7", aws.ToString(chosen.PublicIp))
	byAddress := allocate(&ec2.AllocateAddressInput{Address: aws.String("198.18.40.9")})
	assert.Equal(t, pool, aws.ToString(byAddress.PublicIpv4Pool), "an address of a pool comes from that pool")
	assert.Equal(t, int32(252), publicIpv4PoolAvailable(t, c, pool))

	_, err = c.AllocateAddress(ctx, &ec2.AllocateAddressInput{PublicIpv4Pool: aws.String(pool), Address: aws.String("198.18.40.7")})
	assert.Equal(t, "InvalidAddress.NotFound", awsErrCode(err), "an address another allocation holds")
	_, err = c.AllocateAddress(ctx, &ec2.AllocateAddressInput{PublicIpv4Pool: aws.String("ipv4pool-ec2-0000000000000000f")})
	assert.Equal(t, "InvalidPublicIpv4PoolID.NotFound", awsErrCode(err))

	_, err = c.ReleaseAddress(ctx, &ec2.ReleaseAddressInput{AllocationId: second.AllocationId})
	require.NoError(t, err)
	assert.Equal(t, int32(253), publicIpv4PoolAvailable(t, c, pool))
	again := allocate(&ec2.AllocateAddressInput{PublicIpv4Pool: aws.String(pool)})
	assert.Equal(t, "198.18.40.1", aws.ToString(again.PublicIp), "a released address returns to the pool")
}

// TestEC2_AllocateAddressFromIpamPool follows the IPAM tutorial: an Elastic
// IP address taken from a public IPAM pool is an allocation of that pool.
func TestEC2_AllocateAddressFromIpamPool(t *testing.T) {
	t.Parallel()
	c := ec2Client()
	poolID, _ := ipamPublicFixturePool(t, c)
	_, err := c.ProvisionIpamPoolCidr(ctx, &ec2.ProvisionIpamPoolCidrInput{IpamPoolId: aws.String(poolID), Cidr: aws.String("198.18.41.0/29")})
	require.NoError(t, err)

	eip, err := c.AllocateAddress(ctx, &ec2.AllocateAddressInput{IpamPoolId: aws.String(poolID)})
	require.NoError(t, err)
	assert.Equal(t, "198.18.41.0", aws.ToString(eip.PublicIp))
	assert.Equal(t, poolID, aws.ToString(eip.PublicIpv4Pool))
	chosen, err := c.AllocateAddress(ctx, &ec2.AllocateAddressInput{IpamPoolId: aws.String(poolID), Address: aws.String("198.18.41.5")})
	require.NoError(t, err)
	assert.Equal(t, "198.18.41.5", aws.ToString(chosen.PublicIp))

	allocations, err := c.GetIpamPoolAllocations(ctx, &ec2.GetIpamPoolAllocationsInput{IpamPoolId: aws.String(poolID)})
	require.NoError(t, err)
	byResource := map[string]types.IpamPoolAllocation{}
	for _, a := range allocations.IpamPoolAllocations {
		byResource[aws.ToString(a.ResourceId)] = a
	}
	require.Contains(t, byResource, aws.ToString(eip.AllocationId))
	assert.Equal(t, types.IpamPoolAllocationResourceTypeEip, byResource[aws.ToString(eip.AllocationId)].ResourceType)
	assert.Equal(t, "198.18.41.0/32", aws.ToString(byResource[aws.ToString(eip.AllocationId)].Cidr))

	_, err = c.ReleaseAddress(ctx, &ec2.ReleaseAddressInput{AllocationId: eip.AllocationId})
	require.NoError(t, err)
	_, err = c.ReleaseAddress(ctx, &ec2.ReleaseAddressInput{AllocationId: chosen.AllocationId})
	require.NoError(t, err)
	allocations, err = c.GetIpamPoolAllocations(ctx, &ec2.GetIpamPoolAllocationsInput{IpamPoolId: aws.String(poolID)})
	require.NoError(t, err)
	assert.Empty(t, allocations.IpamPoolAllocations, "releasing the address releases its allocation")

	_, err = c.ReleaseAddress(ctx, &ec2.ReleaseAddressInput{AllocationId: eip.AllocationId})
	assert.Equal(t, "InvalidAllocationID.NotFound", awsErrCode(err))
}

// TestEC2_ReleaseAssociatedAddress expects ReleaseAddress to refuse an
// address until it is disassociated.
func TestEC2_ReleaseAssociatedAddress(t *testing.T) {
	t.Parallel()
	c := ec2Client()
	vpc, err := c.CreateVpc(ctx, &ec2.CreateVpcInput{CidrBlock: aws.String("10.238.0.0/16")})
	require.NoError(t, err)
	subnet := createSubnetFor(t, c, vpc.Vpc.VpcId, "10.238.1.0/24")
	eni, err := c.CreateNetworkInterface(ctx, &ec2.CreateNetworkInterfaceInput{SubnetId: subnet})
	require.NoError(t, err)
	eip, err := c.AllocateAddress(ctx, &ec2.AllocateAddressInput{Domain: types.DomainTypeVpc})
	require.NoError(t, err)
	assoc, err := c.AssociateAddress(ctx, &ec2.AssociateAddressInput{AllocationId: eip.AllocationId, NetworkInterfaceId: eni.NetworkInterface.NetworkInterfaceId})
	require.NoError(t, err)

	_, err = c.ReleaseAddress(ctx, &ec2.ReleaseAddressInput{AllocationId: eip.AllocationId})
	assert.Equal(t, "InvalidIPAddress.InUse", awsErrCode(err))
	_, err = c.DisassociateAddress(ctx, &ec2.DisassociateAddressInput{AssociationId: assoc.AssociationId})
	require.NoError(t, err)
	_, err = c.ReleaseAddress(ctx, &ec2.ReleaseAddressInput{AllocationId: eip.AllocationId})
	require.NoError(t, err)
}
