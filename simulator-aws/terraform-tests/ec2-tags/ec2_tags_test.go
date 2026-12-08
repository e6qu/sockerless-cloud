package ec2_tags_test

import (
	"encoding/json"
	"testing"

	"github.com/e6qu/sockerless-cloud/simulator-aws/terraform-tests/internal/tfsim"
	"github.com/stretchr/testify/require"
)

// TestEC2TagsTerraform changes the tags of an aws_vpc, an aws_subnet and an
// aws_security_group in place. The provider writes them through CreateTags
// and DeleteTags; a refresh after each apply reads them back from the
// resources' Describe calls.
func TestEC2TagsTerraform(t *testing.T) {
	env := tfsim.Start(t, ".")
	env.Terraform(t, "init")
	for _, step := range []struct {
		vars string
		want map[string]string
	}{
		{`tags={env="test",team="infra"}`, map[string]string{"env": "test", "team": "infra"}},
		{`tags={env="test",team="data"}`, map[string]string{"env": "test", "team": "data"}},
		{`tags={env="test"}`, map[string]string{"env": "test"}},
		{`tags={}`, map[string]string{}},
	} {
		env.Terraform(t, "apply", "-auto-approve", "-var", step.vars)
		env.Terraform(t, "apply", "-refresh-only", "-auto-approve", "-var", step.vars)
		var got map[string]map[string]string
		require.NoError(t, json.Unmarshal(env.Terraform(t, "output", "-json", "tags"), &got))
		require.Equal(t, map[string]map[string]string{"vpc": step.want, "subnet": step.want, "security_group": step.want}, got,
			"the resources' tags after applying %s", step.vars)
		env.Terraform(t, "plan", "-detailed-exitcode", "-var", step.vars)
	}
	env.Terraform(t, "destroy", "-auto-approve", "-var", `tags={}`)
}
