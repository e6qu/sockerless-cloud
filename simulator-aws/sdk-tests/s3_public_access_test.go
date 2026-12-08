package aws_sdk_test

import (
	"context"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const s3AllUsersURI = "http://acs.amazonaws.com/groups/global/AllUsers"

// TestS3_PublicAccess_NewBucketDefaults creates a bucket and reads back the
// settings S3 gives it: Object Ownership Bucket owner enforced, which refuses
// every ACL but the owner's full control, and all four Block Public Access
// settings, which refuse a public policy and let a policy whose condition
// fixes the caller's account through.
func TestS3_PublicAccess_NewBucketDefaults(t *testing.T) {
	t.Parallel()
	c := s3Client()
	ctx := context.Background()
	bucket := uniquename.New("sdk-pab-defaults")
	s3CreateBucket(t, c, bucket)

	ownership, err := c.GetBucketOwnershipControls(ctx, &s3.GetBucketOwnershipControlsInput{Bucket: aws.String(bucket)})
	require.NoError(t, err)
	require.Len(t, ownership.OwnershipControls.Rules, 1)
	assert.Equal(t, types.ObjectOwnershipBucketOwnerEnforced, ownership.OwnershipControls.Rules[0].ObjectOwnership)
	block, err := c.GetPublicAccessBlock(ctx, &s3.GetPublicAccessBlockInput{Bucket: aws.String(bucket)})
	require.NoError(t, err)
	assert.Equal(t, &types.PublicAccessBlockConfiguration{
		BlockPublicAcls: aws.Bool(true), IgnorePublicAcls: aws.Bool(true),
		BlockPublicPolicy: aws.Bool(true), RestrictPublicBuckets: aws.Bool(true),
	}, block.PublicAccessBlockConfiguration)

	_, err = c.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("owned.txt"),
		Body: strings.NewReader("owned"), ACL: types.ObjectCannedACLBucketOwnerFullControl})
	require.NoError(t, err, "the bucket owner's full control is the one ACL a bucket without ACLs accepts")
	_, err = c.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("public.txt"),
		Body: strings.NewReader("public"), ACL: types.ObjectCannedACLPublicRead})
	assertAWSAPIErrorCode(t, err, "AccessControlListNotSupported")
	_, err = c.PutBucketAcl(ctx, &s3.PutBucketAclInput{Bucket: aws.String(bucket), ACL: types.BucketCannedACLPublicRead})
	assertAWSAPIErrorCode(t, err, "AccessControlListNotSupported")
	_, err = c.PutObjectAcl(ctx, &s3.PutObjectAclInput{Bucket: aws.String(bucket), Key: aws.String("owned.txt"),
		GrantRead: aws.String(`id="111122223333"`)})
	assertAWSAPIErrorCode(t, err, "AccessControlListNotSupported")

	_, err = c.PutBucketPolicy(ctx, &s3.PutBucketPolicyInput{Bucket: aws.String(bucket), Policy: aws.String(
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":"*","Action":"s3:GetObject","Resource":"arn:aws:s3:::` + bucket + `/*"}]}`)})
	assertAWSAPIErrorCode(t, err, "AccessDenied")
	_, err = c.PutBucketPolicy(ctx, &s3.PutBucketPolicyInput{Bucket: aws.String(bucket), Policy: aws.String(
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":"*","Action":"s3:GetObject","Resource":"arn:aws:s3:::` + bucket + `/*",` +
			`"Condition":{"StringEquals":{"aws:PrincipalAccount":"111122223333"}}}]}`)})
	require.NoError(t, err, "a condition fixing the principal's account makes the policy non-public")
	status, err := c.GetBucketPolicyStatus(ctx, &s3.GetBucketPolicyStatusInput{Bucket: aws.String(bucket)})
	require.NoError(t, err)
	assert.False(t, aws.ToBool(status.PolicyStatus.IsPublic))

	_, err = c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(uniquename.New("sdk-pab-acl")), ACL: types.BucketCannedACLPublicRead})
	assertAWSAPIErrorCode(t, err, "InvalidBucketAclWithObjectOwnership")
	_, err = c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(uniquename.New("sdk-pab-acl")), ACL: types.BucketCannedACLPrivate})
	require.NoError(t, err, "the owner-only private ACL fits a bucket without ACLs")
}

// TestS3_PublicAccess_ACLsWithObjectWriter creates a bucket with Object
// Ownership Object writer, which keeps ACLs on, and sets object ACLs through
// PutObject, CopyObject and CreateMultipartUpload: Block Public Access refuses
// a public ACL until DeletePublicAccessBlock lifts it.
func TestS3_PublicAccess_ACLsWithObjectWriter(t *testing.T) {
	t.Parallel()
	c := s3Client()
	ctx := context.Background()
	bucket := uniquename.New("sdk-pab-writer")
	_, err := c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket), ObjectOwnership: types.ObjectOwnershipObjectWriter})
	require.NoError(t, err)
	ownership, err := c.GetBucketOwnershipControls(ctx, &s3.GetBucketOwnershipControlsInput{Bucket: aws.String(bucket)})
	require.NoError(t, err)
	assert.Equal(t, types.ObjectOwnershipObjectWriter, ownership.OwnershipControls.Rules[0].ObjectOwnership)

	grantees := func(key string) map[string][]types.Permission {
		t.Helper()
		acl, err := c.GetObjectAcl(ctx, &s3.GetObjectAclInput{Bucket: aws.String(bucket), Key: aws.String(key)})
		require.NoError(t, err)
		granted := map[string][]types.Permission{}
		for _, grant := range acl.Grants {
			grantee := aws.ToString(grant.Grantee.ID) + aws.ToString(grant.Grantee.URI)
			granted[grantee] = append(granted[grantee], grant.Permission)
		}
		return granted
	}

	_, err = c.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("shared.txt"),
		Body: strings.NewReader("shared"), GrantRead: aws.String(`id="111122223333"`)})
	require.NoError(t, err)
	assert.Equal(t, map[string][]types.Permission{"111122223333": {types.PermissionRead}}, grantees("shared.txt"))

	_, err = c.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("public.txt"),
		Body: strings.NewReader("public"), ACL: types.ObjectCannedACLPublicRead})
	assertAWSAPIErrorCode(t, err, "AccessDenied")
	_, err = c.PutBucketPolicy(ctx, &s3.PutBucketPolicyInput{Bucket: aws.String(bucket), Policy: aws.String(
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"AWS":"*"},"Action":"s3:GetObject","Resource":"arn:aws:s3:::` + bucket + `/*"}]}`)})
	assertAWSAPIErrorCode(t, err, "AccessDenied")

	_, err = c.DeletePublicAccessBlock(ctx, &s3.DeletePublicAccessBlockInput{Bucket: aws.String(bucket)})
	require.NoError(t, err)
	_, err = c.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("public.txt"),
		Body: strings.NewReader("public"), ACL: types.ObjectCannedACLPublicRead})
	require.NoError(t, err)
	assert.Contains(t, grantees("public.txt")[s3AllUsersURI], types.PermissionRead)

	_, err = c.CopyObject(ctx, &s3.CopyObjectInput{Bucket: aws.String(bucket), Key: aws.String("copied.txt"),
		CopySource: aws.String(bucket + "/shared.txt"), GrantReadACP: aws.String(`id="111122223333"`)})
	require.NoError(t, err)
	assert.Equal(t, map[string][]types.Permission{"111122223333": {types.PermissionReadAcp}}, grantees("copied.txt"))

	upload, err := c.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{Bucket: aws.String(bucket), Key: aws.String("assembled.txt"),
		ACL: types.ObjectCannedACLPublicRead})
	require.NoError(t, err)
	part, err := c.UploadPart(ctx, &s3.UploadPartInput{Bucket: aws.String(bucket), Key: aws.String("assembled.txt"),
		UploadId: upload.UploadId, PartNumber: aws.Int32(1), Body: strings.NewReader("assembled")})
	require.NoError(t, err)
	_, err = c.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{Bucket: aws.String(bucket), Key: aws.String("assembled.txt"),
		UploadId: upload.UploadId, MultipartUpload: &types.CompletedMultipartUpload{
			Parts: []types.CompletedPart{{ETag: part.ETag, PartNumber: aws.Int32(1)}}}})
	require.NoError(t, err)
	assert.Contains(t, grantees("assembled.txt")[s3AllUsersURI], types.PermissionRead)

	_, err = c.PutBucketPolicy(ctx, &s3.PutBucketPolicyInput{Bucket: aws.String(bucket), Policy: aws.String(
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"AWS":"*"},"Action":"s3:GetObject","Resource":"arn:aws:s3:::` + bucket + `/*"}]}`)})
	require.NoError(t, err)
	status, err := c.GetBucketPolicyStatus(ctx, &s3.GetBucketPolicyStatusInput{Bucket: aws.String(bucket)})
	require.NoError(t, err)
	assert.True(t, aws.ToBool(status.PolicyStatus.IsPublic))

	enforce := func() error {
		_, err := c.PutBucketOwnershipControls(ctx, &s3.PutBucketOwnershipControlsInput{Bucket: aws.String(bucket),
			OwnershipControls: &types.OwnershipControls{Rules: []types.OwnershipControlsRule{{ObjectOwnership: types.ObjectOwnershipBucketOwnerEnforced}}}})
		return err
	}
	_, err = c.PutBucketAcl(ctx, &s3.PutBucketAclInput{Bucket: aws.String(bucket), GrantRead: aws.String(`id="111122223333"`)})
	require.NoError(t, err)
	assertAWSAPIErrorCode(t, enforce(), "InvalidBucketAclWithObjectOwnership")
	_, err = c.PutBucketAcl(ctx, &s3.PutBucketAclInput{Bucket: aws.String(bucket), ACL: types.BucketCannedACLPrivate})
	require.NoError(t, err)
	require.NoError(t, enforce(), "a bucket ACL back at the owner's full control lets ACLs be disabled")
	owned := grantees("public.txt")
	assert.Len(t, owned, 1, "with ACLs disabled, an object's ACL reads as the owner's full control: %v", owned)
	assert.NotContains(t, owned, s3AllUsersURI)
}
