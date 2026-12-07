package aws_cli_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSSMCLI_ParameterTiersAndPolicies expects aws ssm put-parameter to refuse
// a standard value over 4 KB and a policy on a standard parameter, to assign
// policies to an advanced parameter that describe-parameters reports Pending,
// and to keep the advanced tier through an update without --tier.
func TestSSMCLI_ParameterTiersAndPolicies(t *testing.T) {
	t.Parallel()
	name := "/" + uniquename.New("cli-tiers")
	t.Cleanup(func() { _ = awsCLI("ssm", "delete-parameter", "--name", name).Run() })
	expires := time.Now().Add(30 * 24 * time.Hour).UTC().Format("2006-01-02T15:04:05.000Z")
	policies := fmt.Sprintf(`[{"Type":"Expiration","Version":"1.0","Attributes":{"Timestamp":%q}},`+
		`{"Type":"NoChangeNotification","Version":"1.0","Attributes":{"After":"20","Unit":"Days"}}]`, expires)

	assert.Contains(t, runCLIExpectError(t, awsCLI("ssm", "put-parameter", "--name", name, "--type", "String",
		"--value", strings.Repeat("x", 5000))), "ValidationException")
	assert.Contains(t, runCLIExpectError(t, awsCLI("ssm", "put-parameter", "--name", name, "--type", "String",
		"--value", "v", "--tier", "Standard", "--policies", policies)), "ValidationException")
	assert.Contains(t, runCLIExpectError(t, awsCLI("ssm", "put-parameter", "--name", name, "--type", "String",
		"--value", "v", "--tier", "Advanced", "--policies", `[{"Type":"Rotation","Version":"1.0","Attributes":{}}]`)), "InvalidPolicyTypeException")

	var put struct {
		Version int64  `json:"Version"`
		Tier    string `json:"Tier"`
	}
	parseJSON(t, runCLI(t, awsCLI("ssm", "put-parameter", "--name", name, "--type", "String", "--value", strings.Repeat("x", 5000),
		"--tier", "Advanced", "--policies", policies, "--output", "json")), &put)
	assert.Equal(t, "Advanced", put.Tier)

	parseJSON(t, runCLI(t, awsCLI("ssm", "put-parameter", "--name", name, "--value", "small", "--overwrite", "--output", "json")), &put)
	assert.Equal(t, int64(2), put.Version)
	assert.Equal(t, "Advanced", put.Tier, "an update without --tier keeps the advanced tier")
	assert.Contains(t, runCLIExpectError(t, awsCLI("ssm", "put-parameter", "--name", name, "--value", "small",
		"--overwrite", "--tier", "Standard")), "ValidationException")

	var described struct {
		Parameters []struct {
			Tier     string `json:"Tier"`
			Policies []struct {
				PolicyType   string `json:"PolicyType"`
				PolicyStatus string `json:"PolicyStatus"`
			} `json:"Policies"`
		} `json:"Parameters"`
	}
	parseJSON(t, runCLI(t, awsCLI("ssm", "describe-parameters", "--parameter-filters", "Key=Name,Values="+name, "--output", "json")), &described)
	require.Len(t, described.Parameters, 1)
	assert.Equal(t, "Advanced", described.Parameters[0].Tier)
	require.Len(t, described.Parameters[0].Policies, 2)
	assert.Equal(t, "Expiration", described.Parameters[0].Policies[0].PolicyType)
	assert.Equal(t, "Pending", described.Parameters[0].Policies[0].PolicyStatus)
	assert.Equal(t, "NoChangeNotification", described.Parameters[0].Policies[1].PolicyType)
}
