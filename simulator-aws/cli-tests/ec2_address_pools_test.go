package aws_cli_test

import (
	"encoding/binary"
	"net"
	"strings"
	"testing"
)

// TestEC2CLI_AllocateAddressFromPools expects allocate-address to hand out the
// addresses of a BYOIP public IPv4 pool and of a public IPAM pool, and
// release-address to give them back.
func TestEC2CLI_AllocateAddressFromPools(t *testing.T) {
	t.Parallel()
	const cidr = "198.18.42.0/24"
	runCLI(t, awsCLI("ec2", "provision-byoip-cidr", "--cidr", cidr))
	t.Cleanup(func() { _ = awsCLI("ec2", "deprovision-byoip-cidr", "--cidr", cidr).Run() })
	pool := strings.TrimSpace(runCLI(t, awsCLI("ec2", "describe-public-ipv4-pools",
		"--query", "PublicIpv4Pools[?PoolAddressRanges[?FirstAddress=='198.18.42.0']] | [0].PoolId", "--output", "text")))

	allocate := func(args ...string) []string {
		t.Helper()
		out := strings.Fields(runCLI(t, awsCLI(append([]string{"ec2", "allocate-address"}, append(args,
			"--query", "[AllocationId,PublicIp,PublicIpv4Pool]", "--output", "text")...)...)))
		if len(out) != 3 {
			t.Fatalf("allocate-address %v: got %q", args, out)
		}
		t.Cleanup(func() { _ = awsCLI("ec2", "release-address", "--allocation-id", out[0]).Run() })
		return out
	}
	first := allocate("--public-ipv4-pool", pool)
	if first[1] != "198.18.42.0" || first[2] != pool {
		t.Fatalf("first pool address: got %q", first)
	}
	chosen := allocate("--public-ipv4-pool", pool, "--address", "198.18.42.7")
	if chosen[1] != "198.18.42.7" {
		t.Fatalf("chosen pool address: got %q", chosen)
	}
	if out := runCLIExpectError(t, awsCLI("ec2", "allocate-address", "--public-ipv4-pool", pool, "--address", "198.18.42.7")); !strings.Contains(out, "InvalidAddress.NotFound") {
		t.Fatalf("allocating a held address: %s", out)
	}
	available := strings.TrimSpace(runCLI(t, awsCLI("ec2", "describe-public-ipv4-pools", "--pool-ids", pool,
		"--query", "PublicIpv4Pools[0].TotalAvailableAddressCount", "--output", "text")))
	if available != "254" {
		t.Fatalf("available addresses: got %s, want 254", available)
	}

	ipamPool := ec2cliPublicIpamPool(t, "byoip")
	runCLI(t, awsCLI("ec2", "provision-ipam-pool-cidr", "--ipam-pool-id", ipamPool, "--cidr", "198.18.43.0/29"))
	fromIpam := allocate("--ipam-pool-id", ipamPool)
	if fromIpam[1] != "198.18.43.0" || fromIpam[2] != ipamPool {
		t.Fatalf("IPAM pool address: got %q", fromIpam)
	}
	resourceType := strings.TrimSpace(runCLI(t, awsCLI("ec2", "get-ipam-pool-allocations", "--ipam-pool-id", ipamPool,
		"--query", "IpamPoolAllocations[?ResourceId=='"+fromIpam[0]+"'] | [0].ResourceType", "--output", "text")))
	if resourceType != "eip" {
		t.Fatalf("IPAM allocation resource type: got %q, want eip", resourceType)
	}
	runCLI(t, awsCLI("ec2", "release-address", "--allocation-id", fromIpam[0]))
	left := strings.TrimSpace(runCLI(t, awsCLI("ec2", "get-ipam-pool-allocations", "--ipam-pool-id", ipamPool,
		"--query", "length(IpamPoolAllocations)", "--output", "text")))
	if left != "0" {
		t.Fatalf("allocations after release: got %s, want 0", left)
	}
	if out := runCLIExpectError(t, awsCLI("ec2", "release-address", "--allocation-id", fromIpam[0])); !strings.Contains(out, "InvalidAllocationID.NotFound") {
		t.Fatalf("releasing a released address: %s", out)
	}
}

