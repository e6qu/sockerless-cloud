package aws_cli_test

import (
	"strings"
	"testing"

	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
)

// TestS3API_PublicAccessDefaults creates a bucket with aws s3api and reads
// back Object Ownership Bucket owner enforced and Block Public Access on,
// sees both refuse a public ACL and a public policy, and sees a bucket
// created with Object writer take an object ACL once
// delete-public-access-block lifts the block, then refuse Bucket owner
// enforced until its own ACL is private again.
func TestS3API_PublicAccessDefaults(t *testing.T) {
	t.Parallel()
	bucket := uniquename.New("cli-pab-defaults")
	runCLI(t, awsCLI("s3api", "create-bucket", "--bucket", bucket))
	assert.Equal(t, "BucketOwnerEnforced", strings.TrimSpace(runCLI(t, awsCLI("s3api", "get-bucket-ownership-controls",
		"--bucket", bucket, "--query", "OwnershipControls.Rules[0].ObjectOwnership", "--output", "text"))))
	assert.Equal(t, "True\tTrue\tTrue\tTrue", strings.TrimSpace(runCLI(t, awsCLI("s3api", "get-public-access-block", "--bucket", bucket,
		"--query", "PublicAccessBlockConfiguration.[BlockPublicAcls,IgnorePublicAcls,BlockPublicPolicy,RestrictPublicBuckets]", "--output", "text"))))

	body := writeJSONFile(t, bucket+".json", `{"public":true}`)
	assert.Contains(t, runCLIExpectError(t, awsCLI("s3api", "put-object", "--bucket", bucket, "--key", "public.json",
		"--body", body, "--acl", "public-read")), "AccessControlListNotSupported")
	assert.Contains(t, runCLIExpectError(t, awsCLI("s3api", "put-bucket-policy", "--bucket", bucket, "--policy",
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":"*","Action":"s3:GetObject","Resource":"arn:aws:s3:::`+bucket+`/*"}]}`)),
		"AccessDenied")
	runCLI(t, awsCLI("s3api", "put-bucket-policy", "--bucket", bucket, "--policy",
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":"*","Action":"s3:GetObject","Resource":"arn:aws:s3:::`+bucket+`/*",`+
			`"Condition":{"IpAddress":{"aws:SourceIp":"203.0.113.0/24"}}}]}`))
	assert.Equal(t, "False", strings.TrimSpace(runCLI(t, awsCLI("s3api", "get-bucket-policy-status", "--bucket", bucket,
		"--query", "PolicyStatus.IsPublic", "--output", "text"))))

	writer := uniquename.New("cli-pab-writer")
	runCLI(t, awsCLI("s3api", "create-bucket", "--bucket", writer, "--object-ownership", "ObjectWriter"))
	assert.Contains(t, runCLIExpectError(t, awsCLI("s3api", "put-object", "--bucket", writer, "--key", "public.json",
		"--body", body, "--acl", "public-read")), "AccessDenied")
	runCLI(t, awsCLI("s3api", "delete-public-access-block", "--bucket", writer))
	runCLI(t, awsCLI("s3api", "put-object", "--bucket", writer, "--key", "public.json", "--body", body, "--acl", "public-read"))
	allUsers := func() string {
		return strings.TrimSpace(runCLI(t, awsCLI("s3api", "get-object-acl", "--bucket", writer, "--key", "public.json",
			"--query", "Grants[?Grantee.URI=='http://acs.amazonaws.com/groups/global/AllUsers'].Permission", "--output", "text")))
	}
	assert.Equal(t, "READ", allUsers())

	runCLI(t, awsCLI("s3api", "put-bucket-acl", "--bucket", writer, "--acl", "public-read"))
	assert.Contains(t, runCLIExpectError(t, awsCLI("s3api", "put-bucket-ownership-controls", "--bucket", writer,
		"--ownership-controls", "Rules=[{ObjectOwnership=BucketOwnerEnforced}]")), "InvalidBucketAclWithObjectOwnership")
	runCLI(t, awsCLI("s3api", "put-bucket-acl", "--bucket", writer, "--acl", "private"))
	runCLI(t, awsCLI("s3api", "put-bucket-ownership-controls", "--bucket", writer,
		"--ownership-controls", "Rules=[{ObjectOwnership=BucketOwnerEnforced}]"))
	assert.Empty(t, allUsers(), "with ACLs disabled, the object's ACL reads as the owner's full control")
}
