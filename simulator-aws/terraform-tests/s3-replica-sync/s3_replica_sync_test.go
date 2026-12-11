package s3replicasync_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/e6qu/sockerless-cloud/simulator-aws/terraform-tests/internal/tfsim"
	"github.com/stretchr/testify/require"
)

// TestS3ReplicaSyncTerraform applies two aws_s3_bucket_replication_configuration
// resources that replicate two buckets into each other with
// replica_modifications on, which the provider reads back unchanged: a
// version written to one bucket replicates to the other, and a tag the
// replica is given comes back to it. A third configuration's
// access_control_translation hands an authenticated-read object's replica to
// the destination bucket owner with only that owner's full-control grant.
func TestS3ReplicaSyncTerraform(t *testing.T) {
	env := tfsim.Start(t, ".")
	creds := credentials.NewStaticCredentialsProvider("test", "test", "")
	c := s3.New(s3.Options{Region: "us-east-1", BaseEndpoint: aws.String(env.Endpoint), HTTPClient: env.Client, Credentials: creds})
	ctx := context.Background()

	env.Terraform(t, "init")
	env.Terraform(t, "apply", "-auto-approve")
	env.Terraform(t, "plan", "-detailed-exitcode")

	put, err := c.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String("tf-replica-sync-east"), Key: aws.String("shared.txt"),
		Body: strings.NewReader("data")})
	require.NoError(t, err)
	version := put.VersionId
	require.Eventually(t, func() bool {
		head, err := c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String("tf-replica-sync-east"), Key: aws.String("shared.txt"), VersionId: version})
		require.NoError(t, err)
		return head.ReplicationStatus == s3types.ReplicationStatusCompleted
	}, 30*time.Second, 50*time.Millisecond, "the version never replicated")

	_, err = c.PutObjectTagging(ctx, &s3.PutObjectTaggingInput{Bucket: aws.String("tf-replica-sync-west"), Key: aws.String("shared.txt"),
		VersionId: version, Tagging: &s3types.Tagging{TagSet: []s3types.Tag{{Key: aws.String("owner"), Value: aws.String("west")}}}})
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		out, err := c.GetObjectTagging(ctx, &s3.GetObjectTaggingInput{Bucket: aws.String("tf-replica-sync-east"), Key: aws.String("shared.txt"), VersionId: version})
		require.NoError(t, err)
		return len(out.TagSet) == 1 && aws.ToString(out.TagSet[0].Value) == "west"
	}, 30*time.Second, 50*time.Millisecond, "the replica's tag never came back to the source")

	put, err = c.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String("tf-replica-owner-source"), Key: aws.String("owned.txt"),
		Body: strings.NewReader("data"), ACL: s3types.ObjectCannedACLAuthenticatedRead})
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		head, err := c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String("tf-replica-owner-source"), Key: aws.String("owned.txt"), VersionId: put.VersionId})
		require.NoError(t, err)
		return head.ReplicationStatus == s3types.ReplicationStatusCompleted
	}, 30*time.Second, 50*time.Millisecond, "the version never replicated")
	acl, err := c.GetObjectAcl(ctx, &s3.GetObjectAclInput{Bucket: aws.String("tf-replica-owner-dest"), Key: aws.String("owned.txt")})
	require.NoError(t, err)
	require.Len(t, acl.Grants, 1)
	require.Equal(t, aws.ToString(acl.Owner.ID), aws.ToString(acl.Grants[0].Grantee.ID))
	require.Equal(t, s3types.PermissionFullControl, acl.Grants[0].Permission)
}
