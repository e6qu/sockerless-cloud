package aws_cli_test

import (
	"strings"
	"testing"

	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
)

func TestECSCLI_CreateServiceClientToken(t *testing.T) {
	t.Parallel()
	cluster := uniquename.New("cli-token-cluster")
	runCLI(t, awsCLI("ecs", "create-cluster", "--cluster-name", cluster))
	t.Cleanup(func() { _ = awsCLI("ecs", "delete-cluster", "--cluster", cluster).Run() })
	family := uniquename.New("cli-token-task")
	runCLI(t, awsCLI("ecs", "register-task-definition", "--family", family,
		"--container-definitions", `[{"name":"app","image":"mirror.gcr.io/library/alpine:latest","memory":64}]`))

	token := uniquename.New("cli-svc-token")
	create := func(desired string) []string {
		return []string{"ecs", "create-service", "--cluster", cluster, "--service-name", "web",
			"--task-definition", family, "--desired-count", desired, "--client-token", token,
			"--query", "service.serviceArn", "--output", "text"}
	}
	first := strings.TrimSpace(runCLI(t, awsCLI(create("0")...)))
	cleanupCLIService(t, cluster, "web")
	retry := strings.TrimSpace(runCLI(t, awsCLI(create("0")...)))
	assert.Equal(t, first, retry, "a retry under the same client token answers the first service")

	out := runCLIExpectError(t, awsCLI(create("1")...))
	assert.Contains(t, out, "InvalidParameterException")
}
