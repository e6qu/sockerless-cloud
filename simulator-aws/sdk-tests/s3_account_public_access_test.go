package aws_sdk_test

import (
	"fmt"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3control"
	s3ctypes "github.com/aws/aws-sdk-go-v2/service/s3control/types"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const s3PublicReadPolicy = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":"*","Action":"s3:GetObject","Resource":"%s"}]}`

// TestS3_AccountPublicAccessBlock sets the account's Block Public Access
// through S3 Control, which holds every bucket of the account to it even
// where the bucket's own settings are off, until DeletePublicAccessBlock
// removes it. The account's settings reach every bucket in the simulator, so
// the test runs alone rather than beside the parallel ones.
func TestS3_AccountPublicAccessBlock(t *testing.T) {
	sc, c := s3ControlClient(), s3Client()
	_, err := sc.GetPublicAccessBlock(ctx, &s3control.GetPublicAccessBlockInput{AccountId: aws.String(s3ObjectLambdaAccount)})
	assertAWSAPIErrorCode(t, err, "NoSuchPublicAccessBlockConfiguration")

	bucket := uniquename.New("sdk-account-pab")
	s3CreateBucket(t, c, bucket)
	s3AllowPublicAccess(t, c, bucket)

	_, err = sc.PutPublicAccessBlock(ctx, &s3control.PutPublicAccessBlockInput{AccountId: aws.String(s3ObjectLambdaAccount),
		PublicAccessBlockConfiguration: &s3ctypes.PublicAccessBlockConfiguration{BlockPublicPolicy: aws.Bool(true)}})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := sc.DeletePublicAccessBlock(ctx, &s3control.DeletePublicAccessBlockInput{AccountId: aws.String(s3ObjectLambdaAccount)})
		require.NoError(t, err)
	})
	read, err := sc.GetPublicAccessBlock(ctx, &s3control.GetPublicAccessBlockInput{AccountId: aws.String(s3ObjectLambdaAccount)})
	require.NoError(t, err)
	assert.Equal(t, &s3ctypes.PublicAccessBlockConfiguration{BlockPublicAcls: aws.Bool(false), IgnorePublicAcls: aws.Bool(false),
		BlockPublicPolicy: aws.Bool(true), RestrictPublicBuckets: aws.Bool(false)}, read.PublicAccessBlockConfiguration)

	policy := aws.String(fmt.Sprintf(s3PublicReadPolicy, "arn:aws:s3:::"+bucket+"/*"))
	_, err = c.PutBucketPolicy(ctx, &s3.PutBucketPolicyInput{Bucket: aws.String(bucket), Policy: policy})
	assertAWSAPIErrorCode(t, err, "AccessDenied")

	_, err = sc.DeletePublicAccessBlock(ctx, &s3control.DeletePublicAccessBlockInput{AccountId: aws.String(s3ObjectLambdaAccount)})
	require.NoError(t, err)
	_, err = c.PutBucketPolicy(ctx, &s3.PutBucketPolicyInput{Bucket: aws.String(bucket), Policy: policy})
	require.NoError(t, err, "with the account's block gone, the bucket's own settings decide")
}

