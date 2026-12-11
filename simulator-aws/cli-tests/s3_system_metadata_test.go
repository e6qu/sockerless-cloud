package aws_cli_test

import (
	"encoding/json"
	"testing"

	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestS3CLI_SystemMetadataAndCopyDirectives writes an object with system
// metadata and tags through s3api put-object, reads the metadata back with
// head-object, copies it with the default directives and with REPLACE, and
// has a copy whose source condition fails refused.
func TestS3CLI_SystemMetadataAndCopyDirectives(t *testing.T) {
	t.Parallel()
	bucket := uniquename.New("cli-system-metadata")
	runCLI(t, awsCLI("s3api", "create-bucket", "--bucket", bucket))
	var put struct {
		ETag string `json:"ETag"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("s3api", "put-object", "--bucket", bucket, "--key", "source",
		"--cache-control", "max-age=60", "--content-disposition", "inline", "--content-language", "de",
		"--website-redirect-location", "/moved", "--tagging", "team=web"))), &put))

	type head struct {
		CacheControl            string `json:"CacheControl"`
		ContentDisposition      string `json:"ContentDisposition"`
		ContentLanguage         string `json:"ContentLanguage"`
		WebsiteRedirectLocation string `json:"WebsiteRedirectLocation"`
	}
	var got head
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("s3api", "head-object", "--bucket", bucket, "--key", "source"))), &got))
	assert.Equal(t, head{CacheControl: "max-age=60", ContentDisposition: "inline", ContentLanguage: "de", WebsiteRedirectLocation: "/moved"}, got)

	runCLI(t, awsCLI("s3api", "copy-object", "--bucket", bucket, "--key", "copied", "--copy-source", bucket+"/source"))
	got = head{}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("s3api", "head-object", "--bucket", bucket, "--key", "copied"))), &got))
	assert.Equal(t, head{CacheControl: "max-age=60", ContentDisposition: "inline", ContentLanguage: "de"}, got,
		"the copy keeps the system metadata but not the website redirect location")
	assert.Contains(t, runCLI(t, awsCLI("s3api", "get-object-tagging", "--bucket", bucket, "--key", "copied")), `"team"`)

	runCLI(t, awsCLI("s3api", "copy-object", "--bucket", bucket, "--key", "replaced", "--copy-source", bucket+"/source",
		"--tagging-directive", "REPLACE", "--tagging", "stage=copy", "--copy-source-if-match", put.ETag))
	tags := runCLI(t, awsCLI("s3api", "get-object-tagging", "--bucket", bucket, "--key", "replaced"))
	assert.Contains(t, tags, `"stage"`)
	assert.NotContains(t, tags, `"team"`)

	out := runCLIExpectError(t, awsCLI("s3api", "copy-object", "--bucket", bucket, "--key", "refused", "--copy-source", bucket+"/source",
		"--copy-source-if-none-match", put.ETag))
	assert.Contains(t, out, "PreconditionFailed")
}
