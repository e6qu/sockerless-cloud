package aws_cli_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestEC2CLI_DescribeRefusesUnknownIDs expects the AWS CLI to report each
// describe of an unknown security group, allocation and public IP as the
// error Amazon EC2 documents.
func TestEC2CLI_DescribeRefusesUnknownIDs(t *testing.T) {
	t.Parallel()
	assert.Contains(t, runCLIExpectError(t, awsCLI("ec2", "describe-security-groups", "--group-ids", "sg-0123456789abcdef0")),
		"InvalidGroup.NotFound")
	assert.Contains(t, runCLIExpectError(t, awsCLI("ec2", "describe-addresses", "--allocation-ids", "eipalloc-0123456789abcdef0")),
		"InvalidAllocationID.NotFound")
	assert.Contains(t, runCLIExpectError(t, awsCLI("ec2", "describe-addresses", "--public-ips", "203.0.113.250")),
		"InvalidAddress.NotFound")
}
