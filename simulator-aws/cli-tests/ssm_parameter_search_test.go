package aws_cli_test

import (
	"testing"

	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSSMCLI_DescribeParametersFilters expects aws ssm describe-parameters to
// filter by path, name, type and tag, the default key to name a SecureString
// without one, and get-parameter to read a parameter by its ARN.
func TestSSMCLI_DescribeParametersFilters(t *testing.T) {
	t.Parallel()
	root := "/" + uniquename.New("cli-search")
	db, token := root+"/app/db", root+"/app/token"
	for _, name := range []string{db, token} {
		t.Cleanup(func() { _ = awsCLI("ssm", "delete-parameter", "--name", name).Run() })
	}
	runCLI(t, awsCLI("ssm", "put-parameter", "--name", db, "--type", "String", "--value", "db",
		"--tags", "Key=env,Value=prod", "--output", "json"))
	runCLI(t, awsCLI("ssm", "put-parameter", "--name", token, "--type", "SecureString", "--value", "secret", "--output", "json"))

	type described struct {
		Parameters []struct {
			Name  string `json:"Name"`
			ARN   string `json:"ARN"`
			KeyId string `json:"KeyId"`
		} `json:"Parameters"`
	}
	names := func(filters ...string) []string {
		var out described
		parseJSON(t, runCLI(t, awsCLI(append(append([]string{"ssm", "describe-parameters", "--parameter-filters"}, filters...),
			"--output", "json")...)), &out)
		var names []string
		for _, p := range out.Parameters {
			names = append(names, p.Name)
		}
		return names
	}
	assert.ElementsMatch(t, []string{db, token}, names("Key=Path,Values="+root+",Option=Recursive"))
	assert.Empty(t, names("Key=Path,Values="+root))
	assert.Equal(t, []string{token}, names("Key=Name,Option=Contains,Values=token", "Key=Path,Values="+root+"/app"))
	assert.Equal(t, []string{db}, names("Key=tag:env,Values=prod", "Key=Path,Values="+root+"/app"))
	assert.Equal(t, []string{token}, names("Key=Type,Values=SecureString", "Key=Path,Values="+root+"/app"))

	var secure described
	parseJSON(t, runCLI(t, awsCLI("ssm", "describe-parameters", "--parameter-filters", "Key=Name,Values="+token,
		"--output", "json")), &secure)
	require.Len(t, secure.Parameters, 1)
	assert.Equal(t, "alias/aws/ssm", secure.Parameters[0].KeyId)

	var byARN struct {
		Parameter struct {
			Name  string `json:"Name"`
			Value string `json:"Value"`
		} `json:"Parameter"`
	}
	parseJSON(t, runCLI(t, awsCLI("ssm", "get-parameter", "--name", secure.Parameters[0].ARN, "--with-decryption",
		"--output", "json")), &byARN)
	assert.Equal(t, token, byARN.Parameter.Name)
	assert.Equal(t, "secret", byARN.Parameter.Value)

	assert.Contains(t, runCLIExpectError(t, awsCLI("ssm", "describe-parameters", "--parameter-filters",
		"Key=Label,Values=Production")), "InvalidFilterKey")
}
