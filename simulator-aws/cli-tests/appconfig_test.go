package aws_cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAppConfigCLI(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	var app struct{ Id string }
	parseJSON(t, runCLI(t, awsCLI("appconfig", "create-application", "--name", "cli-orders", "--tags", "team=web", "--output", "json")), &app)
	var env struct{ Id, State string }
	parseJSON(t, runCLI(t, awsCLI("appconfig", "create-environment", "--application-id", app.Id, "--name", "Beta", "--output", "json")), &env)
	assert.Equal(t, "READY_FOR_DEPLOYMENT", env.State)
	var profile struct{ Id, Type string }
	parseJSON(t, runCLI(t, awsCLI("appconfig", "create-configuration-profile", "--application-id", app.Id, "--name", "settings",
		"--location-uri", "hosted", "--output", "json")), &profile)
	assert.Equal(t, "AWS.Freeform", profile.Type)

	content := filepath.Join(dir, "settings.json")
	require.NoError(t, os.WriteFile(content, []byte(`{"theme":"dark"}`), 0o600))
	var version struct{ VersionNumber int }
	parseJSON(t, runCLI(t, awsCLI("appconfig", "create-hosted-configuration-version", "--application-id", app.Id,
		"--configuration-profile-id", profile.Id, "--content", "fileb://"+content, "--content-type", "application/json",
		filepath.Join(dir, "created.json"), "--output", "json")), &version)
	assert.Equal(t, 1, version.VersionNumber)
	created, err := os.ReadFile(filepath.Join(dir, "created.json"))
	require.NoError(t, err)
	assert.JSONEq(t, `{"theme":"dark"}`, string(created))
	runCLI(t, awsCLI("appconfig", "get-hosted-configuration-version", "--application-id", app.Id,
		"--configuration-profile-id", profile.Id, "--version-number", "1", filepath.Join(dir, "got.json")))
	runCLI(t, awsCLI("appconfig", "validate-configuration", "--application-id", app.Id,
		"--configuration-profile-id", profile.Id, "--configuration-version", "1"))

	var strategy struct{ Id string }
	parseJSON(t, runCLI(t, awsCLI("appconfig", "create-deployment-strategy", "--name", "cli-immediate",
		"--deployment-duration-in-minutes", "0", "--final-bake-time-in-minutes", "0", "--growth-factor", "100",
		"--replicate-to", "NONE", "--output", "json")), &strategy)
	var deployment struct {
		DeploymentNumber int
		State            string
	}
	parseJSON(t, runCLI(t, awsCLI("appconfig", "start-deployment", "--application-id", app.Id, "--environment-id", env.Id,
		"--deployment-strategy-id", strategy.Id, "--configuration-profile-id", profile.Id, "--configuration-version", "1",
		"--output", "json")), &deployment)
	assert.Equal(t, "COMPLETE", deployment.State)
	var events []string
	parseJSON(t, runCLI(t, awsCLI("appconfig", "get-deployment", "--application-id", app.Id, "--environment-id", env.Id, "--deployment-number", "1",
		"--query", "EventLog[].Description", "--output", "json")), &events)
	assert.Equal(t, []string{"Deployment completed", "Deployment bake time started", "Configuration available to 100.00% of clients", "Deployment started"}, events)
	var deployments struct{ Items []struct{ State string } }
	parseJSON(t, runCLI(t, awsCLI("appconfig", "list-deployments", "--application-id", app.Id, "--environment-id", env.Id, "--output", "json")), &deployments)
	require.Len(t, deployments.Items, 1)
	var strategies struct{ Items []struct{ Id string } }
	parseJSON(t, runCLI(t, awsCLI("appconfig", "list-deployment-strategies", "--output", "json")), &strategies)
	assert.NotEmpty(t, strategies.Items)

	var session struct{ InitialConfigurationToken string }
	parseJSON(t, runCLI(t, awsCLI("appconfigdata", "start-configuration-session", "--application-identifier", "cli-orders",
		"--environment-identifier", "Beta", "--configuration-profile-identifier", "settings", "--output", "json")), &session)
	latest := filepath.Join(dir, "latest.json")
	var poll struct {
		NextPollConfigurationToken string
		ContentType                string
	}
	parseJSON(t, runCLI(t, awsCLI("appconfigdata", "get-latest-configuration", "--configuration-token", session.InitialConfigurationToken,
		latest, "--output", "json")), &poll)
	assert.NotEmpty(t, poll.NextPollConfigurationToken)
	assert.Equal(t, "application/json", poll.ContentType)
	served, err := os.ReadFile(latest)
	require.NoError(t, err)
	assert.JSONEq(t, `{"theme":"dark"}`, string(served))

	var flags struct{ Id string }
	parseJSON(t, runCLI(t, awsCLI("appconfig", "create-configuration-profile", "--application-id", app.Id, "--name", "flags",
		"--location-uri", "hosted", "--type", "AWS.AppConfig.FeatureFlags", "--output", "json")), &flags)
	refused := runCLIExpectError(t, awsCLI("appconfig", "get-configuration", "--application", app.Id, "--environment", env.Id,
		"--configuration", flags.Id, "--client-id", "cli-host", filepath.Join(dir, "legacy.json")))
	assert.Contains(t, refused, "BadRequestException")

	var settings struct {
		DeletionProtection struct{ ProtectionPeriodInMinutes int }
	}
	parseJSON(t, runCLI(t, awsCLI("appconfig", "get-account-settings", "--output", "json")), &settings)
	assert.Positive(t, settings.DeletionProtection.ProtectionPeriodInMinutes)

	arn := "arn:aws:appconfig:us-east-1:" + cliAppConfigAccount(t) + ":application/" + app.Id
	runCLI(t, awsCLI("appconfig", "tag-resource", "--resource-arn", arn, "--tags", "stage=beta"))
	var tags struct{ Tags map[string]string }
	parseJSON(t, runCLI(t, awsCLI("appconfig", "list-tags-for-resource", "--resource-arn", arn, "--output", "json")), &tags)
	assert.Equal(t, map[string]string{"team": "web", "stage": "beta"}, tags.Tags)
	runCLI(t, awsCLI("appconfig", "untag-resource", "--resource-arn", arn, "--tag-keys", "team"))

	runCLI(t, awsCLI("appconfig", "delete-environment", "--application-id", app.Id, "--environment-id", env.Id))
	runCLI(t, awsCLI("appconfig", "delete-hosted-configuration-version", "--application-id", app.Id,
		"--configuration-profile-id", profile.Id, "--version-number", "1"))
	runCLI(t, awsCLI("appconfig", "delete-configuration-profile", "--application-id", app.Id, "--configuration-profile-id", profile.Id))
	runCLI(t, awsCLI("appconfig", "delete-deployment-strategy", "--deployment-strategy-id", strategy.Id))
	runCLI(t, awsCLI("appconfig", "delete-application", "--application-id", app.Id))
	out := runCLIExpectError(t, awsCLI("appconfig", "get-application", "--application-id", app.Id))
	assert.Contains(t, out, "ResourceNotFoundException")
}

func cliAppConfigAccount(t *testing.T) string {
	t.Helper()
	var identity struct{ Account string }
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("sts", "get-caller-identity", "--output", "json"))), &identity))
	return identity.Account
}
