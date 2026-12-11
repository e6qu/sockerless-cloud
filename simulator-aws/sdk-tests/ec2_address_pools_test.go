package aws_sdk_test

import (
	"encoding/binary"
	"net"
	"testing"
	"time"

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
	poolID, _ := ipamPublicFixturePool(t, c, types.IpamPoolPublicIpSourceByoip)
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

// TestEC2_AmazonOwnedIpamPoolCidr follows the sequential Elastic IP address
// tutorial: a pool whose public IP source is amazon takes a contiguous block of
// Amazon's public addresses by netmask, and AllocateAddress hands the block's
// addresses out in order.
func TestEC2_AmazonOwnedIpamPoolCidr(t *testing.T) {
	t.Parallel()
	c := ec2Client()
	poolID, _ := ipamPublicFixturePool(t, c, types.IpamPoolPublicIpSourceAmazon)
	prov, err := c.ProvisionIpamPoolCidr(ctx, &ec2.ProvisionIpamPoolCidrInput{IpamPoolId: aws.String(poolID), NetmaskLength: aws.Int32(30)})
	require.NoError(t, err)
	assert.Equal(t, types.IpamPoolCidrStatePendingProvision, prov.IpamPoolCidr.State)
	assert.Nil(t, prov.IpamPoolCidr.Cidr, "the provisioning process fills the CIDR in")
	assert.Equal(t, int32(30), aws.ToInt32(prov.IpamPoolCidr.NetmaskLength))

	cidrs, err := c.GetIpamPoolCidrs(ctx, &ec2.GetIpamPoolCidrsInput{IpamPoolId: aws.String(poolID)})
	require.NoError(t, err)
	require.Len(t, cidrs.IpamPoolCidrs, 1)
	got := cidrs.IpamPoolCidrs[0]
	assert.Equal(t, types.IpamPoolCidrStateProvisioned, got.State)
	assert.Equal(t, aws.ToString(prov.IpamPoolCidr.IpamPoolCidrId), aws.ToString(got.IpamPoolCidrId))
	_, block, err := net.ParseCIDR(aws.ToString(got.Cidr))
	require.NoError(t, err)
	assert.Equal(t, block.String(), aws.ToString(got.Cidr), "the block starts on a multiple of its size")
	ones, _ := block.Mask.Size()
	assert.Equal(t, 30, ones)

	start := binary.BigEndian.Uint32(block.IP.To4())
	for i := uint32(0); i < 4; i++ {
		eip, err := c.AllocateAddress(ctx, &ec2.AllocateAddressInput{IpamPoolId: aws.String(poolID)})
		require.NoError(t, err)
		t.Cleanup(func() { _, _ = c.ReleaseAddress(ctx, &ec2.ReleaseAddressInput{AllocationId: eip.AllocationId}) })
		want := make(net.IP, 4)
		binary.BigEndian.PutUint32(want, start+i)
		assert.Equal(t, want.String(), aws.ToString(eip.PublicIp), "the pool hands its addresses out in order")
	}
	_, err = c.AllocateAddress(ctx, &ec2.AllocateAddressInput{IpamPoolId: aws.String(poolID)})
	assert.Equal(t, "InsufficientAddressCapacity", awsErrCode(err), "a /30 holds four addresses")

	amazon, err := c.AllocateAddress(ctx, &ec2.AllocateAddressInput{})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = c.ReleaseAddress(ctx, &ec2.ReleaseAddressInput{AllocationId: amazon.AllocationId}) })
	assert.False(t, block.Contains(net.ParseIP(aws.ToString(amazon.PublicIp))), "Amazon's pool lends none of the block's addresses again")
}

