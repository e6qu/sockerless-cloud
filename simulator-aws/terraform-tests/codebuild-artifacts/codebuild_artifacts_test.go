package codebuild_artifacts_test

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/codebuild"
	cbtypes "github.com/aws/aws-sdk-go-v2/service/codebuild/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/e6qu/sockerless-cloud/simulator-aws/terraform-tests/internal/tfsim"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// terraform-provider-aws creates a CodeBuild project whose artifacts go to
// Amazon S3 as a ZIP under the build's ID, with the bucket and the service
// role allowed to write it. A build of the project uploads the ZIP the
// buildspec's artifacts section describes and reports its location and
// checksum, encrypted under the project's key; the secondary artifact sets
// encryptionDisabled and takes the bucket's default encryption.
func TestCodeBuildArtifactsTerraform(t *testing.T) {
	ctx := context.Background()
	env := tfsim.Start(t, ".")
	creds := credentials.NewStaticCredentialsProvider("test", "test", "")
	s3Client := s3.New(s3.Options{Region: "us-east-1", BaseEndpoint: aws.String(env.Endpoint), HTTPClient: env.Client, Credentials: creds})
	cb := codebuild.New(codebuild.Options{Region: "us-east-1", BaseEndpoint: aws.String(env.Endpoint), HTTPClient: env.Client, Credentials: creds})

	env.Terraform(t, "init")
	env.Terraform(t, "apply", "-auto-approve")
	var raw map[string]struct {
		Value string `json:"value"`
	}
	require.NoError(t, json.Unmarshal(env.Terraform(t, "output", "-json"), &raw))
	assert.Equal(t, "ZIP", raw["artifacts_packaging"].Value)
	assert.Equal(t, "BUILD_ID", raw["artifacts_namespace_type"].Value)

	start, err := cb.StartBuild(ctx, &codebuild.StartBuildInput{ProjectName: aws.String(raw["project_name"].Value)})
	require.NoError(t, err)
	var build cbtypes.Build
	require.Eventually(t, func() bool {
		out, err := cb.BatchGetBuilds(ctx, &codebuild.BatchGetBuildsInput{Ids: []string{aws.ToString(start.Build.Id)}})
		require.NoError(t, err)
		require.Len(t, out.Builds, 1)
		build = out.Builds[0]
		return build.BuildStatus != cbtypes.StatusTypeInProgress
	}, 4*time.Minute, 100*time.Millisecond)
	require.Equal(t, cbtypes.StatusTypeSucceeded, build.BuildStatus, "%+v", build.Phases)

	_, buildUUID, _ := strings.Cut(aws.ToString(build.Id), ":")
	key := "releases/" + buildUUID + "/app.zip"
	require.NotNil(t, build.Artifacts)
	assert.Equal(t, "arn:aws:s3:::tf-codebuild-artifacts/"+key, aws.ToString(build.Artifacts.Location))
	object, err := s3Client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String("tf-codebuild-artifacts"), Key: aws.String(key)})
	require.NoError(t, err)
	archive, err := io.ReadAll(object.Body)
	require.NoError(t, err)
	sum := sha256.Sum256(archive)
	assert.Equal(t, hex.EncodeToString(sum[:]), aws.ToString(build.Artifacts.Sha256sum))
	reader, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	require.NoError(t, err)
	require.Len(t, reader.File, 1)
	assert.Equal(t, "app.jar", reader.File[0].Name, "discard-paths drops target/")
	assert.Equal(t, s3types.ServerSideEncryptionAwsKms, object.ServerSideEncryption)
	assert.Equal(t, raw["encryption_key"].Value, aws.ToString(object.SSEKMSKeyId))

	plain, err := s3Client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String("tf-codebuild-artifacts"), Key: aws.String("plain/app.jar")})
	require.NoError(t, err)
	assert.Equal(t, s3types.ServerSideEncryptionAes256, plain.ServerSideEncryption)

	env.Terraform(t, "destroy", "-auto-approve")
}
