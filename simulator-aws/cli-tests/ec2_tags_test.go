package aws_cli_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func ec2CLIResourceTags(t *testing.T, id string) map[string]string {
	t.Helper()
	var out struct {
		Tags []struct {
			ResourceID   string `json:"ResourceId"`
			ResourceType string `json:"ResourceType"`
			Key          string `json:"Key"`
			Value        string `json:"Value"`
		} `json:"Tags"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("ec2", "describe-tags",
		"--filters", "Name=resource-id,Values="+id, "--output", "json"))), &out))
	tags := map[string]string{}
	for _, tag := range out.Tags {
		require.Equal(t, id, tag.ResourceID)
		tags[tag.Key] = tag.Value
	}
	return tags
}

// TestEC2CLI_TagsReachEveryResourceType tags a VPC, a subnet and a security
// group with create-tags, reads them back with describe-tags under each
// resource's type, and removes them with delete-tags as the model defines
// its Tags parameter.
func TestEC2CLI_TagsReachEveryResourceType(t *testing.T) {
	t.Parallel()
	q := func(args ...string) string { return strings.TrimSpace(runCLI(t, awsCLI(args...))) }
	vpc := q("ec2", "create-vpc", "--cidr-block", "10.215.0.0/16", "--query", "Vpc.VpcId", "--output", "text")
	subnet := q("ec2", "create-subnet", "--vpc-id", vpc, "--cidr-block", "10.215.1.0/24",
		"--query", "Subnet.SubnetId", "--output", "text")
	group := q("ec2", "create-security-group", "--group-name", "cli-tags-reach", "--description", "tags",
		"--vpc-id", vpc, "--query", "GroupId", "--output", "text")
	t.Cleanup(func() {
		_ = awsCLI("ec2", "delete-security-group", "--group-id", group).Run()
		_ = awsCLI("ec2", "delete-subnet", "--subnet-id", subnet).Run()
		_ = awsCLI("ec2", "delete-vpc", "--vpc-id", vpc).Run()
	})

	runCLI(t, awsCLI("ec2", "create-tags", "--resources", vpc, subnet, group,
		"--tags", "Key=env,Value=test", "Key=team,Value=infra"))
	for id, resourceType := range map[string]string{vpc: "vpc", subnet: "subnet", group: "security-group"} {
		require.Equal(t, map[string]string{"env": "test", "team": "infra"}, ec2CLIResourceTags(t, id))
		got := q("ec2", "describe-tags", "--filters", "Name=resource-id,Values="+id,
			"--query", "Tags[0].ResourceType", "--output", "text")
		require.Equal(t, resourceType, got)
	}
	require.Equal(t, "infra", q("ec2", "describe-vpcs", "--vpc-ids", vpc,
		"--query", "Vpcs[0].Tags[?Key=='team'].Value | [0]", "--output", "text"))

	runCLI(t, awsCLI("ec2", "delete-tags", "--resources", vpc, subnet, group, "--tags", "Key=team,Value=data"))
	require.Equal(t, map[string]string{"env": "test", "team": "infra"}, ec2CLIResourceTags(t, vpc),
		"a value that differs keeps the tag")
	runCLI(t, awsCLI("ec2", "delete-tags", "--resources", vpc, "--tags", "Key=team"))
	require.Equal(t, map[string]string{"env": "test"}, ec2CLIResourceTags(t, vpc))
	runCLI(t, awsCLI("ec2", "delete-tags", "--resources", subnet, group))
	require.Empty(t, ec2CLIResourceTags(t, subnet))
	require.Empty(t, ec2CLIResourceTags(t, group))

	out := runCLIExpectError(t, awsCLI("ec2", "create-tags", "--resources", "vpc-0000000000000dead",
		"--tags", "Key=env,Value=test"))
	require.Contains(t, out, "InvalidID")
}
