package aws_cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAPIGateway_DocumentationPropagation_CLI documents an API with an API
// part and a general METHOD part, and reads their OpenAPI-compliant
// attributes back from the stage's export.
func TestAPIGateway_DocumentationPropagation_CLI(t *testing.T) {
	t.Parallel()
	apiID, stage := apigwCLINewAPIWithStage(t, "cli-doc-propagation-api")
	runCLI(t, awsCLI("apigateway", "create-documentation-part", "--rest-api-id", apiID,
		"--location", "type=API", "--properties", `{"info":{"description":"Documented by the CLI"},"my-info":"not OpenAPI"}`))
	runCLI(t, awsCLI("apigateway", "create-documentation-part", "--rest-api-id", apiID,
		"--location", "type=METHOD", "--properties", `{"summary":"Every method","x-team":"cli"}`))
	runCLI(t, awsCLI("apigateway", "create-documentation-version", "--rest-api-id", apiID,
		"--documentation-version", "1", "--stage-name", stage))

	out := filepath.Join(t.TempDir(), "export.json")
	runCLI(t, awsCLI("apigateway", "get-export", "--rest-api-id", apiID, "--stage-name", stage, "--export-type", "oas30", out))
	body, err := os.ReadFile(out)
	require.NoError(t, err)
	var doc struct {
		Info  struct{ Description string } `json:"info"`
		Mine  json.RawMessage              `json:"my-info"`
		Paths map[string]map[string]map[string]any
	}
	require.NoError(t, json.Unmarshal(body, &doc))
	assert.Equal(t, "Documented by the CLI", doc.Info.Description)
	assert.Nil(t, doc.Mine, "an attribute OpenAPI does not recognize stays out")
	assert.Equal(t, "Every method", doc.Paths["/"]["get"]["summary"], "the root GET inherits the general METHOD part")
	assert.Equal(t, "cli", doc.Paths["/"]["get"]["x-team"])
}
