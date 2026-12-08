package aws_sdk_test

import (
	"errors"
	"net/http"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestS3_MissingKeyWithoutListBucket reads a key that does not exist: a user
// granted the read actions but not s3:ListBucket gets 403 from GetObject,
// HeadObject and GetObjectAttributes, the same user granted s3:ListBucket as
// well gets 404, and an anonymous caller a public policy lets read objects
// gets 403.
func TestS3_MissingKeyWithoutListBucket(t *testing.T) {
	t.Parallel()
	admin, iamc := s3Client(), iamClient()
	bucket := uniquename.New("s3-missing-key")
	s3CreateBucket(t, admin, bucket)

	user := uniquename.New("s3-missing-reader")
	_, err := iamc.CreateUser(ctx, &iam.CreateUserInput{UserName: aws.String(user)})
	require.NoError(t, err)
	grant := func(actions string) {
		_, err := iamc.PutUserPolicy(ctx, &iam.PutUserPolicyInput{UserName: aws.String(user), PolicyName: aws.String("read"),
			PolicyDocument: aws.String(`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":` + actions +
				`,"Resource":["arn:aws:s3:::` + bucket + `","arn:aws:s3:::` + bucket + `/*"]}]}`)})
		require.NoError(t, err)
	}
	grant(`["s3:GetObject","s3:GetObjectAttributes"]`)
	key, err := iamc.CreateAccessKey(ctx, &iam.CreateAccessKeyInput{UserName: aws.String(user)})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = iamc.DeleteAccessKey(ctx, &iam.DeleteAccessKeyInput{UserName: aws.String(user), AccessKeyId: key.AccessKey.AccessKeyId})
		_, _ = iamc.DeleteUserPolicy(ctx, &iam.DeleteUserPolicyInput{UserName: aws.String(user), PolicyName: aws.String("read")})
		_, _ = iamc.DeleteUser(ctx, &iam.DeleteUserInput{UserName: aws.String(user)})
	})
	reader := s3.NewFromConfig(aws.Config{Region: "us-east-1", Credentials: credentials.NewStaticCredentialsProvider(
		aws.ToString(key.AccessKey.AccessKeyId), aws.ToString(key.AccessKey.SecretAccessKey), "")}, simS3)

	status := func(err error) int {
		var responseErr interface{ HTTPStatusCode() int }
		require.True(t, errors.As(err, &responseErr), "%v", err)
		return responseErr.HTTPStatusCode()
	}
	reads := func(c *s3.Client) (getErr, headErr, attributesErr error) {
		_, getErr = c.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(bucket), Key: aws.String("absent")})
		_, headErr = c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: aws.String("absent")})
		_, attributesErr = c.GetObjectAttributes(ctx, &s3.GetObjectAttributesInput{Bucket: aws.String(bucket), Key: aws.String("absent"),
			ObjectAttributes: []s3types.ObjectAttributes{s3types.ObjectAttributesEtag}})
		return getErr, headErr, attributesErr
	}

	getErr, headErr, attributesErr := reads(reader)
	requireS3AccessDenied(t, getErr, "GetObject without s3:ListBucket")
	assert.Equal(t, http.StatusForbidden, status(headErr), "HeadObject without s3:ListBucket")
	requireS3AccessDenied(t, attributesErr, "GetObjectAttributes without s3:ListBucket")

	grant(`["s3:GetObject","s3:GetObjectAttributes","s3:ListBucket"]`)
	getErr, headErr, attributesErr = reads(reader)
	assertAWSAPIErrorCode(t, getErr, "NoSuchKey")
	assert.Equal(t, http.StatusNotFound, status(headErr), "HeadObject with s3:ListBucket")
	assertAWSAPIErrorCode(t, attributesErr, "NoSuchKey")

	s3AllowPublicAccess(t, admin, bucket)
	_, err = admin.PutBucketPolicy(ctx, &s3.PutBucketPolicyInput{Bucket: aws.String(bucket), Policy: aws.String(
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":"*","Action":"s3:GetObject","Resource":"arn:aws:s3:::` + bucket + `/*"}]}`)})
	require.NoError(t, err)
	_, err = s3AnonymousClient().GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(bucket), Key: aws.String("absent")})
	requireS3AccessDenied(t, err, "an anonymous GetObject the policy does not let list")
}
