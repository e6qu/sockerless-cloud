package ecrlifecyclepolicy_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/ecr"
	ecrtypes "github.com/aws/aws-sdk-go-v2/service/ecr/types"
	"github.com/e6qu/sockerless-cloud/simulator-aws/terraform-tests/internal/tfsim"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestECRLifecyclePolicyTerraform applies an aws_ecr_lifecycle_policy, reads
// it back without drift, and previews it against the repository's images: the
// stored policy expires every release image but the newest.
func TestECRLifecyclePolicyTerraform(t *testing.T) {
	ctx := context.Background()
	env := tfsim.Start(t, ".")
	env.Terraform(t, "init")
	env.Terraform(t, "apply", "-auto-approve")
	env.Terraform(t, "plan", "-detailed-exitcode")

	client := ecr.New(ecr.Options{
		Region:       "us-east-1",
		BaseEndpoint: aws.String(env.Endpoint),
		Credentials:  credentials.NewStaticCredentialsProvider("test", "test", ""),
		HTTPClient:   env.Client,
	})
	const repo = "tf-ecr-lifecycle"
	for i, tag := range []string{"release-1", "release-2", "release-3"} {
		manifest := fmt.Sprintf(`{"schemaVersion":2,"mediaType":"application/vnd.docker.distribution.manifest.v2+json","config":{"mediaType":"application/vnd.docker.container.image.v1+json","size":2,"digest":"sha256:%064x"},"layers":[]}`, i+1)
		_, err := client.PutImage(ctx, &ecr.PutImageInput{
			RepositoryName: aws.String(repo), ImageManifest: aws.String(manifest), ImageTag: aws.String(tag),
		})
		require.NoError(t, err)
	}

	_, err := client.StartLifecyclePolicyPreview(ctx, &ecr.StartLifecyclePolicyPreviewInput{RepositoryName: aws.String(repo)})
	require.NoError(t, err)
	preview, err := client.GetLifecyclePolicyPreview(ctx, &ecr.GetLifecyclePolicyPreviewInput{RepositoryName: aws.String(repo)})
	require.NoError(t, err)
	require.Len(t, preview.PreviewResults, 2)
	for _, result := range preview.PreviewResults {
		assert.Equal(t, ecrtypes.ImageActionTypeExpire, result.Action.Type)
		assert.Equal(t, int32(1), aws.ToInt32(result.AppliedRulePriority))
	}

	env.Terraform(t, "destroy", "-auto-approve")
	_, err = client.GetLifecyclePolicy(ctx, &ecr.GetLifecyclePolicyInput{RepositoryName: aws.String(repo)})
	require.Error(t, err, "the repository and its policy are gone")
}
