package aws_cli_test

import (
	"strings"
	"testing"

	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
)

// TestS3ControlCLI_AccountPublicAccessBlock sets the account's Block Public
// Access with aws s3control put-public-access-block, which refuses a public
// bucket policy on a bucket whose own block is lifted until
// delete-public-access-block removes it. The account's settings reach every
// bucket in the simulator, so the test runs alone rather than beside the
// parallel ones.
func TestS3ControlCLI_AccountPublicAccessBlock(t *testing.T) {
	assert.Contains(t, runCLIExpectError(t, s3ControlCLICommand("get-public-access-block")), "NoSuchPublicAccessBlockConfiguration")
	bucket := uniquename.New("cli-account-pab")
	runCLI(t, awsCLI("s3api", "create-bucket", "--bucket", bucket))
	runCLI(t, awsCLI("s3api", "delete-public-access-block", "--bucket", bucket))

	s3ControlCLI(t, "put-public-access-block", "--public-access-block-configuration",
		"BlockPublicAcls=true,IgnorePublicAcls=false,BlockPublicPolicy=true,RestrictPublicBuckets=false")
	t.Cleanup(func() { s3ControlCLI(t, "delete-public-access-block") })
	assert.Equal(t, "True\tFalse\tTrue\tFalse", strings.TrimSpace(s3ControlCLI(t, "get-public-access-block", "--query",
		"PublicAccessBlockConfiguration.[BlockPublicAcls,IgnorePublicAcls,BlockPublicPolicy,RestrictPublicBuckets]", "--output", "text")))

	policy := `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":"*","Action":"s3:GetObject","Resource":"arn:aws:s3:::` + bucket + `/*"}]}`
	assert.Contains(t, runCLIExpectError(t, awsCLI("s3api", "put-bucket-policy", "--bucket", bucket, "--policy", policy)), "AccessDenied")
	s3ControlCLI(t, "delete-public-access-block")
	runCLI(t, awsCLI("s3api", "put-bucket-policy", "--bucket", bucket, "--policy", policy))
}

// TestS3ControlCLI_AccessPointPublicAccessBlock creates an access point with
// aws s3control create-access-point and its Block Public Access settings off,
// which get-access-point reads back beside one left at the defaults.
func TestS3ControlCLI_AccessPointPublicAccessBlock(t *testing.T) {
	t.Parallel()
	bucket := uniquename.New("cli-ap-pab")
	runCLI(t, awsCLI("s3api", "create-bucket", "--bucket", bucket))
	guarded, open := uniquename.New("cli-ap-guarded"), uniquename.New("cli-ap-open")
	s3ControlCLI(t, "create-access-point", "--name", guarded, "--bucket", bucket)
	s3ControlCLI(t, "create-access-point", "--name", open, "--bucket", bucket, "--public-access-block-configuration",
		"BlockPublicAcls=false,IgnorePublicAcls=false,BlockPublicPolicy=false,RestrictPublicBuckets=false")
	t.Cleanup(func() {
		_ = s3ControlCLICommand("delete-access-point", "--name", guarded).Run()
		_ = s3ControlCLICommand("delete-access-point", "--name", open).Run()
	})
	settings := func(name string) string {
		return strings.TrimSpace(s3ControlCLI(t, "get-access-point", "--name", name, "--query",
			"PublicAccessBlockConfiguration.[BlockPublicAcls,IgnorePublicAcls,BlockPublicPolicy,RestrictPublicBuckets]", "--output", "text"))
	}
	assert.Equal(t, "True\tTrue\tTrue\tTrue", settings(guarded))
	assert.Equal(t, "False\tFalse\tFalse\tFalse", settings(open))
}
