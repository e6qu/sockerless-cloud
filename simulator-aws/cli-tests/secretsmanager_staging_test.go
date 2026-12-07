package aws_cli_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestSecretsManagerCLI_ClientRequestTokenAndStagingLabels expects
// --client-request-token to name the version and make a retry idempotent,
// --version-stages AWSPENDING to leave AWSCURRENT in place, and
// update-secret-version-stage to move AWSCURRENT only with
// --remove-from-version-id naming the version that holds it.
func TestSecretsManagerCLI_ClientRequestTokenAndStagingLabels(t *testing.T) {
	t.Parallel()
	name := smCLIName("cli-staging")
	smCLICreate(t, name, "old")
	var current struct {
		VersionId string `json:"VersionId"`
	}
	parseJSON(t, runCLI(t, awsCLI("secretsmanager", "get-secret-value",
		"--secret-id", name, "--output", "json")), &current)

	token := "33333333-3333-4333-8333-333333333333"
	put := func(value string) *struct {
		VersionId     string   `json:"VersionId"`
		VersionStages []string `json:"VersionStages"`
	} {
		var out struct {
			VersionId     string   `json:"VersionId"`
			VersionStages []string `json:"VersionStages"`
		}
		parseJSON(t, runCLI(t, awsCLI("secretsmanager", "put-secret-value",
			"--secret-id", name, "--secret-string", value,
			"--client-request-token", token, "--version-stages", "AWSPENDING",
			"--output", "json")), &out)
		return &out
	}
	pending := put("new")
	assert.Equal(t, token, pending.VersionId)
	assert.Equal(t, []string{"AWSPENDING"}, pending.VersionStages)
	assert.Equal(t, token, put("new").VersionId, "a retry with the same token and value is ignored")

	refused := runCLIExpectError(t, awsCLI("secretsmanager", "put-secret-value",
		"--secret-id", name, "--secret-string", "changed", "--client-request-token", token))
	assert.Contains(t, refused, "ResourceExistsException")

	var value struct {
		SecretString string `json:"SecretString"`
	}
	parseJSON(t, runCLI(t, awsCLI("secretsmanager", "get-secret-value",
		"--secret-id", name, "--output", "json")), &value)
	assert.Equal(t, "old", value.SecretString, "AWSPENDING leaves AWSCURRENT in place")

	refused = runCLIExpectError(t, awsCLI("secretsmanager", "update-secret-version-stage",
		"--secret-id", name, "--version-stage", "AWSCURRENT", "--move-to-version-id", token))
	assert.Contains(t, refused, "InvalidParameterException")

	runCLI(t, awsCLI("secretsmanager", "update-secret-version-stage",
		"--secret-id", name, "--version-stage", "AWSCURRENT",
		"--move-to-version-id", token, "--remove-from-version-id", current.VersionId))

	var described struct {
		VersionIdsToStages map[string][]string `json:"VersionIdsToStages"`
	}
	parseJSON(t, runCLI(t, awsCLI("secretsmanager", "describe-secret",
		"--secret-id", name, "--output", "json")), &described)
	assert.Equal(t, []string{"AWSPREVIOUS"}, described.VersionIdsToStages[current.VersionId])
	assert.ElementsMatch(t, []string{"AWSPENDING", "AWSCURRENT"}, described.VersionIdsToStages[token])

	parseJSON(t, runCLI(t, awsCLI("secretsmanager", "get-secret-value",
		"--secret-id", name, "--output", "json")), &value)
	assert.Equal(t, "new", value.SecretString)
}
