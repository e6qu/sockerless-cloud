package aws_sdk_test

import (
	"net/netip"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// dualStackVPC creates a VPC with an Amazon-provided IPv6 block and returns
// it with the block.
func dualStackVPC(t *testing.T, c *ec2.Client, cidr string) (string, netip.Prefix) {
	t.Helper()
	vpc, err := c.CreateVpc(ctx, &ec2.CreateVpcInput{CidrBlock: aws.String(cidr), AmazonProvidedIpv6CidrBlock: aws.Bool(true)})
	require.NoError(t, err)
	require.NotEmpty(t, vpc.Vpc.Ipv6CidrBlockAssociationSet)
	block := netip.MustParsePrefix(aws.ToString(vpc.Vpc.Ipv6CidrBlockAssociationSet[0].Ipv6CidrBlock))
	require.Equal(t, 56, block.Bits())
	return aws.ToString(vpc.Vpc.VpcId), block
}

// subnet64 is the nth /64 of a VPC's /56.
func subnet64(block netip.Prefix, n byte) netip.Prefix {
	b := block.Addr().As16()
	b[7] = n
	return netip.PrefixFrom(netip.AddrFrom16(b), 64)
}

func addressIn(block netip.Prefix, host byte) string {
	b := block.Addr().As16()
	b[15] = host
	return netip.AddrFrom16(b).String()
}

func dualStackSubnet(t *testing.T, c *ec2.Client, vpcID, cidr string, ipv6 netip.Prefix) string {
	t.Helper()
	sn, err := c.CreateSubnet(ctx, &ec2.CreateSubnetInput{VpcId: aws.String(vpcID), CidrBlock: aws.String(cidr), Ipv6CidrBlock: aws.String(ipv6.String())})
	require.NoError(t, err)
	return aws.ToString(sn.Subnet.SubnetId)
}

func endpointInterface(t *testing.T, c *ec2.Client, endpointID string) types.NetworkInterface {
	t.Helper()
	ep, err := c.DescribeVpcEndpoints(ctx, &ec2.DescribeVpcEndpointsInput{VpcEndpointIds: []string{endpointID}})
	require.NoError(t, err)
	require.Len(t, ep.VpcEndpoints, 1)
	require.Len(t, ep.VpcEndpoints[0].NetworkInterfaceIds, 1)
	enis, err := c.DescribeNetworkInterfaces(ctx, &ec2.DescribeNetworkInterfacesInput{NetworkInterfaceIds: ep.VpcEndpoints[0].NetworkInterfaceIds})
	require.NoError(t, err)
	require.Len(t, enis.NetworkInterfaces, 1)
	return enis.NetworkInterfaces[0]
}

func ipv6Of(eni types.NetworkInterface) []string {
	var out []string
	for _, a := range eni.Ipv6Addresses {
		out = append(out, aws.ToString(a.Ipv6Address))
	}
	return out
}

// TestEC2_VpcEndpointIPAddressTypeAndDNSOptions covers an interface
// endpoint's IP address type, DNS options and subnet configurations: the
// types a subnet and the record types an address type admit, designated
// addresses, and a modification that moves the endpoint between types.
func TestEC2_VpcEndpointIPAddressTypeAndDNSOptions(t *testing.T) {
	t.Parallel()
	c := ec2Client()
	service := aws.String("com.amazonaws.us-east-1.ecr.api")

	vpcID, block := dualStackVPC(t, c, "10.237.0.0/16")
	v6 := subnet64(block, 1)
	dual := dualStackSubnet(t, c, vpcID, "10.237.1.0/24", v6)
	v4only := aws.ToString(createSubnetFor(t, c, aws.String(vpcID), "10.237.2.0/24"))

	_, err := c.CreateVpcEndpoint(ctx, &ec2.CreateVpcEndpointInput{
		VpcId: aws.String(vpcID), ServiceName: service, VpcEndpointType: types.VpcEndpointTypeInterface,
		SubnetIds: []string{v4only}, IpAddressType: types.IpAddressTypeDualstack,
	})
	require.Error(t, err, "a dual-stack endpoint needs subnets with both ranges")
	_, err = c.CreateVpcEndpoint(ctx, &ec2.CreateVpcEndpointInput{
		VpcId: aws.String(vpcID), ServiceName: service, VpcEndpointType: types.VpcEndpointTypeInterface,
		SubnetIds: []string{v4only}, DnsOptions: &types.DnsOptionsSpecification{DnsRecordIpType: types.DnsRecordIpTypeDualstack},
	})
	require.Error(t, err, "an IPv4 endpoint answers A records alone")
	_, err = c.CreateVpcEndpoint(ctx, &ec2.CreateVpcEndpointInput{
		VpcId: aws.String(vpcID), ServiceName: service, VpcEndpointType: types.VpcEndpointTypeInterface,
		SubnetIds: []string{v4only}, PrivateDnsEnabled: aws.Bool(true),
		DnsOptions: &types.DnsOptionsSpecification{PrivateDnsOnlyForInboundResolverEndpoint: aws.Bool(true)},
	})
	require.Error(t, err, "private DNS for inbound Resolver endpoints alone is Amazon S3's")

	plain, err := c.CreateVpcEndpoint(ctx, &ec2.CreateVpcEndpointInput{
		VpcId: aws.String(vpcID), ServiceName: service, VpcEndpointType: types.VpcEndpointTypeInterface, SubnetIds: []string{v4only},
	})
	require.NoError(t, err)
	assert.Equal(t, types.IpAddressTypeIpv4, plain.VpcEndpoint.IpAddressType)
	require.NotNil(t, plain.VpcEndpoint.DnsOptions)
	assert.Equal(t, types.DnsRecordIpTypeIpv4, plain.VpcEndpoint.DnsOptions.DnsRecordIpType)
	assert.Empty(t, ipv6Of(endpointInterface(t, c, aws.ToString(plain.VpcEndpoint.VpcEndpointId))))

	designated6 := addressIn(v6, 0x40)
	created, err := c.CreateVpcEndpoint(ctx, &ec2.CreateVpcEndpointInput{
		VpcId: aws.String(vpcID), ServiceName: service, VpcEndpointType: types.VpcEndpointTypeInterface,
		IpAddressType: types.IpAddressTypeDualstack,
		DnsOptions:    &types.DnsOptionsSpecification{DnsRecordIpType: types.DnsRecordIpTypeIpv6},
		SubnetConfigurations: []types.SubnetConfiguration{{
			SubnetId: aws.String(dual), Ipv4: aws.String("10.237.1.40"), Ipv6: aws.String(designated6),
		}},
	})
	require.NoError(t, err)
	endpointID := aws.ToString(created.VpcEndpoint.VpcEndpointId)
	t.Cleanup(func() {
		_, _ = c.DeleteVpcEndpoints(ctx, &ec2.DeleteVpcEndpointsInput{VpcEndpointIds: []string{endpointID, aws.ToString(plain.VpcEndpoint.VpcEndpointId)}})
	})
	assert.Equal(t, types.IpAddressTypeDualstack, created.VpcEndpoint.IpAddressType)
	assert.Equal(t, types.DnsRecordIpTypeIpv6, created.VpcEndpoint.DnsOptions.DnsRecordIpType)
	assert.Equal(t, []string{dual}, created.VpcEndpoint.SubnetIds)

	eni := endpointInterface(t, c, endpointID)
	assert.Equal(t, "10.237.1.40", aws.ToString(eni.PrivateIpAddress))
	assert.Equal(t, []string{designated6}, ipv6Of(eni))
	assert.Equal(t, designated6, aws.ToString(eni.Ipv6Address))
	assert.True(t, aws.ToBool(eni.DenyAllIgwTraffic), "an endpoint interface's IPv6 address is unreachable from the internet")

	_, err = c.ModifyVpcEndpoint(ctx, &ec2.ModifyVpcEndpointInput{
		VpcEndpointId: aws.String(endpointID), IpAddressType: types.IpAddressTypeIpv4,
		DnsOptions: &types.DnsOptionsSpecification{DnsRecordIpType: types.DnsRecordIpTypeDualstack},
	})
	require.Error(t, err, "an IPv4 endpoint takes no dual-stack records")

	_, err = c.ModifyVpcEndpoint(ctx, &ec2.ModifyVpcEndpointInput{VpcEndpointId: aws.String(endpointID), IpAddressType: types.IpAddressTypeIpv4})
	require.NoError(t, err)
	described, err := c.DescribeVpcEndpoints(ctx, &ec2.DescribeVpcEndpointsInput{VpcEndpointIds: []string{endpointID}})
	require.NoError(t, err)
	assert.Equal(t, types.IpAddressTypeIpv4, described.VpcEndpoints[0].IpAddressType)
	assert.Equal(t, types.DnsRecordIpTypeIpv4, described.VpcEndpoints[0].DnsOptions.DnsRecordIpType)
	eni = endpointInterface(t, c, endpointID)
	assert.Equal(t, "10.237.1.40", aws.ToString(eni.PrivateIpAddress), "the interface keeps its IPv4 address")
	assert.Empty(t, ipv6Of(eni))
	assert.False(t, aws.ToBool(eni.DenyAllIgwTraffic))

	redesignated := addressIn(v6, 0x41)
	_, err = c.ModifyVpcEndpoint(ctx, &ec2.ModifyVpcEndpointInput{
		VpcEndpointId: aws.String(endpointID), IpAddressType: types.IpAddressTypeDualstack,
		DnsOptions:           &types.DnsOptionsSpecification{DnsRecordIpType: types.DnsRecordIpTypeDualstack},
		SubnetConfigurations: []types.SubnetConfiguration{{SubnetId: aws.String(dual), Ipv6: aws.String(redesignated)}},
	})
	require.NoError(t, err)
	eni = endpointInterface(t, c, endpointID)
	assert.Equal(t, []string{redesignated}, ipv6Of(eni))
	assert.Equal(t, "10.237.1.40", aws.ToString(eni.PrivateIpAddress))

	_, err = c.CreateVpcEndpoint(ctx, &ec2.CreateVpcEndpointInput{
		VpcId: aws.String(vpcID), ServiceName: service, VpcEndpointType: types.VpcEndpointTypeInterface,
		IpAddressType:        types.IpAddressTypeDualstack,
		SubnetConfigurations: []types.SubnetConfiguration{{SubnetId: aws.String(dual), Ipv4: aws.String("10.237.1.40")}},
	})
	require.Error(t, err, "a designated address another interface holds is refused")
	_, err = c.CreateVpcEndpoint(ctx, &ec2.CreateVpcEndpointInput{
		VpcId: aws.String(vpcID), ServiceName: service, VpcEndpointType: types.VpcEndpointTypeInterface,
		IpAddressType:        types.IpAddressTypeDualstack,
		SubnetConfigurations: []types.SubnetConfiguration{{SubnetId: aws.String(dual), Ipv6: aws.String(v6.Addr().String())}},
	})
	require.Error(t, err, "the subnet's first addresses are reserved")
}

// TestEC2_NetworkInterfaceIPv6Addresses draws an interface's IPv6 addresses
// from its subnet's /64: counted ones, named ones, and the one a subnet that
// assigns IPv6 on creation gives every interface.
func TestEC2_NetworkInterfaceIPv6Addresses(t *testing.T) {
	t.Parallel()
	c := ec2Client()
	vpcID, block := dualStackVPC(t, c, "10.238.0.0/16")
	v6 := subnet64(block, 2)
	subnet := dualStackSubnet(t, c, vpcID, "10.238.1.0/24", v6)

	counted, err := c.CreateNetworkInterface(ctx, &ec2.CreateNetworkInterfaceInput{SubnetId: aws.String(subnet), Ipv6AddressCount: aws.Int32(2)})
	require.NoError(t, err)
	got := ipv6Of(*counted.NetworkInterface)
	require.Len(t, got, 2)
	for _, a := range got {
		assert.True(t, v6.Contains(netip.MustParseAddr(a)), "%s is in %s", a, v6)
	}
	named := addressIn(v6, 0x50)
	_, err = c.CreateNetworkInterface(ctx, &ec2.CreateNetworkInterfaceInput{
		SubnetId: aws.String(subnet), Ipv6Addresses: []types.InstanceIpv6Address{{Ipv6Address: aws.String(named)}},
	})
	require.NoError(t, err)
	_, err = c.CreateNetworkInterface(ctx, &ec2.CreateNetworkInterfaceInput{
		SubnetId: aws.String(subnet), Ipv6Addresses: []types.InstanceIpv6Address{{Ipv6Address: aws.String(named)}},
	})
	require.Error(t, err, "an address another interface holds is refused")
	byAddress, err := c.DescribeNetworkInterfaces(ctx, &ec2.DescribeNetworkInterfacesInput{Filters: []types.Filter{
		{Name: aws.String("ipv6-addresses.ipv6-address"), Values: []string{named}},
	}})
	require.NoError(t, err)
	require.Len(t, byAddress.NetworkInterfaces, 1)

	_, err = c.ModifySubnetAttribute(ctx, &ec2.ModifySubnetAttributeInput{
		SubnetId: aws.String(subnet), AssignIpv6AddressOnCreation: &types.AttributeBooleanValue{Value: aws.Bool(true)},
	})
	require.NoError(t, err)
	auto, err := c.CreateNetworkInterface(ctx, &ec2.CreateNetworkInterfaceInput{SubnetId: aws.String(subnet)})
	require.NoError(t, err)
	require.Len(t, ipv6Of(*auto.NetworkInterface), 1)

	v4only := aws.ToString(createSubnetFor(t, c, aws.String(vpcID), "10.238.2.0/24"))
	_, err = c.CreateNetworkInterface(ctx, &ec2.CreateNetworkInterfaceInput{SubnetId: aws.String(v4only), Ipv6AddressCount: aws.Int32(1)})
	require.Error(t, err, "a subnet without an IPv6 block has no IPv6 address to give")
}
