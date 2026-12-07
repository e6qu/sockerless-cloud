package aws_cli_test

import (
	"strings"
	"testing"
	"time"

	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCodeBuildCLI_ArtifactsOverrideToS3 starts a build of a NO_ARTIFACTS
// project with --artifacts-override naming an Amazon S3 folder under the
// build's ID, then reads the uploaded file and its build ARN metadata back
// with s3api.
func TestCodeBuildCLI_ArtifactsOverrideToS3(t *testing.T) {
	t.Parallel()
	proj := uniquename.New("cb-cli-artifacts")
	bucket := uniquename.New("cb-cli-artifacts")
	runCLI(t, awsCLI("s3api", "create-bucket", "--bucket", bucket))
	role := cliServiceRole(t, "codebuild.amazonaws.com")
	roleName := role[strings.LastIndex(role, "/")+1:]
	runCLI(t, awsCLI("iam", "put-role-policy", "--role-name", roleName, "--policy-name", "artifacts", "--policy-document",
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:PutObject","Resource":"arn:aws:s3:::`+bucket+`/*"}]}`))
	t.Cleanup(func() {
		_ = awsCLI("iam", "delete-role-policy", "--role-name", roleName, "--policy-name", "artifacts").Run()
	})
	runCLI(t, awsCLI("codebuild", "create-project",
		"--name", proj,
		"--source", `{"type":"NO_SOURCE","buildspec":"version: 0.2\nphases:\n  build:\n    commands:\n      - mkdir -p site\n      - printf hello > site/index.html\nartifacts:\n  files:\n    - site/index.html\n"}`,
		"--artifacts", `{"type":"NO_ARTIFACTS"}`,
		"--environment", `{"type":"LINUX_CONTAINER","image":"mirror.gcr.io/library/alpine:3.21","computeType":"BUILD_GENERAL1_SMALL"}`,
		"--service-role", role,
	))
	t.Cleanup(func() { runCLI(t, awsCLI("codebuild", "delete-project", "--name", proj)) })

	var start struct {
		Build struct {
			ID string `json:"id"`
		} `json:"build"`
	}
	parseJSON(t, runCLI(t, awsCLI("codebuild", "start-build", "--project-name", proj, "--artifacts-override",
		`{"type":"S3","location":"`+bucket+`","path":"releases","namespaceType":"BUILD_ID","name":"web"}`)), &start)
	_, buildUUID, _ := strings.Cut(start.Build.ID, ":")

	var builds struct {
		Builds []struct {
			Arn         string `json:"arn"`
			BuildStatus string `json:"buildStatus"`
			Phases      []struct {
				PhaseType   string `json:"phaseType"`
				PhaseStatus string `json:"phaseStatus"`
			} `json:"phases"`
			Artifacts struct {
				Location string `json:"location"`
			} `json:"artifacts"`
		} `json:"builds"`
	}
	require.Eventually(t, func() bool {
		parseJSON(t, runCLI(t, awsCLI("codebuild", "batch-get-builds", "--ids", start.Build.ID)), &builds)
		return len(builds.Builds) == 1 && builds.Builds[0].BuildStatus != "IN_PROGRESS"
	}, cbCLIBuildCompletionBudget, 200*time.Millisecond)
	build := builds.Builds[0]
	require.Equal(t, "SUCCEEDED", build.BuildStatus, "%+v", build.Phases)
	prefix := "releases/" + buildUUID + "/web"
	assert.Equal(t, "arn:aws:s3:::"+bucket+"/"+prefix, build.Artifacts.Location)
	assert.Contains(t, build.Phases, struct {
		PhaseType   string `json:"phaseType"`
		PhaseStatus string `json:"phaseStatus"`
	}{"UPLOAD_ARTIFACTS", "SUCCEEDED"})

	var head struct {
		ContentLength int               `json:"ContentLength"`
		Metadata      map[string]string `json:"Metadata"`
	}
	headOut := runCLI(t, awsCLI("s3api", "head-object", "--bucket", bucket, "--key", prefix+"/site/index.html"))
	parseJSON(t, headOut, &head)
	assert.Equal(t, len("hello"), head.ContentLength)
	assert.Equal(t, build.Arn, head.Metadata["codebuild-buildarn"])
}