// TestEC2CLI_AmazonOwnedIpamPoolCidr runs the sequential Elastic IP address
// tutorial's commands: provision-ipam-pool-cidr with --netmask-length answers
// pending-provision, get-ipam-pool-cidrs shows the Amazon-owned block, and
// allocate-address hands its addresses out in order.
func TestEC2CLI_AmazonOwnedIpamPoolCidr(t *testing.T) {
	t.Parallel()
	pool := ec2cliPublicIpamPool(t, "amazon")
	pending := strings.Fields(runCLI(t, awsCLI("ec2", "provision-ipam-pool-cidr", "--ipam-pool-id", pool, "--netmask-length", "29",
		"--query", "IpamPoolCidr.[State,NetmaskLength,Cidr]", "--output", "text")))
	if len(pending) != 3 || pending[0] != "pending-provision" || pending[1] != "29" || pending[2] != "None" {
		t.Fatalf("provision-ipam-pool-cidr: got %q, want pending-provision 29 None", pending)
	}
	provisioned := strings.Fields(runCLI(t, awsCLI("ec2", "get-ipam-pool-cidrs", "--ipam-pool-id", pool,
		"--query", "IpamPoolCidrs[0].[State,Cidr]", "--output", "text")))
	if len(provisioned) != 2 || provisioned[0] != "provisioned" {
		t.Fatalf("get-ipam-pool-cidrs: got %q", provisioned)
	}
	_, block, err := net.ParseCIDR(provisioned[1])
	if err != nil || block.String() != provisioned[1] {
		t.Fatalf("the Amazon-owned CIDR %q is not a block of its own: %v", provisioned[1], err)
	}
	start := binary.BigEndian.Uint32(block.IP.To4())
	for i := uint32(0); i < 2; i++ {
		out := strings.Fields(runCLI(t, awsCLI("ec2", "allocate-address", "--ipam-pool-id", pool,
			"--query", "[AllocationId,PublicIp]", "--output", "text")))
		if len(out) != 2 {
			t.Fatalf("allocate-address: got %q", out)
		}
		t.Cleanup(func() { _ = awsCLI("ec2", "release-address", "--allocation-id", out[0]).Run() })
		want := make(net.IP, 4)
		binary.BigEndian.PutUint32(want, start+i)
		if out[1] != want.String() {
			t.Fatalf("address %d: got %s, want %s", i, out[1], want)
		}
	}
}

// TestEC2CLI_NatGatewayHoldsItsAddress expects the address a NAT gateway uses
// to show the gateway's interface and to refuse release-address until the
// gateway is deleted.
func TestEC2CLI_NatGatewayHoldsItsAddress(t *testing.T) {
	t.Parallel()
	vpc := strings.TrimSpace(runCLI(t, awsCLI("ec2", "create-vpc", "--cidr-block", "10.240.0.0/16", "--query", "Vpc.VpcId", "--output", "text")))
	subnet := strings.TrimSpace(runCLI(t, awsCLI("ec2", "create-subnet", "--vpc-id", vpc, "--cidr-block", "10.240.1.0/24",
		"--query", "Subnet.SubnetId", "--output", "text")))
	allocID := strings.TrimSpace(runCLI(t, awsCLI("ec2", "allocate-address", "--domain", "vpc", "--query", "AllocationId", "--output", "text")))
	t.Cleanup(func() { _ = awsCLI("ec2", "release-address", "--allocation-id", allocID).Run() })
	natID := strings.TrimSpace(runCLI(t, awsCLI("ec2", "create-nat-gateway", "--subnet-id", subnet, "--allocation-id", allocID,
		"--query", "NatGateway.NatGatewayId", "--output", "text")))
	runCLI(t, awsCLI("ec2", "wait", "nat-gateway-available", "--nat-gateway-ids", natID))
	natENI := strings.TrimSpace(runCLI(t, awsCLI("ec2", "describe-nat-gateways", "--nat-gateway-ids", natID,
		"--query", "NatGateways[0].NatGatewayAddresses[0].NetworkInterfaceId", "--output", "text")))
	addressENI := strings.TrimSpace(runCLI(t, awsCLI("ec2", "describe-addresses", "--allocation-ids", allocID,
		"--query", "Addresses[0].NetworkInterfaceId", "--output", "text")))
	if addressENI != natENI {
		t.Fatalf("address interface: got %q, want the NAT gateway's %q", addressENI, natENI)
	}
	if out := runCLIExpectError(t, awsCLI("ec2", "release-address", "--allocation-id", allocID)); !strings.Contains(out, "InvalidIPAddress.InUse") {
		t.Fatalf("releasing a NAT gateway's address: %s", out)
	}
	managed := strings.TrimSpace(runCLI(t, awsCLI("ec2", "describe-network-interfaces",
		"--filters", "Name=requester-managed,Values=true", "Name=subnet-id,Values="+subnet,
		"--query", "NetworkInterfaces[].[NetworkInterfaceId,InterfaceType,RequesterManaged,Description]", "--output", "text")))
	if want := natENI + "\tnat_gateway\tTrue\tInterface for NAT Gateway " + natID; managed != want {
		t.Fatalf("NAT gateway interface: got %q, want %q", managed, want)
	}
	runCLI(t, awsCLI("ec2", "delete-nat-gateway", "--nat-gateway-id", natID))
	runCLI(t, awsCLI("ec2", "wait", "nat-gateway-deleted", "--nat-gateway-ids", natID))
	if out := runCLIExpectError(t, awsCLI("ec2", "describe-network-interfaces", "--network-interface-ids", natENI)); !strings.Contains(out, "InvalidNetworkInterfaceID.NotFound") {
		t.Fatalf("describing a deleted NAT gateway's interface: %s", out)
	}
	runCLI(t, awsCLI("ec2", "release-address", "--allocation-id", allocID))
}
