package aws_cli_test

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
)

// `aws ec2 run-instances --client-token` replays the reservation for a retry
// with the same parameters and refuses one with other parameters.
func TestEC2CLI_RunInstancesClientTokenReplaysAndRefusesAMismatch(t *testing.T) {
	t.Parallel()
	token := uniquename.New("cli-run-token")
	image := ec2AmazonLinuxAMI(t)
	run := func(instanceType string) *exec.Cmd {
		return awsCLI("ec2", "run-instances", "--image-id", image, "--instance-type", instanceType,
			"--client-token", token, "--query", "Instances[0].InstanceId", "--output", "text")
	}
	first := strings.TrimSpace(runCLI(t, run("t3.micro")))
	t.Cleanup(func() { _ = awsCLI("ec2", "terminate-instances", "--instance-ids", first).Run() })

	assert.Equal(t, first, strings.TrimSpace(runCLI(t, run("t3.micro"))), "the retry replays the reservation")
	assert.Contains(t, runCLIExpectError(t, run("t3.small")), "IdempotentParameterMismatch")
}