// TestEC2_IpamChildPoolCidrComesFromItsSource expects a pool with a source
// pool to take its CIDR from that pool, as an allocation of resource type
// ipam-pool, and to fail provisioning a CIDR the source cannot give.
func TestEC2_IpamChildPoolCidrComesFromItsSource(t *testing.T) {
	t.Parallel()
	c := ec2Client()
	_, scopeID := ipamExtrasFixtureIpam(t, c)
	create := func(in *ec2.CreateIpamPoolInput) string {
		t.Helper()
		out, err := c.CreateIpamPool(ctx, in)
		require.NoError(t, err)
		id := aws.ToString(out.IpamPool.IpamPoolId)
		t.Cleanup(func() {
			_, _ = c.DeleteIpamPool(ctx, &ec2.DeleteIpamPoolInput{IpamPoolId: aws.String(id), Cascade: aws.Bool(true)})
		})
		return id
	}
	parent := create(&ec2.CreateIpamPoolInput{IpamScopeId: aws.String(scopeID), AddressFamily: types.AddressFamilyIpv4})
	_, err := c.ProvisionIpamPoolCidr(ctx, &ec2.ProvisionIpamPoolCidrInput{IpamPoolId: aws.String(parent), Cidr: aws.String("10.90.0.0/16")})
	require.NoError(t, err)
	child := create(&ec2.CreateIpamPoolInput{IpamScopeId: aws.String(scopeID), AddressFamily: types.AddressFamilyIpv4,
		SourceIpamPoolId: aws.String(parent), Locale: aws.String("us-east-1")})

	prov, err := c.ProvisionIpamPoolCidr(ctx, &ec2.ProvisionIpamPoolCidrInput{IpamPoolId: aws.String(child), NetmaskLength: aws.Int32(20)})
	require.NoError(t, err)
	assert.Equal(t, types.IpamPoolCidrStatePendingProvision, prov.IpamPoolCidr.State)
	_, err = c.ProvisionIpamPoolCidr(ctx, &ec2.ProvisionIpamPoolCidrInput{IpamPoolId: aws.String(child), Cidr: aws.String("10.91.0.0/24")})
	require.NoError(t, err)

	cidrs, err := c.GetIpamPoolCidrs(ctx, &ec2.GetIpamPoolCidrsInput{IpamPoolId: aws.String(child)})
	require.NoError(t, err)
	require.Len(t, cidrs.IpamPoolCidrs, 2)
	carved, outside := cidrs.IpamPoolCidrs[0], cidrs.IpamPoolCidrs[1]
	assert.Equal(t, types.IpamPoolCidrStateProvisioned, carved.State)
	assert.Equal(t, "10.90.0.0/20", aws.ToString(carved.Cidr))
	assert.Equal(t, types.IpamPoolCidrStateFailedProvision, outside.State)
	require.NotNil(t, outside.FailureReason)
	assert.Equal(t, types.IpamPoolCidrFailureCodeCidrNotAvailable, outside.FailureReason.Code)

	allocations, err := c.GetIpamPoolAllocations(ctx, &ec2.GetIpamPoolAllocationsInput{IpamPoolId: aws.String(parent)})
	require.NoError(t, err)
	require.Len(t, allocations.IpamPoolAllocations, 1)
	assert.Equal(t, types.IpamPoolAllocationResourceTypeIpamPool, allocations.IpamPoolAllocations[0].ResourceType)
	assert.Equal(t, child, aws.ToString(allocations.IpamPoolAllocations[0].ResourceId))
	assert.Equal(t, "10.90.0.0/20", aws.ToString(allocations.IpamPoolAllocations[0].Cidr))

	_, err = c.DeprovisionIpamPoolCidr(ctx, &ec2.DeprovisionIpamPoolCidrInput{IpamPoolId: aws.String(child), Cidr: aws.String("10.90.0.0/20")})
	require.NoError(t, err)
	allocations, err = c.GetIpamPoolAllocations(ctx, &ec2.GetIpamPoolAllocationsInput{IpamPoolId: aws.String(parent)})
	require.NoError(t, err)
	assert.Empty(t, allocations.IpamPoolAllocations, "deprovisioning gives the space back to the source pool")
}

