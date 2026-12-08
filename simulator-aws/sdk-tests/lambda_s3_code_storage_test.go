package aws_sdk_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"io"
	"net/http"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/lambda"
	lambdatypes "github.com/aws/aws-sdk-go-v2/service/lambda/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func requireLambdaInvalidParameter(t *testing.T, err error, contains string) {
	t.Helper()
	var invalid *lambdatypes.InvalidParameterValueException
	require.ErrorAs(t, err, &invalid)
	assert.Contains(t, aws.ToString(invalid.Message), contains)
}

// TestLambda_S3CodeStorageModes deploys functions from Amazon S3 in both
// storage modes lambda-self-managed-storage describes. In COPY mode Lambda
// reads the package with the caller's permissions and keeps its own copy,
// which GetFunction serves after the object is gone.
// In REFERENCE mode Lambda reads the package as lambda.amazonaws.com, which
// the bucket policy must admit, from a versioned bucket, and GetFunction names
// the object version it resolved.
func TestLambda_S3CodeStorageModes(t *testing.T) {
	t.Parallel()
	c := s3Client()
	lc := lambdaClient()
	bucket := s3VersionedBucket(t, c, "lambda-code-modes", types.BucketVersioningStatusEnabled)
	put := func(zip []byte) string {
		out, err := c.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("function.zip"), Body: bytes.NewReader(zip)})
		require.NoError(t, err)
		return aws.ToString(out.VersionId)
	}
	copiedZip := lambdaNodeDeploymentZip(t, "'copied'")
	put(copiedZip)
	role := serviceRole(t, "lambda.amazonaws.com")
	create := func(client *lambda.Client, name string, code *lambdatypes.FunctionCode) (*lambda.CreateFunctionOutput, error) {
		out, err := client.CreateFunction(ctx, &lambda.CreateFunctionInput{
			FunctionName: aws.String(name), Role: aws.String(role), Runtime: lambdatypes.RuntimeNodejs20x,
			Handler: aws.String("index.handler"), Code: code,
		})
		if err == nil {
			t.Cleanup(func() { _, _ = lc.DeleteFunction(ctx, &lambda.DeleteFunctionInput{FunctionName: aws.String(name)}) })
		}
		return out, err
	}
	fromBucket := func(mode lambdatypes.S3ObjectStorageMode) *lambdatypes.FunctionCode {
		return &lambdatypes.FunctionCode{S3Bucket: aws.String(bucket), S3Key: aws.String("function.zip"), S3ObjectStorageMode: mode}
	}

	akid, secret := restrictedCredential(t, "lambda-without-s3",
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":["lambda:CreateFunction","iam:PassRole"],"Resource":"*"}]}`)
	restricted := lambda.NewFromConfig(keyConfig(akid, secret), func(o *lambda.Options) { o.BaseEndpoint = aws.String(baseURL) })
	_, err := create(restricted, uniquename.New("code-denied"), fromBucket(""))
	requireLambdaInvalidParameter(t, err, "Your access has been denied by S3, please make sure your request credentials have permission to GetObject for "+bucket+"/function.zip")

	copied := uniquename.New("code-copy")
	_, err = create(lc, copied, fromBucket(lambdatypes.S3ObjectStorageModeCopy))
	require.NoError(t, err)
	_, err = c.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(bucket), Key: aws.String("function.zip")})
	require.NoError(t, err)
	got, err := lc.GetFunction(ctx, &lambda.GetFunctionInput{FunctionName: aws.String(copied)})
	require.NoError(t, err)
	assert.Nil(t, got.Code.ResolvedS3Object)
	download, err := http.Get(aws.ToString(got.Code.Location))
	require.NoError(t, err)
	kept, err := io.ReadAll(download.Body)
	require.NoError(t, download.Body.Close())
	require.NoError(t, err)
	assert.Equal(t, copiedZip, kept, "Lambda keeps its copy of the package after the object is gone")

	referencedZip := lambdaNodeDeploymentZip(t, "'referenced'")
	current := put(referencedZip)
	referenced := uniquename.New("code-reference")
	functionARN := "arn:aws:lambda:us-east-1:123456789012:function:" + referenced
	layerName := uniquename.New("referenced-layer")
	layerARN := "arn:aws:lambda:us-east-1:123456789012:layer:" + layerName
	_, err = create(lc, referenced, fromBucket(lambdatypes.S3ObjectStorageModeReference))
	requireLambdaInvalidParameter(t, err, "Error occurred while GetObject. S3 Error Code: AccessDenied.")
	_, err = c.PutBucketPolicy(ctx, &s3.PutBucketPolicyInput{Bucket: aws.String(bucket), Policy: aws.String(
		`{"Version":"2012-10-17","Statement":[{"Sid":"LambdaSelfManagedCodeAccess","Effect":"Allow",` +
			`"Action":["s3:GetObject","s3:GetObjectVersion"],"Resource":["arn:aws:s3:::` + bucket + `/function.zip"],` +
			`"Principal":{"Service":"lambda.amazonaws.com"},"Condition":{"ArnLike":{"aws:SourceArn":["` + functionARN + `","` + layerARN + `"]}}}]}`)})
	require.NoError(t, err)
	_, err = create(lc, referenced, fromBucket(lambdatypes.S3ObjectStorageModeReference))
	require.NoError(t, err)
	got, err = lc.GetFunction(ctx, &lambda.GetFunctionInput{FunctionName: aws.String(referenced)})
	require.NoError(t, err)
	require.NotNil(t, got.Code.ResolvedS3Object)
	assert.Equal(t, lambdatypes.ResolvedS3Object{S3Bucket: aws.String(bucket), S3Key: aws.String("function.zip"), S3ObjectVersion: aws.String(current)},
		*got.Code.ResolvedS3Object)
	assert.Empty(t, aws.ToString(got.Code.Location), "Lambda keeps no copy of a referenced package")
	sum := sha256.Sum256(referencedZip)
	assert.Equal(t, base64.StdEncoding.EncodeToString(sum[:]), aws.ToString(got.Configuration.CodeSha256))

	layer, err := lc.PublishLayerVersion(ctx, &lambda.PublishLayerVersionInput{
		LayerName: aws.String(layerName),
		Content: &lambdatypes.LayerVersionContentInput{S3Bucket: aws.String(bucket), S3Key: aws.String("function.zip"),
			S3ObjectStorageMode: lambdatypes.S3ObjectStorageModeReference},
	})
	require.NoError(t, err)
	require.NotNil(t, layer.Content.ResolvedS3Object)
	assert.Equal(t, current, aws.ToString(layer.Content.ResolvedS3Object.S3ObjectVersion))
	assert.Empty(t, aws.ToString(layer.Content.Location))

	_, err = lc.UpdateFunctionCode(ctx, &lambda.UpdateFunctionCodeInput{FunctionName: aws.String(referenced),
		S3Bucket: aws.String(bucket), S3Key: aws.String("function.zip")})
	require.NoError(t, err)
	got, err = lc.GetFunction(ctx, &lambda.GetFunctionInput{FunctionName: aws.String(referenced)})
	require.NoError(t, err)
	assert.Nil(t, got.Code.ResolvedS3Object, "UpdateFunctionCode without S3ObjectStorageMode copies the package")
	assert.NotEmpty(t, aws.ToString(got.Code.Location))

	unversioned := uniquename.New("lambda-code-unversioned")
	s3CreateBucket(t, c, unversioned)
	_, err = c.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(unversioned), Key: aws.String("function.zip"),
		Body: bytes.NewReader(lambdaNodeDeploymentZip(t, ""))})
	require.NoError(t, err)
	_, err = c.PutBucketPolicy(ctx, &s3.PutBucketPolicyInput{Bucket: aws.String(unversioned), Policy: aws.String(
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":["s3:GetObject","s3:GetObjectVersion"],` +
			`"Resource":["arn:aws:s3:::` + unversioned + `/*"],"Principal":{"Service":"lambda.amazonaws.com"}}]}`)})
	require.NoError(t, err)
	_, err = create(lc, uniquename.New("code-unversioned"), &lambdatypes.FunctionCode{S3Bucket: aws.String(unversioned),
		S3Key: aws.String("function.zip"), S3ObjectStorageMode: lambdatypes.S3ObjectStorageModeReference})
	requireLambdaInvalidParameter(t, err, "S3 Versioning")

	layer, err = lc.PublishLayerVersion(ctx, &lambda.PublishLayerVersionInput{
		LayerName: aws.String(uniquename.New("copied-layer")),
		Content: &lambdatypes.LayerVersionContentInput{S3Bucket: aws.String(unversioned), S3Key: aws.String("function.zip"),
			S3ObjectStorageMode: lambdatypes.S3ObjectStorageModeCopy},
	})
	require.NoError(t, err)
	assert.Nil(t, layer.Content.ResolvedS3Object)
	assert.NotEmpty(t, aws.ToString(layer.Content.Location))
}
