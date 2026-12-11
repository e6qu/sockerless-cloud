package aws_sdk_test

import (
	"archive/zip"
	"bytes"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/codebuild"
	cbtypes "github.com/aws/aws-sdk-go-v2/service/codebuild/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const cbArtifactsBuildspec = `version: 0.2
phases:
  build:
    commands:
      - mkdir -p dist/lib docs/guide
      - printf app > dist/app.txt
      - printf lib > dist/lib/util.txt
      - printf secret > dist/.env
      - printf intro > docs/guide/intro.md
artifacts:
  files:
    - '**/*'
  base-directory: dist
  exclude-paths:
    - '**/.*'
  name: app-$(echo built).zip
  secondary-artifacts:
    docs:
      files:
        - 'docs/**/*'
      discard-paths: yes
`

func cbAwaitSettledBuild(t *testing.T, c *codebuild.Client, id string) cbtypes.Build {
	t.Helper()
	var build cbtypes.Build
	require.Eventually(t, func() bool {
		out, err := c.BatchGetBuilds(ctx, &codebuild.BatchGetBuildsInput{Ids: []string{id}})
		require.NoError(t, err)
		require.Len(t, out.Builds, 1)
		build = out.Builds[0]
		return build.BuildStatus != cbtypes.StatusTypeInProgress
	}, cbBuildCompletionBudget, 100*time.Millisecond)
	return build
}

func cbPhase(build cbtypes.Build, phase cbtypes.BuildPhaseType) *cbtypes.BuildPhase {
	for i := range build.Phases {
		if build.Phases[i].PhaseType == phase {
			return &build.Phases[i]
		}
	}
	return nil
}

// TestCodeBuild_ArtifactsToS3_SDK runs a build whose buildspec declares a
// primary and a secondary artifact and reads both back from Amazon S3: the
// primary a ZIP at path/build-ID/name, named by the buildspec's shell-evaluated
// name, with the checksums the build reports; the secondary a folder of
// flattened files.
func TestCodeBuild_ArtifactsToS3_SDK(t *testing.T) {
	t.Parallel()
	c := codebuildClient()
	s3c := s3Client()
	bucket := uniquename.New("cb-artifacts")
	s3CreateBucket(t, s3c, bucket)
	name := uniquename.New("cb-artifacts")
	_, err := c.CreateProject(ctx, &codebuild.CreateProjectInput{
		Name:   aws.String(name),
		Source: &cbtypes.ProjectSource{Type: cbtypes.SourceTypeNoSource, Buildspec: aws.String(cbArtifactsBuildspec)},
		Artifacts: &cbtypes.ProjectArtifacts{
			Type: cbtypes.ArtifactsTypeS3, Location: aws.String(bucket), Path: aws.String("out"),
			NamespaceType: cbtypes.ArtifactNamespaceBuildId, Name: aws.String("app.zip"),
			Packaging: cbtypes.ArtifactPackagingZip, OverrideArtifactName: aws.Bool(true),
		},
		SecondaryArtifacts: []cbtypes.ProjectArtifacts{{
			Type: cbtypes.ArtifactsTypeS3, Location: aws.String(bucket), Path: aws.String("docs"),
			Name: aws.String("/"), ArtifactIdentifier: aws.String("docs"),
		}},
		Environment: &cbtypes.ProjectEnvironment{Type: cbtypes.EnvironmentTypeLinuxContainer, Image: aws.String("mirror.gcr.io/library/alpine:3.21"), ComputeType: cbtypes.ComputeTypeBuildGeneral1Small},
		ServiceRole: aws.String(createServiceRole(t, uniquename.New("cb-artifacts"), "codebuild.amazonaws.com", "s3:PutObject")),
	})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = c.DeleteProject(ctx, &codebuild.DeleteProjectInput{Name: aws.String(name)}) })

	start, err := c.StartBuild(ctx, &codebuild.StartBuildInput{ProjectName: aws.String(name)})
	require.NoError(t, err)
	build := cbAwaitSettledBuild(t, c, aws.ToString(start.Build.Id))
	require.Equal(t, cbtypes.StatusTypeSucceeded, build.BuildStatus, "%+v", build.Phases)
	upload := cbPhase(build, cbtypes.BuildPhaseTypeUploadArtifacts)
	require.NotNil(t, upload, "the build has no UPLOAD_ARTIFACTS phase: %+v", build.Phases)
	assert.Equal(t, cbtypes.StatusTypeSucceeded, upload.PhaseStatus)

	_, buildUUID, _ := strings.Cut(aws.ToString(build.Id), ":")
	key := "out/" + buildUUID + "/app-built.zip"
	require.NotNil(t, build.Artifacts)
	assert.Equal(t, "arn:aws:s3:::"+bucket+"/"+key, aws.ToString(build.Artifacts.Location))
	object, err := s3c.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(bucket), Key: aws.String(key)})
	require.NoError(t, err)
	archive, err := io.ReadAll(object.Body)
	require.NoError(t, err)
	assert.Equal(t, aws.ToString(build.Arn), object.Metadata["codebuild-buildarn"])
	sha := sha256.Sum256(archive)
	sum := md5.Sum(archive)
	assert.Equal(t, hex.EncodeToString(sha[:]), aws.ToString(build.Artifacts.Sha256sum))
	assert.Equal(t, hex.EncodeToString(sum[:]), aws.ToString(build.Artifacts.Md5sum))
	reader, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	require.NoError(t, err)
	entries := map[string]string{}
	for _, file := range reader.File {
		f, err := file.Open()
		require.NoError(t, err)
		data, err := io.ReadAll(f)
		require.NoError(t, err)
		entries[file.Name] = string(data)
	}
	assert.Equal(t, map[string]string{"app.txt": "app", "lib/util.txt": "lib"}, entries,
		"base-directory leaves dist/ out of the paths and exclude-paths drops the dot file")

	require.Len(t, build.SecondaryArtifacts, 1)
	docs := build.SecondaryArtifacts[0]
	assert.Equal(t, "docs", aws.ToString(docs.ArtifactIdentifier))
	assert.Equal(t, "arn:aws:s3:::"+bucket+"/docs", aws.ToString(docs.Location))
	assert.Nil(t, docs.Sha256sum, "a folder artifact carries no checksum")
	listed, err := s3c.ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: aws.String(bucket), Prefix: aws.String("docs/")})
	require.NoError(t, err)
	var keys []string
	for _, o := range listed.Contents {
		keys = append(keys, aws.ToString(o.Key))
	}
	sort.Strings(keys)
	assert.Equal(t, []string{"docs/intro.md"}, keys, "discard-paths flattens the folder")
}

// TestCodeBuild_ArtifactUploadNeedsTheServiceRole_SDK runs the upload as the
// project's service role: a role without s3:PutObject fails the build in its
// UPLOAD_ARTIFACTS phase.
func TestCodeBuild_ArtifactUploadNeedsTheServiceRole_SDK(t *testing.T) {
	t.Parallel()
	c := codebuildClient()
	bucket := uniquename.New("cb-artifacts-denied")
	s3CreateBucket(t, s3Client(), bucket)
	name := uniquename.New("cb-artifacts-denied")
	_, err := c.CreateProject(ctx, &codebuild.CreateProjectInput{
		Name: aws.String(name),
		Source: &cbtypes.ProjectSource{Type: cbtypes.SourceTypeNoSource, Buildspec: aws.String(
			"version: 0.2\nphases:\n  build:\n    commands:\n      - printf app > app.txt\nartifacts:\n  files:\n    - app.txt\n")},
		Artifacts: &cbtypes.ProjectArtifacts{
			Type: cbtypes.ArtifactsTypeS3, Location: aws.String(bucket), Name: aws.String("app"),
		},
		Environment: &cbtypes.ProjectEnvironment{Type: cbtypes.EnvironmentTypeLinuxContainer, Image: aws.String("mirror.gcr.io/library/alpine:3.21"), ComputeType: cbtypes.ComputeTypeBuildGeneral1Small},
		ServiceRole: aws.String(serviceRole(t, "codebuild.amazonaws.com")),
	})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = c.DeleteProject(ctx, &codebuild.DeleteProjectInput{Name: aws.String(name)}) })

	start, err := c.StartBuild(ctx, &codebuild.StartBuildInput{ProjectName: aws.String(name)})
	require.NoError(t, err)
	build := cbAwaitSettledBuild(t, c, aws.ToString(start.Build.Id))
	require.Equal(t, cbtypes.StatusTypeFailed, build.BuildStatus)
	upload := cbPhase(build, cbtypes.BuildPhaseTypeUploadArtifacts)
	require.NotNil(t, upload, "%+v", build.Phases)
	assert.Equal(t, cbtypes.StatusTypeFailed, upload.PhaseStatus)
	require.Len(t, upload.Contexts, 1)
	assert.Equal(t, "CLIENT_ERROR", aws.ToString(upload.Contexts[0].StatusCode))
	assert.Contains(t, aws.ToString(upload.Contexts[0].Message), "AccessDenied")
	assert.True(t, build.Artifacts == nil || build.Artifacts.Location == nil, "a failed upload reports no location")
}