// TestEC2_ReleaseAssociatedAddress expects ReleaseAddress to refuse an
// associated address, and AssociateAddress to move an interface to its new
// address.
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
	_, err = c.AssociateAddress(ctx, &ec2.AssociateAddressInput{AllocationId: eip.AllocationId, NetworkInterfaceId: eni.NetworkInterface.NetworkInterfaceId})
	require.NoError(t, err)

	_, err = c.ReleaseAddress(ctx, &ec2.ReleaseAddressInput{AllocationId: eip.AllocationId})
	assert.Equal(t, "InvalidIPAddress.InUse", awsErrCode(err))
	_, err = c.AssociateAddress(ctx, &ec2.AssociateAddressInput{AllocationId: eip.AllocationId,
		NetworkInterfaceId: eni.NetworkInterface.NetworkInterfaceId, AllowReassociation: aws.Bool(false)})
	assert.Equal(t, "Resource.AlreadyAssociated", awsErrCode(err), "AllowReassociation false refuses an associated address")

	next, err := c.AllocateAddress(ctx, &ec2.AllocateAddressInput{Domain: types.DomainTypeVpc})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = c.ReleaseAddress(ctx, &ec2.ReleaseAddressInput{AllocationId: next.AllocationId}) })
	_, err = c.AssociateAddress(ctx, &ec2.AssociateAddressInput{AllocationId: next.AllocationId, NetworkInterfaceId: eni.NetworkInterface.NetworkInterfaceId})
	require.NoError(t, err)
	addresses, err := c.DescribeAddresses(ctx, &ec2.DescribeAddressesInput{AllocationIds: []string{aws.ToString(eip.AllocationId), aws.ToString(next.AllocationId)}})
	require.NoError(t, err)
	byID := map[string]types.Address{}
	for _, a := range addresses.Addresses {
		byID[aws.ToString(a.AllocationId)] = a
	}
	assert.Empty(t, aws.ToString(byID[aws.ToString(eip.AllocationId)].AssociationId), "the interface's earlier address is disassociated")
	assert.Equal(t, aws.ToString(eni.NetworkInterface.NetworkInterfaceId), aws.ToString(byID[aws.ToString(next.AllocationId)].NetworkInterfaceId))

	_, err = c.ReleaseAddress(ctx, &ec2.ReleaseAddressInput{AllocationId: eip.AllocationId})
	require.NoError(t, err)
}

