package aws_sdk_test

import (
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/codebuild"
	cbtypes "github.com/aws/aws-sdk-go-v2/service/codebuild/types"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/aws/aws-sdk-go-v2/service/kms"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCodeBuild_ArtifactsEncryptUnderTheProjectKey_SDK: a project's
// encryptionKey encrypts its Amazon S3 artifacts, so the upload fails until
// the service role may generate a data key under it; an artifact that sets
// encryptionDisabled takes the bucket's default encryption instead.
func TestCodeBuild_ArtifactsEncryptUnderTheProjectKey_SDK(t *testing.T) {
	t.Parallel()
	c := codebuildClient()
	s3c := s3Client()
	bucket := s3SSEBucket(t, "cb-artifacts-kms")
	keyArn := s3SSEKey(t)
	roleName := uniquename.New("cb-artifacts-kms")
	name := uniquename.New("cb-artifacts-kms")
	_, err := c.CreateProject(ctx, &codebuild.CreateProjectInput{
		Name: aws.String(name),
		Source: &cbtypes.ProjectSource{Type: cbtypes.SourceTypeNoSource, Buildspec: aws.String(
			"version: 0.2\nphases:\n  build:\n    commands:\n      - printf app > app.txt\n" +
				"artifacts:\n  files:\n    - app.txt\n  secondary-artifacts:\n    plain:\n      files:\n        - app.txt\n")},
		Artifacts: &cbtypes.ProjectArtifacts{
			Type: cbtypes.ArtifactsTypeS3, Location: aws.String(bucket), Name: aws.String("sealed"),
		},
		SecondaryArtifacts: []cbtypes.ProjectArtifacts{{
			Type: cbtypes.ArtifactsTypeS3, Location: aws.String(bucket), Name: aws.String("plain"),
			ArtifactIdentifier: aws.String("plain"), EncryptionDisabled: aws.Bool(true),
		}},
		EncryptionKey: aws.String(keyArn),
		Environment:   &cbtypes.ProjectEnvironment{Type: cbtypes.EnvironmentTypeLinuxContainer, Image: aws.String("mirror.gcr.io/library/alpine:3.21"), ComputeType: cbtypes.ComputeTypeBuildGeneral1Small},
		ServiceRole:   aws.String(createServiceRole(t, roleName, "codebuild.amazonaws.com", "s3:PutObject")),
	})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = c.DeleteProject(ctx, &codebuild.DeleteProjectInput{Name: aws.String(name)}) })

	start, err := c.StartBuild(ctx, &codebuild.StartBuildInput{ProjectName: aws.String(name)})
	require.NoError(t, err)
	build := cbAwaitSettledBuild(t, c, aws.ToString(start.Build.Id))
	require.Equal(t, cbtypes.StatusTypeFailed, build.BuildStatus)
	assert.Equal(t, keyArn, aws.ToString(build.EncryptionKey))
	upload := cbPhase(build, cbtypes.BuildPhaseTypeUploadArtifacts)
	require.NotNil(t, upload, "%+v", build.Phases)
	require.Len(t, upload.Contexts, 1)
	assert.Contains(t, aws.ToString(upload.Contexts[0].Message), "AccessDenied",
		"the role may not generate a data key under the project's key yet")

	_, err = iamClient().PutRolePolicy(ctx, &iam.PutRolePolicyInput{
		RoleName: aws.String(roleName), PolicyName: aws.String("artifact-key"),
		PolicyDocument: aws.String(`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"kms:GenerateDataKey","Resource":"` + keyArn + `"}]}`),
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = iamClient().DeleteRolePolicy(ctx, &iam.DeleteRolePolicyInput{RoleName: aws.String(roleName), PolicyName: aws.String("artifact-key")})
	})
	start, err = c.StartBuild(ctx, &codebuild.StartBuildInput{ProjectName: aws.String(name)})
	require.NoError(t, err)
	build = cbAwaitSettledBuild(t, c, aws.ToString(start.Build.Id))
	require.Equal(t, cbtypes.StatusTypeSucceeded, build.BuildStatus, "%+v", build.Phases)

	sealed, err := s3c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: aws.String("sealed/app.txt")})
	require.NoError(t, err)
	assert.Equal(t, s3types.ServerSideEncryptionAwsKms, sealed.ServerSideEncryption)
	assert.Equal(t, keyArn, aws.ToString(sealed.SSEKMSKeyId))
	plain, err := s3c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: aws.String("plain/app.txt")})
	require.NoError(t, err)
	assert.Equal(t, s3types.ServerSideEncryptionAes256, plain.ServerSideEncryption)
	assert.Nil(t, plain.SSEKMSKeyId)
}

