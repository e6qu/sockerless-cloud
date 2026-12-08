package aws_cli_test

import (
	"testing"

	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
)

// TestS3API_MissingKeyWithoutListBucket reads a key that does not exist with
// aws s3api get-object as a user granted s3:GetObject alone, which S3
// refuses with AccessDenied, and again once the user may list the bucket,
// which reveals NoSuchKey.
func TestS3API_MissingKeyWithoutListBucket(t *testing.T) {
	t.Parallel()
	bucket, user := uniquename.New("cli-missing-key"), uniquename.New("cli-missing-reader")
	runCLI(t, awsCLI("s3api", "create-bucket", "--bucket", bucket))
	runCLI(t, awsCLI("iam", "create-user", "--user-name", user))
	t.Cleanup(func() { _ = awsCLI("iam", "delete-user", "--user-name", user).Run() })
	grant := func(actions string) {
		runCLI(t, awsCLI("iam", "put-user-policy", "--user-name", user, "--policy-name", "read", "--policy-document",
			`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":`+actions+
				`,"Resource":["arn:aws:s3:::`+bucket+`","arn:aws:s3:::`+bucket+`/*"]}]}`))
	}
	grant(`"s3:GetObject"`)
	t.Cleanup(func() { _ = awsCLI("iam", "delete-user-policy", "--user-name", user, "--policy-name", "read").Run() })
	var ck struct {
		AccessKey struct {
			AccessKeyId     string `json:"AccessKeyId"`
			SecretAccessKey string `json:"SecretAccessKey"`
		} `json:"AccessKey"`
	}
	parseJSON(t, runCLI(t, awsCLI("iam", "create-access-key", "--user-name", user, "--output", "json")), &ck)
	t.Cleanup(func() {
		_ = awsCLI("iam", "delete-access-key", "--user-name", user, "--access-key-id", ck.AccessKey.AccessKeyId).Run()
	})
	read := func() string {
		cmd := awsCLI("s3api", "get-object", "--bucket", bucket, "--key", "absent", t.TempDir()+"/absent")
		cmd.Env = withCreds(cmd.Env, ck.AccessKey.AccessKeyId, ck.AccessKey.SecretAccessKey)
		return runCLIExpectError(t, cmd)
	}
	assert.Contains(t, read(), "AccessDenied")
	grant(`["s3:GetObject","s3:ListBucket"]`)
	assert.Contains(t, read(), "NoSuchKey")
}
