package aws_cli_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAPIGateway_ListPagingFiltersAndModelRefs_CLI(t *testing.T) {
	t.Parallel()
	out := runCLI(t, awsCLI("apigateway", "create-rest-api", "--name", "cli-paging-api"))
	var api struct {
		ID             string `json:"id"`
		RootResourceID string `json:"rootResourceId"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &api))
	t.Cleanup(func() { runCLIIgnore(awsCLI("apigateway", "delete-rest-api", "--rest-api-id", api.ID)) })
	for i := range 4 {
		runCLI(t, awsCLI("apigateway", "create-model", "--rest-api-id", api.ID, "--name", fmt.Sprintf("Cli%d", i),
			"--content-type", "application/json", "--schema", `{"type":"object"}`))
	}

	// The CLI follows `position` through every page of two.
	names := runCLI(t, awsCLI("apigateway", "get-models", "--rest-api-id", api.ID, "--page-size", "2",
		"--query", "items[].name", "--output", "text"))
	assert.ElementsMatch(t, []string{"Cli0", "Cli1", "Cli2", "Cli3", "Empty", "Error"}, strings.Fields(names))

	page := runCLI(t, awsCLI("apigateway", "get-models", "--rest-api-id", api.ID, "--max-items", "3"))
	var first struct {
		Items     []json.RawMessage `json:"items"`
		NextToken string            `json:"NextToken"`
	}
	require.NoError(t, json.Unmarshal([]byte(page), &first))
	assert.Len(t, first.Items, 3)
	assert.NotEmpty(t, first.NextToken)

	assert.Contains(t, runCLIExpectError(t, awsCLI("apigateway", "put-method", "--rest-api-id", api.ID,
		"--resource-id", api.RootResourceID, "--http-method", "POST", "--authorization-type", "NONE",
		"--request-models", "application/json=Missing")), "Invalid model identifier specified")
	runCLI(t, awsCLI("apigateway", "put-method", "--rest-api-id", api.ID,
		"--resource-id", api.RootResourceID, "--http-method", "POST", "--authorization-type", "NONE",
		"--request-models", "application/json=Empty"))
	assert.Contains(t, runCLIExpectError(t, awsCLI("apigateway", "delete-model", "--rest-api-id", api.ID,
		"--model-name", "Empty")), "Cannot delete model 'Empty', is referenced in method request: //POST")
	runCLI(t, awsCLI("apigateway", "delete-method", "--rest-api-id", api.ID,
		"--resource-id", api.RootResourceID, "--http-method", "POST"))
	runCLI(t, awsCLI("apigateway", "delete-model", "--rest-api-id", api.ID, "--model-name", "Empty"))

	name := uniquename.New("cli-filter-key")
	keyOut := runCLI(t, awsCLI("apigateway", "create-api-key", "--name", name, "--customer-id", "cli-customer", "--enabled"))
	var key struct {
		ID    string `json:"id"`
		Value string `json:"value"`
	}
	require.NoError(t, json.Unmarshal([]byte(keyOut), &key))
	t.Cleanup(func() { runCLIIgnore(awsCLI("apigateway", "delete-api-key", "--api-key", key.ID)) })
	require.NotEmpty(t, key.Value)
	assert.Equal(t, "None", strings.TrimSpace(runCLI(t, awsCLI("apigateway", "get-api-key", "--api-key", key.ID,
		"--query", "value", "--output", "text"))))
	assert.Equal(t, key.Value, strings.TrimSpace(runCLI(t, awsCLI("apigateway", "get-api-key", "--api-key", key.ID,
		"--include-value", "--query", "value", "--output", "text"))))
	assert.Equal(t, key.ID, strings.TrimSpace(runCLI(t, awsCLI("apigateway", "get-api-keys", "--name-query", name,
		"--customer-id", "cli-customer", "--query", "items[].id", "--output", "text"))))
}