// TestS3_AccessPointPublicAccessBlock creates one access point with the
// default Block Public Access settings, all on, and one that turns them off
// over a bucket whose own block is lifted: the first refuses a public access
// point policy, the second takes it, and a wildcard s3:DataAccessPointArn
// condition makes an access point policy public where it would not make a
// bucket policy public.
func TestS3_AccessPointPublicAccessBlock(t *testing.T) {
	t.Parallel()
	sc, c := s3ControlClient(), s3Client()
	bucket := uniquename.New("sdk-ap-pab")
	s3CreateBucket(t, c, bucket)
	s3AllowPublicAccess(t, c, bucket)
	create := func(name string, block *s3ctypes.PublicAccessBlockConfiguration) string {
		_, err := sc.CreateAccessPoint(ctx, &s3control.CreateAccessPointInput{AccountId: aws.String(s3ObjectLambdaAccount),
			Name: aws.String(name), Bucket: aws.String(bucket), PublicAccessBlockConfiguration: block})
		require.NoError(t, err)
		t.Cleanup(func() {
			_, _ = sc.DeleteAccessPoint(ctx, &s3control.DeleteAccessPointInput{AccountId: aws.String(s3ObjectLambdaAccount), Name: aws.String(name)})
		})
		return "arn:aws:s3:us-east-1:" + s3ObjectLambdaAccount + ":accesspoint/" + name
	}
	guarded, open := uniquename.New("sdk-ap-guarded"), uniquename.New("sdk-ap-open")
	guardedARN := create(guarded, nil)
	openARN := create(open, &s3ctypes.PublicAccessBlockConfiguration{BlockPublicAcls: aws.Bool(false), IgnorePublicAcls: aws.Bool(false),
		BlockPublicPolicy: aws.Bool(false), RestrictPublicBuckets: aws.Bool(false)})

	described, err := sc.GetAccessPoint(ctx, &s3control.GetAccessPointInput{AccountId: aws.String(s3ObjectLambdaAccount), Name: aws.String(guarded)})
	require.NoError(t, err)
	assert.True(t, aws.ToBool(described.PublicAccessBlockConfiguration.BlockPublicPolicy), "a new access point blocks public access")

	_, err = sc.PutAccessPointPolicy(ctx, &s3control.PutAccessPointPolicyInput{AccountId: aws.String(s3ObjectLambdaAccount),
		Name: aws.String(guarded), Policy: aws.String(fmt.Sprintf(s3PublicReadPolicy, guardedARN+"/object/*"))})
	assertAWSAPIErrorCode(t, err, "AccessDenied")
	_, err = sc.PutAccessPointPolicy(ctx, &s3control.PutAccessPointPolicyInput{AccountId: aws.String(s3ObjectLambdaAccount),
		Name: aws.String(open), Policy: aws.String(fmt.Sprintf(s3PublicReadPolicy, openARN+"/object/*"))})
	require.NoError(t, err)
	status, err := sc.GetAccessPointPolicyStatus(ctx, &s3control.GetAccessPointPolicyStatusInput{AccountId: aws.String(s3ObjectLambdaAccount),
		Name: aws.String(open)})
	require.NoError(t, err)
	assert.True(t, status.PolicyStatus.IsPublic)

	wildcard := `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":"*","Action":"s3:GetObject","Resource":"` + openARN + `/object/*",` +
		`"Condition":{"StringLike":{"s3:DataAccessPointArn":"arn:aws:s3:us-east-1:` + s3ObjectLambdaAccount + `:accesspoint/*"}}}]}`
	_, err = sc.PutAccessPointPolicy(ctx, &s3control.PutAccessPointPolicyInput{AccountId: aws.String(s3ObjectLambdaAccount),
		Name: aws.String(open), Policy: aws.String(wildcard)})
	require.NoError(t, err)
	status, err = sc.GetAccessPointPolicyStatus(ctx, &s3control.GetAccessPointPolicyStatusInput{AccountId: aws.String(s3ObjectLambdaAccount),
		Name: aws.String(open)})
	require.NoError(t, err)
	assert.True(t, status.PolicyStatus.IsPublic, "a wildcard access point ARN leaves an access point policy public")
	_, err = c.PutBucketPolicy(ctx, &s3.PutBucketPolicyInput{Bucket: aws.String(bucket), Policy: aws.String(
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":"*","Action":"s3:GetObject","Resource":"arn:aws:s3:::` + bucket + `/*",` +
			`"Condition":{"StringLike":{"s3:DataAccessPointArn":"arn:aws:s3:us-east-1:` + s3ObjectLambdaAccount + `:accesspoint/*"}}}]}`)})
	require.NoError(t, err)
	bucketStatus, err := c.GetBucketPolicyStatus(ctx, &s3.GetBucketPolicyStatusInput{Bucket: aws.String(bucket)})
	require.NoError(t, err)
	assert.False(t, aws.ToBool(bucketStatus.PolicyStatus.IsPublic), "the same condition keeps a bucket policy non-public")
}
