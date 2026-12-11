package s3publicaccess_test

import (
	"context"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/e6qu/sockerless-cloud/simulator-aws/terraform-tests/internal/tfsim"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestS3PublicAccessTerraform applies a bucket left at the settings S3 gives
// a new one, with a policy a VPC endpoint condition keeps non-public, beside
// a website bucket that turns Object Ownership to Bucket owner preferred and
// Block Public Access off before it takes a public-read ACL and a public
// policy, as the provider's documentation orders them.
func TestS3PublicAccessTerraform(t *testing.T) {
	env := tfsim.Start(t, ".")
	c := s3.New(s3.Options{Region: "us-east-1", BaseEndpoint: aws.String(env.Endpoint), HTTPClient: env.Client,
		Credentials: credentials.NewStaticCredentialsProvider("test", "test", "")})
	ctx := context.Background()

	env.Terraform(t, "init")
	env.Terraform(t, "apply", "-auto-approve")
	env.Terraform(t, "plan", "-detailed-exitcode")

	ownership, err := c.GetBucketOwnershipControls(ctx, &s3.GetBucketOwnershipControlsInput{Bucket: aws.String("tf-public-access-private")})
	require.NoError(t, err)
	assert.Equal(t, s3types.ObjectOwnershipBucketOwnerEnforced, ownership.OwnershipControls.Rules[0].ObjectOwnership)
	block, err := c.GetPublicAccessBlock(ctx, &s3.GetPublicAccessBlockInput{Bucket: aws.String("tf-public-access-private")})
	require.NoError(t, err)
	assert.True(t, aws.ToBool(block.PublicAccessBlockConfiguration.BlockPublicPolicy))
	status, err := c.GetBucketPolicyStatus(ctx, &s3.GetBucketPolicyStatusInput{Bucket: aws.String("tf-public-access-private")})
	require.NoError(t, err)
	assert.False(t, aws.ToBool(status.PolicyStatus.IsPublic))

	status, err = c.GetBucketPolicyStatus(ctx, &s3.GetBucketPolicyStatusInput{Bucket: aws.String("tf-public-access-website")})
	require.NoError(t, err)
	assert.True(t, aws.ToBool(status.PolicyStatus.IsPublic))
	acl, err := c.GetBucketAcl(ctx, &s3.GetBucketAclInput{Bucket: aws.String("tf-public-access-website")})
	require.NoError(t, err)
	var public []s3types.Permission
	for _, grant := range acl.Grants {
		if aws.ToString(grant.Grantee.URI) == "http://acs.amazonaws.com/groups/global/AllUsers" {
			public = append(public, grant.Permission)
		}
	}
	assert.Equal(t, []s3types.Permission{s3types.PermissionRead}, public)
}
