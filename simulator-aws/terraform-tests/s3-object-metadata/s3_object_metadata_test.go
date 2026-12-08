package s3_object_metadata_test

import (
	"encoding/json"
	"testing"

	"github.com/e6qu/sockerless-cloud/simulator-aws/terraform-tests/internal/tfsim"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// terraform-provider-aws writes an object with system metadata, a website
// redirect location and tags, then copies it once with the default
// directives and once replacing its metadata and tags; each resource reads
// the object back through HeadObject and GetObjectTagging.
func TestS3ObjectMetadataTerraform(t *testing.T) {
	env := tfsim.Start(t, ".")
	env.Terraform(t, "init")
	env.Terraform(t, "apply", "-auto-approve")
	var raw map[string]struct {
		Value string `json:"value"`
	}
	require.NoError(t, json.Unmarshal(env.Terraform(t, "output", "-json"), &raw))
	assert.Equal(t, "max-age=300", raw["page_cache_control"].Value)
	assert.Equal(t, "/moved.html", raw["page_website_redirect"].Value)
	assert.Equal(t, "max-age=300", raw["copied_cache_control"].Value)
	assert.Equal(t, "en-GB", raw["copied_content_language"].Value)
	assert.Empty(t, raw["copied_website_redirect"].Value)
	assert.JSONEq(t, `{"team":"web"}`, raw["copied_tags"].Value)
	assert.Equal(t, "no-cache", raw["replaced_cache_control"].Value)
	assert.JSONEq(t, `{"stage":"copy"}`, raw["replaced_tags"].Value)

	// -detailed-exitcode exits 2 on a diff: every object reads back as it was
	// written.
	env.Terraform(t, "plan", "-detailed-exitcode")
	env.Terraform(t, "destroy", "-auto-approve")
}