// TestEC2_NatGatewayHoldsItsAddress expects the Elastic IP address a NAT
// gateway uses to show the gateway's association and to stay allocated until
// the gateway is gone.
func TestEC2_NatGatewayHoldsItsAddress(t *testing.T) {
	t.Parallel()
	c := ec2Client()
	vpc, err := c.CreateVpc(ctx, &ec2.CreateVpcInput{CidrBlock: aws.String("10.239.0.0/16")})
	require.NoError(t, err)
	subnet := createSubnetFor(t, c, vpc.Vpc.VpcId, "10.239.1.0/24")
	eip, err := c.AllocateAddress(ctx, &ec2.AllocateAddressInput{Domain: types.DomainTypeVpc})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = c.ReleaseAddress(ctx, &ec2.ReleaseAddressInput{AllocationId: eip.AllocationId}) })
	nat, err := c.CreateNatGateway(ctx, &ec2.CreateNatGatewayInput{SubnetId: subnet, AllocationId: eip.AllocationId})
	require.NoError(t, err)
	natID := aws.ToString(nat.NatGateway.NatGatewayId)
	require.NoError(t, ec2.NewNatGatewayAvailableWaiter(c).Wait(ctx, &ec2.DescribeNatGatewaysInput{NatGatewayIds: []string{natID}}, 2*time.Minute))
	gateways, err := c.DescribeNatGateways(ctx, &ec2.DescribeNatGatewaysInput{NatGatewayIds: []string{natID}})
	require.NoError(t, err)
	require.Len(t, gateways.NatGateways, 1)
	held := gateways.NatGateways[0].NatGatewayAddresses[0]

	addresses, err := c.DescribeAddresses(ctx, &ec2.DescribeAddressesInput{AllocationIds: []string{aws.ToString(eip.AllocationId)}})
	require.NoError(t, err)
	require.Len(t, addresses.Addresses, 1)
	address := addresses.Addresses[0]
	assert.Equal(t, aws.ToString(held.AssociationId), aws.ToString(address.AssociationId))
	assert.Equal(t, aws.ToString(held.NetworkInterfaceId), aws.ToString(address.NetworkInterfaceId))
	assert.Equal(t, aws.ToString(held.PrivateIp), aws.ToString(address.PrivateIpAddress))

	interfaces, err := c.DescribeNetworkInterfaces(ctx, &ec2.DescribeNetworkInterfacesInput{Filters: []types.Filter{
		{Name: aws.String("requester-managed"), Values: []string{"true"}},
		{Name: aws.String("subnet-id"), Values: []string{aws.ToString(subnet)}},
	}})
	require.NoError(t, err)
	require.Len(t, interfaces.NetworkInterfaces, 1)
	natInterface := interfaces.NetworkInterfaces[0]
	assert.Equal(t, aws.ToString(held.NetworkInterfaceId), aws.ToString(natInterface.NetworkInterfaceId))
	assert.True(t, aws.ToBool(natInterface.RequesterManaged))
	assert.Equal(t, types.NetworkInterfaceType("nat_gateway"), natInterface.InterfaceType)
	assert.Equal(t, "Interface for NAT Gateway "+natID, aws.ToString(natInterface.Description))
	assert.Equal(t, types.NetworkInterfaceStatusInUse, natInterface.Status)
	assert.Equal(t, aws.ToString(held.PrivateIp), aws.ToString(natInterface.PrivateIpAddress))
	require.NotNil(t, natInterface.Attachment)
	assert.Equal(t, "amazon-aws", aws.ToString(natInterface.Attachment.InstanceOwnerId))
	assert.Nil(t, natInterface.Attachment.InstanceId)
	require.NotNil(t, natInterface.Association)
	assert.Equal(t, aws.ToString(eip.PublicIp), aws.ToString(natInterface.Association.PublicIp))
	assert.Equal(t, aws.ToString(eip.AllocationId), aws.ToString(natInterface.Association.AllocationId))

	_, err = c.ReleaseAddress(ctx, &ec2.ReleaseAddressInput{AllocationId: eip.AllocationId})
	assert.Equal(t, "InvalidIPAddress.InUse", awsErrCode(err))
	_, err = c.AssociateAddress(ctx, &ec2.AssociateAddressInput{AllocationId: eip.AllocationId, InstanceId: aws.String("i-0123456789abcdef0")})
	assert.Equal(t, "Resource.AlreadyAssociated", awsErrCode(err))

	_, err = c.DeleteNatGateway(ctx, &ec2.DeleteNatGatewayInput{NatGatewayId: aws.String(natID)})
	require.NoError(t, err)
	require.NoError(t, ec2.NewNatGatewayDeletedWaiter(c).Wait(ctx, &ec2.DescribeNatGatewaysInput{NatGatewayIds: []string{natID}}, 2*time.Minute))
	_, err = c.DescribeNetworkInterfaces(ctx, &ec2.DescribeNetworkInterfacesInput{NetworkInterfaceIds: []string{aws.ToString(held.NetworkInterfaceId)}})
	assert.Equal(t, "InvalidNetworkInterfaceID.NotFound", awsErrCode(err))
	_, err = c.ReleaseAddress(ctx, &ec2.ReleaseAddressInput{AllocationId: eip.AllocationId})
	require.NoError(t, err)
}
