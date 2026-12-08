package acm_certificate_tags_test

import (
	"encoding/json"
	"testing"

	"github.com/e6qu/sockerless-cloud/simulator-aws/terraform-tests/internal/tfsim"
	"github.com/stretchr/testify/require"
)

// TestACMCertificateTagsTerraform changes an aws_acm_certificate's tags in
// place. The provider removes a dropped tag through RemoveTagsFromCertificate
// with the tag's current value, which removes it because the values match;
// a refresh after each apply reads the tags back from ACM.
func TestACMCertificateTagsTerraform(t *testing.T) {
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
		var got map[string]string
		require.NoError(t, json.Unmarshal(env.Terraform(t, "output", "-json", "tags"), &got))
		require.Equal(t, step.want, got, "ACM's tags after applying %s", step.vars)
		env.Terraform(t, "plan", "-detailed-exitcode", "-var", step.vars)
	}
	env.Terraform(t, "destroy", "-auto-approve", "-var", `tags={}`)
}
