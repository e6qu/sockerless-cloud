package aws_cli_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestLambda_VpcConfigIpv6AllowedForDualStack_CLI joins a function to a
// dual-stack subnet with Ipv6AllowedForDualStack=true, reads the option back
// with get-function-configuration, and sees update-function-configuration
// refuse it for a subnet without an IPv6 range.
func TestLambda_VpcConfigIpv6AllowedForDualStack_CLI(t *testing.T) {
	t.Parallel()
	vpcID, subnetID, _ := cliDualStackSubnet(t, "10.232")
	v4only := strings.TrimSpace(runCLI(t, awsCLI("ec2", "create-subnet", "--vpc-id", vpcID, "--cidr-block", "10.232.2.0/24",
		"--query", "Subnet.SubnetId", "--output", "text")))
	t.Cleanup(func() {
		runCLI(t, awsCLI("ec2", "delete-subnet", "--subnet-id", subnetID))
		runCLI(t, awsCLI("ec2", "delete-subnet", "--subnet-id", v4only))
		runCLI(t, awsCLI("ec2", "delete-vpc", "--vpc-id", vpcID))
	})

	fnName := "cli-vpc-ipv6-fn"
	runCLI(t, awsCLI("lambda", "create-function",
		"--function-name", fnName,
		"--package-type", "Image",
		"--role", cliServiceRole(t, "lambda.amazonaws.com"),
		"--code", "ImageUri="+lambdaHandlerImageName,
		"--architectures", nativeLambdaArchitecture(),
		"--vpc-config", "Ipv6AllowedForDualStack=true,SubnetIds="+subnetID,
	))
	t.Cleanup(func() { runCLI(t, awsCLI("lambda", "delete-function", "--function-name", fnName)) })
	assert.Equal(t, "True", strings.TrimSpace(runCLI(t, awsCLI("lambda", "get-function-configuration",
		"--function-name", fnName, "--query", "VpcConfig.Ipv6AllowedForDualStack", "--output", "text"))))

	out := runCLIExpectError(t, awsCLI("lambda", "update-function-configuration",
		"--function-name", fnName,
		"--vpc-config", "Ipv6AllowedForDualStack=true,SubnetIds="+v4only,
	))
	assert.Contains(t, out, "InvalidParameterValueException")
}
