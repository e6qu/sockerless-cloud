package glue_crawler_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/e6qu/sockerless-cloud/simulator-aws/terraform-tests/internal/tfsim"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestGlueCrawlerTerraform applies an aws_glue_crawler with a schema change
// policy, a recrawl policy, lineage and a grouping configuration, plans no
// drift, changes the delete behavior in place, and sees AWS Glue refuse a
// crawler that crawls new folders only under the default schema change
// policy. The provider knows the account, so it reads the bucket's tags
// through Amazon S3 Control, whose host carries the account ID.
func TestGlueCrawlerTerraform(t *testing.T) {
	tfsim.WithoutHTTPSGateway(t)
	env := tfsim.Start(t, ".")
	env.RouteHostPrefixedRequests()
	env.Terraform(t, "init")

	for _, behavior := range []string{"DEPRECATE_IN_DATABASE", "DELETE_FROM_DATABASE"} {
		vars := []string{"-var", "delete_behavior=" + behavior}
		env.Terraform(t, append([]string{"apply", "-auto-approve"}, vars...)...)
		env.Terraform(t, append([]string{"apply", "-auto-approve", "-refresh-only"}, vars...)...)
		var raw map[string]struct {
			Value json.RawMessage `json:"value"`
		}
		require.NoError(t, json.Unmarshal(env.Terraform(t, "output", "-json"), &raw))
		assert.JSONEq(t, `"arn:aws:glue:us-east-1:123456789012:crawler/tf-glue-crawler"`, string(raw["crawler_arn"].Value))
		assert.JSONEq(t, `"`+behavior+`"`, string(raw["delete_behavior"].Value))
		assert.JSONEq(t, `"ENABLE"`, string(raw["lineage"].Value))
		assert.JSONEq(t, `10`, string(raw["sample_size"].Value))
		env.Terraform(t, append([]string{"plan", "-detailed-exitcode"}, vars...)...)
	}

	out := env.TerraformFails(t, "apply", "-auto-approve", "-no-color", "-var", "delete_behavior=DELETE_FROM_DATABASE", "-var", "with_refused=true")
	assert.Contains(t, strings.Join(strings.Fields(strings.ReplaceAll(string(out), "│", " ")), " "), "InvalidInputException")

	env.Terraform(t, "destroy", "-auto-approve", "-var", "delete_behavior=DELETE_FROM_DATABASE")
}
