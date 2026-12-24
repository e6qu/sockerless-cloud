package aws_cli_test

import (
	"encoding/json"
	"net/netip"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// cliDualStackSubnet creates a VPC over prefix.0.0/16 with an
// Amazon-provided IPv6 block and a subnet over prefix.1.0/24 and the block's
// first /64.
func cliDualStackSubnet(t *testing.T, prefix string) (vpc, subnet string, v6 netip.Prefix) {
	t.Helper()
	q := func(args ...string) string { return strings.TrimSpace(runCLI(t, awsCLI(args...))) }
	var created struct {
		Vpc struct {
			VpcId                       string
			Ipv6CidrBlockAssociationSet []struct{ Ipv6CidrBlock string }
		}
	}
	require.NoError(t, json.Unmarshal([]byte(q("ec2", "create-vpc", "--cidr-block", prefix+".0.0/16", "--amazon-provided-ipv6-cidr-block")), &created))
	require.NotEmpty(t, created.Vpc.Ipv6CidrBlockAssociationSet)
	block := netip.MustParsePrefix(created.Vpc.Ipv6CidrBlockAssociationSet[0].Ipv6CidrBlock)
	b := block.Addr().As16()
	b[7] = 1
	v6 = netip.PrefixFrom(netip.AddrFrom16(b), 64)
	subnet = q("ec2", "create-subnet", "--vpc-id", created.Vpc.VpcId, "--cidr-block", prefix+".1.0/24",
		"--ipv6-cidr-block", v6.String(), "--query", "Subnet.SubnetId", "--output", "text")
	return created.Vpc.VpcId, subnet, v6
}

// TestEC2CLI_VpcEndpointIPAddressTypeAndDNSOptions creates a dual-stack
// interface endpoint at designated addresses with create-vpc-endpoint, reads
// its IP address type, DNS options and interface back, and moves it to IPv4
// with modify-vpc-endpoint.
func TestEC2CLI_VpcEndpointIPAddressTypeAndDNSOptions(t *testing.T) {
	t.Parallel()
	q := func(args ...string) string { return strings.TrimSpace(runCLI(t, awsCLI(args...))) }
	vpc, subnet, v6 := cliDualStackSubnet(t, "10.225")
	b := v6.Addr().As16()
	b[15] = 0x40
	designated := netip.AddrFrom16(b).String()

	endpoint := q("ec2", "create-vpc-endpoint", "--vpc-id", vpc, "--vpc-endpoint-type", "Interface",
		"--service-name", "com.amazonaws.us-east-1.ecr.api", "--ip-address-type", "dualstack",
		"--dns-options", "DnsRecordIpType=ipv6",
		"--subnet-configurations", "SubnetId="+subnet+",Ipv4=10.225.1.40,Ipv6="+designated,
		"--query", "VpcEndpoint.VpcEndpointId", "--output", "text")
	t.Cleanup(func() { runCLIIgnoreErr(awsCLI("ec2", "delete-vpc-endpoints", "--vpc-endpoint-ids", endpoint)) })

	require.Equal(t, "dualstack\tipv6", q("ec2", "describe-vpc-endpoints", "--vpc-endpoint-ids", endpoint,
		"--query", "VpcEndpoints[0].[IpAddressType,DnsOptions.DnsRecordIpType]", "--output", "text"))
	eni := q("ec2", "describe-vpc-endpoints", "--vpc-endpoint-ids", endpoint,
		"--query", "VpcEndpoints[0].NetworkInterfaceIds[0]", "--output", "text")
	require.Equal(t, "10.225.1.40\t"+designated+"\tTrue", q("ec2", "describe-network-interfaces", "--network-interface-ids", eni,
		"--query", "NetworkInterfaces[0].[PrivateIpAddress,Ipv6Address,DenyAllIgwTraffic]", "--output", "text"))

	runCLIExpectError(t, awsCLI("ec2", "modify-vpc-endpoint", "--vpc-endpoint-id", endpoint,
		"--ip-address-type", "ipv4", "--dns-options", "DnsRecordIpType=dualstack"))
	runCLI(t, awsCLI("ec2", "modify-vpc-endpoint", "--vpc-endpoint-id", endpoint, "--ip-address-type", "ipv4"))
	require.Equal(t, "ipv4\tipv4", q("ec2", "describe-vpc-endpoints", "--vpc-endpoint-ids", endpoint,
		"--query", "VpcEndpoints[0].[IpAddressType,DnsOptions.DnsRecordIpType]", "--output", "text"))
	require.Equal(t, "10.225.1.40\tFalse\t0", q("ec2", "describe-network-interfaces", "--network-interface-ids", eni,
		"--query", "NetworkInterfaces[0].[PrivateIpAddress,DenyAllIgwTraffic,length(Ipv6Addresses)]", "--output", "text"))

	v4only := q("ec2", "create-subnet", "--vpc-id", vpc, "--cidr-block", "10.225.2.0/24", "--query", "Subnet.SubnetId", "--output", "text")
	runCLIExpectError(t, awsCLI("ec2", "create-vpc-endpoint", "--vpc-id", vpc, "--vpc-endpoint-type", "Interface",
		"--service-name", "com.amazonaws.us-east-1.ecr.api", "--ip-address-type", "dualstack", "--subnet-ids", v4only))
}

// TestEC2CLI_RunInstancesTakesIPv6Addresses launches instances in a
// dual-stack subnet with run-instances, counting an address for one and
// naming a primary address through --network-interfaces for another, and
// reads them back with describe-instances.
func TestEC2CLI_RunInstancesTakesIPv6Addresses(t *testing.T) {
	t.Parallel()
	q := func(args ...string) string { return strings.TrimSpace(runCLI(t, awsCLI(args...))) }
	_, subnet, v6 := cliDualStackSubnet(t, "10.226")
	ami := ec2AmazonLinuxAMI(t)
	counted := q("ec2", "run-instances", "--image-id", ami, "--instance-type", "t3.micro", "--subnet-id", subnet,
		"--ipv6-address-count", "1", "--query", "Instances[0].InstanceId", "--output", "text")
	terminateCLIInstanceOnCleanup(t, counted)
	b := v6.Addr().As16()
	b[15] = 0x41
	named := netip.AddrFrom16(b).String()
	primary := q("ec2", "run-instances", "--image-id", ami, "--instance-type", "t3.micro", "--enable-primary-ipv6",
		"--network-interfaces", `[{"DeviceIndex":0,"SubnetId":"`+subnet+`","Ipv6Addresses":[{"Ipv6Address":"`+named+`"}]}]`,
		"--query", "Instances[0].InstanceId", "--output", "text")
	terminateCLIInstanceOnCleanup(t, primary)
	runCLI(t, awsCLI("ec2", "wait", "instance-running", "--instance-ids", counted, primary))

	got := q("ec2", "describe-instances", "--instance-ids", counted,
		"--query", "Reservations[0].Instances[0].NetworkInterfaces[0].Ipv6Addresses[0].Ipv6Address", "--output", "text")
	if addr, err := netip.ParseAddr(got); err != nil || !v6.Contains(addr) {
		t.Fatalf("counted instance's IPv6 address = %q, want one in %s", got, v6)
	}
	if got := q("ec2", "describe-instances", "--instance-ids", primary,
		"--query", "Reservations[0].Instances[0].[Ipv6Address,NetworkInterfaces[0].Ipv6Addresses[0].IsPrimaryIpv6]", "--output", "text"); strings.Join(strings.Fields(got), " ") != named+" True" {
		t.Fatalf("primary instance's IPv6 = %q, want %q and primary", got, named)
	}
}
