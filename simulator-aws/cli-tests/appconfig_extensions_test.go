package aws_cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAppConfigExtensionsCLI defines a custom extension that notifies an
// Amazon SQS queue at a deployment's start and completion, associates it
// with an application, deploys, and reads both messages off the queue, then
// manages the association and the extension through the rest of their
// operations.
func TestAppConfigExtensionsCLI(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	account := cliAppConfigAccount(t)
	var queue struct{ QueueUrl string }
	parseJSON(t, runCLI(t, awsCLI("sqs", "create-queue", "--queue-name", "cli-appconfig-ext", "--output", "json")), &queue)
	queueARN := "arn:aws:sqs:us-east-1:" + account + ":cli-appconfig-ext"
	policy, err := json.Marshal(map[string]string{"Policy": `{"Version":"2012-10-17","Statement":[{"Effect":"Allow",` +
		`"Principal":{"Service":"appconfig.amazonaws.com"},"Action":"sqs:SendMessage","Resource":"` + queueARN + `",` +
		`"Condition":{"StringEquals":{"aws:SourceAccount":"` + account + `"}}}]}`})
	require.NoError(t, err)
	runCLI(t, awsCLI("sqs", "set-queue-attributes", "--queue-url", queue.QueueUrl, "--attributes", string(policy)))

	actions := `{"ON_DEPLOYMENT_START":[{"Name":"started","Uri":"` + queueARN + `"}],"ON_DEPLOYMENT_COMPLETE":[{"Name":"completed","Uri":"` + queueARN + `"}]}`
	var ext struct {
		Id, Arn       string
		VersionNumber int
	}
	parseJSON(t, runCLI(t, awsCLI("appconfig", "create-extension", "--name", "cli-notify", "--actions", actions,
		"--parameters", "OWNER={Required=true}", "--output", "json")), &ext)
	assert.Equal(t, 1, ext.VersionNumber)
	var listed struct{ Items []struct{ Id string } }
	parseJSON(t, runCLI(t, awsCLI("appconfig", "list-extensions", "--output", "json")), &listed)
	var ids []string
	for _, item := range listed.Items {
		ids = append(ids, item.Id)
	}
	assert.Contains(t, ids, "AWS.AppConfig.DeploymentNotificationsToEventBridge")
	assert.Contains(t, ids, ext.Id)
	var updated struct{ Description string }
	parseJSON(t, runCLI(t, awsCLI("appconfig", "update-extension", "--extension-identifier", "cli-notify",
		"--description", "deployment notices", "--output", "json")), &updated)
	assert.Equal(t, "deployment notices", updated.Description)
	runCLI(t, awsCLI("appconfig", "get-extension", "--extension-identifier", ext.Arn))

	var app struct{ Id string }
	parseJSON(t, runCLI(t, awsCLI("appconfig", "create-application", "--name", "cli-ext-app", "--output", "json")), &app)
	var env struct{ Id string }
	parseJSON(t, runCLI(t, awsCLI("appconfig", "create-environment", "--application-id", app.Id, "--name", "Beta", "--output", "json")), &env)
	var profile struct{ Id string }
	parseJSON(t, runCLI(t, awsCLI("appconfig", "create-configuration-profile", "--application-id", app.Id, "--name", "settings",
		"--location-uri", "hosted", "--output", "json")), &profile)
	appARN := "arn:aws:appconfig:us-east-1:" + account + ":application/" + app.Id

	assert.Contains(t, runCLIExpectError(t, awsCLI("appconfig", "create-extension-association", "--extension-identifier", ext.Id,
		"--resource-identifier", appARN)), "BadRequestException", "an association gives every required parameter")
	var assoc struct {
		Id, Arn, ExtensionArn string
	}
	parseJSON(t, runCLI(t, awsCLI("appconfig", "create-extension-association", "--extension-identifier", "cli-notify",
		"--resource-identifier", appARN, "--parameters", "OWNER=web", "--output", "json")), &assoc)
	assert.Equal(t, ext.Arn, assoc.ExtensionArn)
	assert.Equal(t, "arn:aws:appconfig:us-east-1:"+account+":extensionassociation/"+assoc.Id, assoc.Arn)

	content := filepath.Join(dir, "settings.json")
	require.NoError(t, os.WriteFile(content, []byte(`{"theme":"dark"}`), 0o600))
	runCLI(t, awsCLI("appconfig", "create-hosted-configuration-version", "--application-id", app.Id,
		"--configuration-profile-id", profile.Id, "--content", "fileb://"+content, "--content-type", "application/json",
		filepath.Join(dir, "created.json")))
	var strategy struct{ Id string }
	parseJSON(t, runCLI(t, awsCLI("appconfig", "create-deployment-strategy", "--name", "cli-ext-immediate",
		"--deployment-duration-in-minutes", "0", "--final-bake-time-in-minutes", "0", "--growth-factor", "100",
		"--replicate-to", "NONE", "--output", "json")), &strategy)
	var deployment struct {
		AppliedExtensions []struct {
			ExtensionAssociationId string
			Parameters             map[string]string
		}
	}
	parseJSON(t, runCLI(t, awsCLI("appconfig", "start-deployment", "--application-id", app.Id, "--environment-id", env.Id,
		"--deployment-strategy-id", strategy.Id, "--configuration-profile-id", profile.Id, "--configuration-version", "1",
		"--output", "json")), &deployment)
	require.Len(t, deployment.AppliedExtensions, 1)
	assert.Equal(t, assoc.Id, deployment.AppliedExtensions[0].ExtensionAssociationId)

	var kinds []string
	for len(kinds) < 2 {
		var received struct {
			Messages []struct{ Body, ReceiptHandle string }
		}
		parseJSON(t, runCLI(t, awsCLI("sqs", "receive-message", "--queue-url", queue.QueueUrl, "--wait-time-seconds", "20",
			"--max-number-of-messages", "10", "--output", "json")), &received)
		require.NotEmpty(t, received.Messages, "the queue received %v of 2 messages", kinds)
		for _, m := range received.Messages {
			var body struct {
				Type       string
				Parameters map[string]string
			}
			require.NoError(t, json.Unmarshal([]byte(m.Body), &body))
			assert.Equal(t, map[string]string{"OWNER": "web"}, body.Parameters)
			kinds = append(kinds, body.Type)
			runCLI(t, awsCLI("sqs", "delete-message", "--queue-url", queue.QueueUrl, "--receipt-handle", m.ReceiptHandle))
		}
	}
	assert.ElementsMatch(t, []string{"OnDeploymentStart", "OnDeploymentComplete"}, kinds)

	var associations struct{ Items []struct{ Id string } }
	parseJSON(t, runCLI(t, awsCLI("appconfig", "list-extension-associations", "--resource-identifier", appARN, "--output", "json")), &associations)
	require.Len(t, associations.Items, 1)
	runCLI(t, awsCLI("appconfig", "update-extension-association", "--extension-association-id", assoc.Id, "--parameters", "OWNER=ops"))
	var got struct{ Parameters map[string]string }
	parseJSON(t, runCLI(t, awsCLI("appconfig", "get-extension-association", "--extension-association-id", assoc.Id, "--output", "json")), &got)
	assert.Equal(t, map[string]string{"OWNER": "ops"}, got.Parameters)
	runCLI(t, awsCLI("appconfig", "delete-extension-association", "--extension-association-id", assoc.Id))
	runCLI(t, awsCLI("appconfig", "delete-extension", "--extension-identifier", ext.Id))
	assert.Contains(t, runCLIExpectError(t, awsCLI("appconfig", "get-extension", "--extension-identifier", ext.Id)), "ResourceNotFoundException")
	runCLI(t, awsCLI("sqs", "delete-queue", "--queue-url", queue.QueueUrl))
}
