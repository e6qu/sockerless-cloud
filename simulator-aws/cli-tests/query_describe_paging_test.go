package aws_cli_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
)

// TestRDSCLI_DescribeDBParameterGroupsPages lets the AWS CLI page DB parameter
// groups twenty at a time: it follows the Marker to every group, and a
// --max-records below twenty is refused.
func TestRDSCLI_DescribeDBParameterGroupsPages(t *testing.T) {
	t.Parallel()
	prefix := uniquename.New("rds-cli-page")
	for i := range 21 {
		name := fmt.Sprintf("%s-%02d", prefix, i)
		runCLI(t, awsCLI("rds", "create-db-parameter-group", "--db-parameter-group-name", name,
			"--db-parameter-group-family", "mysql8.0", "--description", "paging"))
		t.Cleanup(func() {
			_ = awsCLI("rds", "delete-db-parameter-group", "--db-parameter-group-name", name).Run()
		})
	}
	var listed struct {
		DBParameterGroups []struct {
			DBParameterGroupName string `json:"DBParameterGroupName"`
		} `json:"DBParameterGroups"`
	}
	parseJSON(t, runCLI(t, awsCLI("rds", "describe-db-parameter-groups", "--page-size", "20")), &listed)
	ours := 0
	for _, group := range listed.DBParameterGroups {
		if strings.HasPrefix(group.DBParameterGroupName, prefix+"-") {
			ours++
		}
	}
	assert.Equal(t, 21, ours)

	out := runCLIExpectError(t, awsCLI("rds", "describe-db-parameter-groups", "--max-records", "19"))
	assert.Contains(t, out, "InvalidParameterValue")
}