// TestCodeBuild_ArtifactsDefaultToTheS3ManagedKey_SDK: with no encryptionKey,
// CodeBuild encrypts its artifacts under the AWS managed key for Amazon S3.
func TestCodeBuild_ArtifactsDefaultToTheS3ManagedKey_SDK(t *testing.T) {
	t.Parallel()
	c := codebuildClient()
	bucket := s3SSEBucket(t, "cb-artifacts-managed")
	name := uniquename.New("cb-artifacts-managed")
	_, err := c.CreateProject(ctx, &codebuild.CreateProjectInput{
		Name: aws.String(name),
		Source: &cbtypes.ProjectSource{Type: cbtypes.SourceTypeNoSource, Buildspec: aws.String(
			"version: 0.2\nphases:\n  build:\n    commands:\n      - printf app > app.txt\nartifacts:\n  files:\n    - app.txt\n")},
		Artifacts: &cbtypes.ProjectArtifacts{
			Type: cbtypes.ArtifactsTypeS3, Location: aws.String(bucket), Name: aws.String("out"),
		},
		Environment: &cbtypes.ProjectEnvironment{Type: cbtypes.EnvironmentTypeLinuxContainer, Image: aws.String("mirror.gcr.io/library/alpine:3.21"), ComputeType: cbtypes.ComputeTypeBuildGeneral1Small},
		ServiceRole: aws.String(createServiceRole(t, uniquename.New("cb-artifacts-managed"), "codebuild.amazonaws.com", "s3:PutObject")),
	})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = c.DeleteProject(ctx, &codebuild.DeleteProjectInput{Name: aws.String(name)}) })

	start, err := c.StartBuild(ctx, &codebuild.StartBuildInput{ProjectName: aws.String(name)})
	require.NoError(t, err)
	build := cbAwaitSettledBuild(t, c, aws.ToString(start.Build.Id))
	require.Equal(t, cbtypes.StatusTypeSucceeded, build.BuildStatus, "%+v", build.Phases)

	head, err := s3Client().HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: aws.String("out/app.txt")})
	require.NoError(t, err)
	assert.Equal(t, s3types.ServerSideEncryptionAwsKms, head.ServerSideEncryption)
	managed, err := kmsClient().DescribeKey(ctx, &kms.DescribeKeyInput{KeyId: aws.String("alias/aws/s3")})
	require.NoError(t, err)
	assert.Equal(t, aws.ToString(managed.KeyMetadata.Arn), aws.ToString(head.SSEKMSKeyId))
}

// TestCodeBuild_EncryptionDisabledOnlyForS3Artifacts_SDK: encryptionDisabled
// is valid only for artifacts of type S3.
func TestCodeBuild_EncryptionDisabledOnlyForS3Artifacts_SDK(t *testing.T) {
	t.Parallel()
	c := codebuildClient()
	name := uniquename.New("cb-encryption-disabled")
	_, err := c.CreateProject(ctx, &codebuild.CreateProjectInput{
		Name:        aws.String(name),
		Source:      &cbtypes.ProjectSource{Type: cbtypes.SourceTypeNoSource, Buildspec: aws.String("version: 0.2\nphases:\n  build:\n    commands:\n      - 'true'\n")},
		Artifacts:   &cbtypes.ProjectArtifacts{Type: cbtypes.ArtifactsTypeNoArtifacts, EncryptionDisabled: aws.Bool(true)},
		Environment: &cbtypes.ProjectEnvironment{Type: cbtypes.EnvironmentTypeLinuxContainer, Image: aws.String("mirror.gcr.io/library/alpine:3.21"), ComputeType: cbtypes.ComputeTypeBuildGeneral1Small},
		ServiceRole: aws.String(serviceRole(t, "codebuild.amazonaws.com")),
	})
	require.Error(t, err)
	assert.Equal(t, "InvalidInputException", errCodeOf(err))

	_, err = c.CreateProject(ctx, &codebuild.CreateProjectInput{
		Name:        aws.String(name),
		Source:      &cbtypes.ProjectSource{Type: cbtypes.SourceTypeNoSource, Buildspec: aws.String("version: 0.2\nphases:\n  build:\n    commands:\n      - 'true'\n")},
		Artifacts:   &cbtypes.ProjectArtifacts{Type: cbtypes.ArtifactsTypeNoArtifacts},
		Environment: &cbtypes.ProjectEnvironment{Type: cbtypes.EnvironmentTypeLinuxContainer, Image: aws.String("mirror.gcr.io/library/alpine:3.21"), ComputeType: cbtypes.ComputeTypeBuildGeneral1Small},
		ServiceRole: aws.String(serviceRole(t, "codebuild.amazonaws.com")),
	})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = c.DeleteProject(ctx, &codebuild.DeleteProjectInput{Name: aws.String(name)}) })
	_, err = c.StartBuild(ctx, &codebuild.StartBuildInput{
		ProjectName:       aws.String(name),
		ArtifactsOverride: &cbtypes.ProjectArtifacts{Type: cbtypes.ArtifactsTypeNoArtifacts, EncryptionDisabled: aws.Bool(true)},
	})
	require.Error(t, err)
	assert.Equal(t, "InvalidInputException", errCodeOf(err))
	_, err = c.UpdateProject(ctx, &codebuild.UpdateProjectInput{
		Name:      aws.String(name),
		Artifacts: &cbtypes.ProjectArtifacts{Type: cbtypes.ArtifactsTypeNoArtifacts, EncryptionDisabled: aws.Bool(true)},
	})
	require.Error(t, err)
	assert.Equal(t, "InvalidInputException", errCodeOf(err))
}
