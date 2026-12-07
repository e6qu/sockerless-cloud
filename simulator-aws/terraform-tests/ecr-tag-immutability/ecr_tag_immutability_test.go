package ecrtagimmutability_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/ecr"
	ecrtypes "github.com/aws/aws-sdk-go-v2/service/ecr/types"
	"github.com/e6qu/sockerless-cloud/simulator-aws/terraform-tests/internal/tfsim"
	"github.com/stretchr/testify/require"
)

// TestECRTagImmutabilityTerraform creates an aws_ecr_repository whose tags are
// immutable except those its exclusion filter matches, reads it back without
// drift, and pushes under both kinds of tag.
func TestECRTagImmutabilityTerraform(t *testing.T) {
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
	put := func(tag string, n int) error {
		manifest := fmt.Sprintf(`{"schemaVersion":2,"mediaType":"application/vnd.docker.distribution.manifest.v2+json","config":{"mediaType":"application/vnd.docker.container.image.v1+json","size":2,"digest":"sha256:%064x"},"layers":[]}`, n)
		_, err := client.PutImage(ctx, &ecr.PutImageInput{
			RepositoryName: aws.String("tf-ecr-immutable"), ImageManifest: aws.String(manifest), ImageTag: aws.String(tag),
		})
		return err
	}
	require.NoError(t, put("release-1", 1))
	var tagExists *ecrtypes.ImageTagAlreadyExistsException
	require.ErrorAs(t, put("release-1", 2), &tagExists)
	require.NoError(t, put("dev-main", 1))
	require.NoError(t, put("dev-main", 2), "the exclusion filter keeps dev tags mutable")

	env.Terraform(t, "destroy", "-auto-approve")
}
