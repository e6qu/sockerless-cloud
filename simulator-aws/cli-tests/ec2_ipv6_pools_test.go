package aws_cli_test

import (
	"strings"
	"testing"
)

// TestEC2CLI_Ipv6ByoipPool expects provision-byoip-cidr to make an IPv6 range
// an IPv6 pool that create-vpc takes VPC blocks from, listed by
// get-associated-ipv6-pool-cidrs.
func TestEC2CLI_Ipv6ByoipPool(t *testing.T) {
	t.Parallel()
	const cidr = "2001:db8:4120::/48"
	pool := strings.TrimSpace(runCLI(t, awsCLI("ec2", "provision-byoip-cidr", "--cidr", cidr,
		"--pool-tag-specifications", "ResourceType=ipv6pool-ec2,Tags=[{Key=range,Value=cli}]",
		"--query", "ByoipCidr.StatusMessage", "--output", "text")))
	t.Cleanup(func() { _ = awsCLI("ec2", "deprovision-byoip-cidr", "--cidr", cidr).Run() })
	if !strings.HasPrefix(pool, "ipv6pool-ec2-") {
		t.Fatalf("provision-byoip-cidr status message: got %q, want the pool ID", pool)
	}
	described := strings.TrimSpace(runCLI(t, awsCLI("ec2", "describe-ipv6-pools", "--filters", "Name=tag:range,Values=cli",
		"--query", "Ipv6Pools[].[PoolId,PoolCidrBlocks[0].Cidr]", "--output", "text")))
	if described != pool+"\t"+cidr {
		t.Fatalf("describe-ipv6-pools: got %q", described)
	}

	vpc := strings.Fields(runCLI(t, awsCLI("ec2", "create-vpc", "--cidr-block", "10.122.0.0/16", "--ipv6-pool", pool,
		"--query", "Vpc.[VpcId,Ipv6CidrBlockAssociationSet[0].Ipv6CidrBlock]", "--output", "text")))
	if len(vpc) != 2 || vpc[1] != "2001:db8:4120::/56" {
		t.Fatalf("create-vpc from the pool: got %q", vpc)
	}
	t.Cleanup(func() { _ = awsCLI("ec2", "delete-vpc", "--vpc-id", vpc[0]).Run() })
	held := strings.TrimSpace(runCLI(t, awsCLI("ec2", "get-associated-ipv6-pool-cidrs", "--pool-id", pool,
		"--query", "Ipv6CidrAssociations[].[Ipv6Cidr,AssociatedResource]", "--output", "text")))
	if held != "2001:db8:4120::/56\t"+vpc[0] {
		t.Fatalf("get-associated-ipv6-pool-cidrs: got %q", held)
	}
	if out := runCLIExpectError(t, awsCLI("ec2", "create-vpc", "--cidr-block", "10.123.0.0/16", "--ipv6-pool", pool,
		"--ipv6-cidr-block", "2001:db8:4120::/56")); !strings.Contains(out, "InvalidParameterValue") {
		t.Fatalf("create-vpc on a held block: %s", out)
	}
	if out := runCLIExpectError(t, awsCLI("ec2", "provision-byoip-cidr", "--cidr", "2001:db8:4220::/52")); !strings.Contains(out, "InvalidParameterValue") {
		t.Fatalf("provision-byoip-cidr of a /52: %s", out)
	}
}
