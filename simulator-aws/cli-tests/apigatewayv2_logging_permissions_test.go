package aws_cli_test

import (
	"encoding/json"
	"os/exec"
	"testing"

	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAPIGatewayV2AccessLogPermissionsCLI turns on an HTTP API stage's
// access logging with create-stage and update-stage as a user that holds
// apigateway:* alone, which API Gateway refuses, and as one that also holds
// the log delivery permissions http-api-logging lists.
func TestAPIGatewayV2AccessLogPermissionsCLI(t *testing.T) {
	t.Parallel()
	userKey := func(name, policy string) func(*exec.Cmd) *exec.Cmd {
		user := uniquename.New(name)
		runCLI(t, awsCLI("iam", "create-user", "--user-name", user))
		t.Cleanup(func() { runCLIIgnore(awsCLI("iam", "delete-user", "--user-name", user)) })
		runCLI(t, awsCLI("iam", "put-user-policy", "--user-name", user, "--policy-name", "logging", "--policy-document", policy))
		var key struct {
			AccessKey struct {
				AccessKeyID     string `json:"AccessKeyId"`
				SecretAccessKey string `json:"SecretAccessKey"`
			} `json:"AccessKey"`
		}
		require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("iam", "create-access-key", "--user-name", user))), &key))
		return func(cmd *exec.Cmd) *exec.Cmd {
			cmd.Env = withCreds(cmd.Env, key.AccessKey.AccessKeyID, key.AccessKey.SecretAccessKey)
			return cmd
		}
	}
	gatewayOnly := userKey("cli-v2-logging-none", `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"apigateway:*","Resource":"*"}]}`)
	logger := userKey("cli-v2-logging-all", `{"Version":"2012-10-17","Statement":[
		{"Effect":"Allow","Action":"apigateway:*","Resource":"*"},
		{"Effect":"Allow","Action":["logs:CreateLogDelivery","logs:PutResourcePolicy","logs:UpdateLogDelivery","logs:DeleteLogDelivery",
			"logs:CreateLogGroup","logs:DescribeResourcePolicies","logs:GetLogDelivery","logs:ListLogDeliveries"],"Resource":"*"}]}`)

	var api struct {
		APIID string `json:"ApiId"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigatewayv2", "create-api", "--name", uniquename.New("cli-v2-logging"),
		"--protocol-type", "HTTP"))), &api))
	t.Cleanup(func() { runCLIIgnore(awsCLI("apigatewayv2", "delete-api", "--api-id", api.APIID)) })
	logs := "DestinationArn=arn:aws:logs:us-east-1:123456789012:log-group:cli-v2-logging,Format=$context.requestId"

	refused := runCLIExpectError(t, gatewayOnly(awsCLI("apigatewayv2", "create-stage", "--api-id", api.APIID, "--stage-name", "logged",
		"--access-log-settings", logs)))
	assert.Contains(t, refused, "BadRequestException")
	assert.Contains(t, refused, "Insufficient permissions to enable logging")
	runCLI(t, gatewayOnly(awsCLI("apigatewayv2", "create-stage", "--api-id", api.APIID, "--stage-name", "quiet")))
	assert.Contains(t, runCLIExpectError(t, gatewayOnly(awsCLI("apigatewayv2", "update-stage", "--api-id", api.APIID, "--stage-name", "quiet",
		"--access-log-settings", logs))), "Insufficient permissions to enable logging")

	runCLI(t, logger(awsCLI("apigatewayv2", "create-stage", "--api-id", api.APIID, "--stage-name", "logged", "--access-log-settings", logs)))
	runCLI(t, logger(awsCLI("apigatewayv2", "update-stage", "--api-id", api.APIID, "--stage-name", "quiet", "--access-log-settings", logs)))
}
