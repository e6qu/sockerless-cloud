package aws_cli_test

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/require"
)

// amplify start-deployment deploys a branch from an Amazon S3 prefix the
// bucket policy opens to amplify.amazonaws.com for that branch alone.
func TestAmplify_DeploysFromS3Prefix(t *testing.T) {
	t.Parallel()
	var app struct {
		App struct {
			AppId string `json:"appId"`
		} `json:"app"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("amplify", "create-app", "--name", uniquename.New("cli-s3-source"),
		"--output", "json"))), &app))
	t.Cleanup(func() { _ = awsCLI("amplify", "delete-app", "--app-id", app.App.AppId).Run() })
	branchARN := strings.TrimSpace(runCLI(t, awsCLI("amplify", "create-branch", "--app-id", app.App.AppId, "--branch-name", "main",
		"--query", "branch.branchArn", "--output", "text")))
	runCLI(t, awsCLI("amplify", "create-branch", "--app-id", app.App.AppId, "--branch-name", "other"))

	bucket := uniquename.New("cli-amplify-site")
	runCLI(t, awsCLI("s3api", "create-bucket", "--bucket", bucket))
	page := writeJSONFile(t, bucket+".html", "<h1>from a bucket prefix</h1>")
	runCLI(t, awsCLI("s3api", "put-object", "--bucket", bucket, "--key", "site/index.html", "--body", page, "--content-type", "text/html"))
	condition := `{"StringEquals":{"aws:SourceAccount":"` + strings.Split(branchARN, ":")[4] + `","aws:SourceArn":"` + url.QueryEscape(branchARN) + `"}}`
	runCLI(t, awsCLI("s3api", "put-bucket-policy", "--bucket", bucket, "--policy", `{"Version":"2012-10-17","Statement":[`+
		`{"Effect":"Allow","Principal":{"Service":"amplify.amazonaws.com"},"Action":"s3:ListBucket","Resource":"arn:aws:s3:::`+bucket+`","Condition":`+condition+`},`+
		`{"Effect":"Allow","Principal":{"Service":"amplify.amazonaws.com"},"Action":"s3:GetObject","Resource":"arn:aws:s3:::`+bucket+`/*","Condition":`+condition+`}]}`))

	jobID := strings.TrimSpace(runCLI(t, awsCLI("amplify", "start-deployment", "--app-id", app.App.AppId, "--branch-name", "main",
		"--source-url", "s3://"+bucket+"/site/", "--source-url-type", "BUCKET_PREFIX", "--query", "jobSummary.jobId", "--output", "text")))
	amplifyWaitJobStatus(t, app.App.AppId, "main", jobID, "SUCCEED")

	out, err := awsCLI("amplify", "start-deployment", "--app-id", app.App.AppId, "--branch-name", "other",
		"--source-url", "s3://"+bucket+"/site/", "--source-url-type", "BUCKET_PREFIX").CombinedOutput()
	require.Error(t, err, "the bucket policy admits only the main branch")
	require.Contains(t, string(out), "BadRequestException")
	require.Contains(t, string(out), "AccessDenied")
}
