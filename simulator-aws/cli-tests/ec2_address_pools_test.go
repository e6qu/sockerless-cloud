package aws_cli_test

import (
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

	ipamPool := ec2cliPublicIpamPool(t)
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
