package aws_cli_test

import (
	"strconv"
	"testing"

	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestLambdaCLI_S3CodeStorageModes deploys a function from Amazon S3 with
// --code S3ObjectStorageMode=REFERENCE, which Lambda reads as
// lambda.amazonaws.com once the bucket policy lambda-self-managed-storage
// gives admits it, then moves it back to Lambda-managed storage with
// update-function-code, which copies whenever --s3-object-storage-mode is
// left out.
func TestLambdaCLI_S3CodeStorageModes(t *testing.T) {
	t.Parallel()
	bucket := uniquename.New("cli-lambda-code-modes")
	function := uniquename.New("cli-code-reference")
	layer := uniquename.New("cli-referenced-layer")
	runCLI(t, awsCLI("s3api", "create-bucket", "--bucket", bucket))
	runCLI(t, awsCLI("s3api", "put-bucket-versioning", "--bucket", bucket, "--versioning-configuration", "Status=Enabled"))
	var put struct {
		VersionId string `json:"VersionId"`
	}
	parseJSON(t, runCLI(t, awsCLI("s3api", "put-object", "--bucket", bucket, "--key", "function.zip",
		"--body", createLambdaSourceZip(t, function, `exports.handler = async () => "referenced";`))), &put)
	role := cliServiceRole(t, "lambda.amazonaws.com")
	createArgs := []string{"lambda", "create-function", "--function-name", function, "--runtime", "nodejs20.x",
		"--role", role, "--handler", "index.handler",
		"--code", "S3Bucket=" + bucket + ",S3Key=function.zip,S3ObjectStorageMode=REFERENCE"}

	refused := runCLIExpectError(t, awsCLI(createArgs...))
	assert.Contains(t, refused, "InvalidParameterValueException")
	assert.Contains(t, refused, "Error occurred while GetObject. S3 Error Code: AccessDenied.")
	runCLI(t, awsCLI("s3api", "put-bucket-policy", "--bucket", bucket, "--policy",
		`{"Version":"2012-10-17","Statement":[{"Sid":"LambdaSelfManagedCodeAccess","Effect":"Allow",`+
			`"Action":["s3:GetObject","s3:GetObjectVersion"],"Resource":["arn:aws:s3:::`+bucket+`/function.zip"],`+
			`"Principal":{"Service":"lambda.amazonaws.com"},"Condition":{"ArnLike":{"aws:SourceArn":[`+
			`"arn:aws:lambda:us-east-1:123456789012:function:`+function+`","arn:aws:lambda:us-east-1:123456789012:layer:`+layer+`"]}}}]}`))
	runCLI(t, awsCLI(createArgs...))
	t.Cleanup(func() { _ = awsCLI("lambda", "delete-function", "--function-name", function).Run() })

	type resolved struct {
		S3Bucket        string `json:"S3Bucket"`
		S3Key           string `json:"S3Key"`
		S3ObjectVersion string `json:"S3ObjectVersion"`
	}
	var got struct {
		Code struct {
			Location         string    `json:"Location"`
			ResolvedS3Object *resolved `json:"ResolvedS3Object"`
		} `json:"Code"`
	}
	parseJSON(t, runCLI(t, awsCLI("lambda", "get-function", "--function-name", function)), &got)
	require.NotNil(t, got.Code.ResolvedS3Object)
	assert.Equal(t, resolved{S3Bucket: bucket, S3Key: "function.zip", S3ObjectVersion: put.VersionId}, *got.Code.ResolvedS3Object)
	assert.Empty(t, got.Code.Location)

	var published struct {
		Content struct {
			ResolvedS3Object *resolved `json:"ResolvedS3Object"`
		} `json:"Content"`
	}
	parseJSON(t, runCLI(t, awsCLI("lambda", "publish-layer-version", "--layer-name", layer,
		"--content", "S3Bucket="+bucket+",S3Key=function.zip,S3ObjectStorageMode=REFERENCE")), &published)
	require.NotNil(t, published.Content.ResolvedS3Object)
	assert.Equal(t, put.VersionId, published.Content.ResolvedS3Object.S3ObjectVersion)

	runCLI(t, awsCLI("lambda", "update-function-code", "--function-name", function, "--s3-bucket", bucket, "--s3-key", "function.zip"))
	got.Code.ResolvedS3Object = nil
	parseJSON(t, runCLI(t, awsCLI("lambda", "get-function", "--function-name", function)), &got)
	assert.Nil(t, got.Code.ResolvedS3Object)
	assert.NotEmpty(t, got.Code.Location)
}

// TestLambdaCLI_CodeStorageUsage reads get-account-settings as a function,
// its published version and a layer version each consume Lambda-managed
// storage, and as deleting them frees it.
func TestLambdaCLI_CodeStorageUsage(t *testing.T) {
	type settings struct {
		AccountLimit struct {
			TotalCodeSize int64 `json:"TotalCodeSize"`
		} `json:"AccountLimit"`
		AccountUsage struct {
			TotalCodeSize int64 `json:"TotalCodeSize"`
			FunctionCount int64 `json:"FunctionCount"`
		} `json:"AccountUsage"`
	}
	usage := func() settings {
		var got settings
		parseJSON(t, runCLI(t, awsCLI("lambda", "get-account-settings")), &got)
		assert.Equal(t, int64(300)<<30, got.AccountLimit.TotalCodeSize)
		return got
	}
	base := usage()
	function := uniquename.New("cli-storage")
	var created struct {
		CodeSize int64 `json:"CodeSize"`
	}
	parseJSON(t, runCLI(t, awsCLI("lambda", "create-function", "--function-name", function, "--runtime", "nodejs20.x",
		"--role", cliServiceRole(t, "lambda.amazonaws.com"), "--handler", "index.handler",
		"--zip-file", "fileb://"+createLambdaSourceZip(t, function, `exports.handler = async () => "stored";`))), &created)
	t.Cleanup(func() { _ = awsCLI("lambda", "delete-function", "--function-name", function).Run() })
	require.Positive(t, created.CodeSize)
	runCLI(t, awsCLI("lambda", "publish-version", "--function-name", function))
	layer := uniquename.New("cli-storage-layer")
	var published struct {
		Version int64 `json:"Version"`
		Content struct {
			CodeSize int64 `json:"CodeSize"`
		} `json:"Content"`
	}
	parseJSON(t, runCLI(t, awsCLI("lambda", "publish-layer-version", "--layer-name", layer,
		"--zip-file", "fileb://"+createLambdaSourceZip(t, layer, `exports.shared = 1;`))), &published)
	got := usage()
	assert.Equal(t, base.AccountUsage.TotalCodeSize+2*created.CodeSize+published.Content.CodeSize, got.AccountUsage.TotalCodeSize)
	assert.Equal(t, base.AccountUsage.FunctionCount+1, got.AccountUsage.FunctionCount)

	runCLI(t, awsCLI("lambda", "delete-function", "--function-name", function))
	runCLI(t, awsCLI("lambda", "delete-layer-version", "--layer-name", layer, "--version-number", strconv.FormatInt(published.Version, 10)))
	assert.Equal(t, base.AccountUsage, usage().AccountUsage)
}
