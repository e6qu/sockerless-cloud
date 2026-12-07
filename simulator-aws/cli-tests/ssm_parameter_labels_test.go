package aws_cli_test

import (
	"fmt"
	"testing"

	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSSMCLI_ParameterLabelSelectors expects aws ssm to read a labeled version
// by name:label, find it with the Label filter of get-parameters-by-path, and
// refuse an eleventh label on one version.
func TestSSMCLI_ParameterLabelSelectors(t *testing.T) {
	t.Parallel()
	path := "/" + uniquename.New("cli-labels")
	name := path + "/endpoint"
	t.Cleanup(func() { _ = awsCLI("ssm", "delete-parameter", "--name", name).Run() })
	runCLI(t, awsCLI("ssm", "put-parameter", "--name", name, "--type", "String", "--value", "june", "--output", "json"))
	runCLI(t, awsCLI("ssm", "put-parameter", "--name", name, "--type", "String", "--value", "july", "--overwrite", "--output", "json"))

	var labeled struct {
		ParameterVersion int64    `json:"ParameterVersion"`
		InvalidLabels    []string `json:"InvalidLabels"`
	}
	parseJSON(t, runCLI(t, awsCLI("ssm", "label-parameter-version", "--name", name, "--parameter-version", "1",
		"--labels", "Production", "ssmReserved", "--output", "json")), &labeled)
	assert.Equal(t, int64(1), labeled.ParameterVersion)
	assert.Equal(t, []string{"ssmReserved"}, labeled.InvalidLabels)

	var selected struct {
		Parameter struct {
			Value    string `json:"Value"`
			Version  int64  `json:"Version"`
			Selector string `json:"Selector"`
		} `json:"Parameter"`
	}
	parseJSON(t, runCLI(t, awsCLI("ssm", "get-parameter", "--name", name+":Production", "--output", "json")), &selected)
	assert.Equal(t, "june", selected.Parameter.Value)
	assert.Equal(t, int64(1), selected.Parameter.Version)
	assert.Equal(t, ":Production", selected.Parameter.Selector)

	var byPath struct {
		Parameters []struct {
			Value   string `json:"Value"`
			Version int64  `json:"Version"`
		} `json:"Parameters"`
	}
	parseJSON(t, runCLI(t, awsCLI("ssm", "get-parameters-by-path", "--path", path,
		"--parameter-filters", "Key=Label,Values=Production,Option=Equals", "--output", "json")), &byPath)
	require.Len(t, byPath.Parameters, 1)
	assert.Equal(t, "june", byPath.Parameters[0].Value)

	assert.Contains(t, runCLIExpectError(t, awsCLI("ssm", "get-parameter", "--name", name+":7")), "ParameterVersionNotFound")

	labels := []string{"label-parameter-version", "--name", name, "--parameter-version", "2", "--labels"}
	for i := range 10 {
		labels = append(labels, fmt.Sprintf("label-%d", i))
	}
	runCLI(t, awsCLI(append([]string{"ssm"}, append(labels, "--output", "json")...)...))
	assert.Contains(t, runCLIExpectError(t, awsCLI("ssm", "label-parameter-version", "--name", name,
		"--parameter-version", "2", "--labels", "eleventh")), "ParameterVersionLabelLimitExceeded")

	var removed struct {
		RemovedLabels []string `json:"RemovedLabels"`
	}
	parseJSON(t, runCLI(t, awsCLI("ssm", "unlabel-parameter-version", "--name", name, "--parameter-version", "1",
		"--labels", "Production", "--output", "json")), &removed)
	assert.Equal(t, []string{"Production"}, removed.RemovedLabels)
	var history struct {
		Parameters []struct {
			Version int64    `json:"Version"`
			Labels  []string `json:"Labels"`
		} `json:"Parameters"`
	}
	parseJSON(t, runCLI(t, awsCLI("ssm", "get-parameter-history", "--name", name, "--output", "json")), &history)
	require.Len(t, history.Parameters, 2)
	assert.Empty(t, history.Parameters[0].Labels)
	assert.Len(t, history.Parameters[1].Labels, 10)
}
