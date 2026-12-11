package aws_cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAPIGateway_ExportYAMLAndApiSummary_CLI(t *testing.T) {
	t.Parallel()
	apiID, stage := apigwCLINewAPIWithStage(t, "cli-export-yaml-api")

	stageOut := runCLI(t, awsCLI("apigateway", "get-stage", "--rest-api-id", apiID, "--stage-name", stage))
	var st struct {
		DeploymentID string `json:"deploymentId"`
	}
	require.NoError(t, json.Unmarshal([]byte(stageOut), &st))
	depOut := runCLI(t, awsCLI("apigateway", "get-deployment",
		"--rest-api-id", apiID, "--deployment-id", st.DeploymentID, "--embed", "apisummary"))
	var dep struct {
		APISummary map[string]map[string]struct {
			AuthorizationType string `json:"authorizationType"`
			APIKeyRequired    bool   `json:"apiKeyRequired"`
		} `json:"apiSummary"`
	}
	require.NoError(t, json.Unmarshal([]byte(depOut), &dep))
	assert.Equal(t, "NONE", dep.APISummary["/"]["GET"].AuthorizationType)

	out := filepath.Join(t.TempDir(), "export.yaml")
	runCLI(t, awsCLI("apigateway", "get-export",
		"--rest-api-id", apiID, "--stage-name", stage, "--export-type", "oas30",
		"--parameters", "extensions=apigateway", "--accepts", "application/yaml", out,
	))
	body, err := os.ReadFile(out)
	require.NoError(t, err)
	assert.Contains(t, string(body), "openapi: 3.0.1")
	assert.Contains(t, string(body), "x-amazon-apigateway-integration:")
	assert.Contains(t, string(body), "type: mock")

	assert.Contains(t, runCLIExpectError(t, awsCLI("apigateway", "get-export",
		"--rest-api-id", apiID, "--stage-name", "missing", "--export-type", "oas30",
		filepath.Join(t.TempDir(), "missing.json"),
	)), "NotFoundException")
}
