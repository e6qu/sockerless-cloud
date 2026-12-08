package lambdas3code_test

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/lambda"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/e6qu/sockerless-cloud/simulator-aws/terraform-tests/internal/tfsim"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestLambdaS3CodeTerraform deploys aws_lambda_function from an object
// version in a versioned bucket. Lambda reads the package through GetObject
// with the provider's credentials and keeps its own copy, which GetFunction
// serves after the object version is gone.
func TestLambdaS3CodeTerraform(t *testing.T) {
	env := tfsim.Start(t, ".")
	creds := credentials.NewStaticCredentialsProvider("test", "test", "")
	functions := lambda.New(lambda.Options{Region: "us-east-1", BaseEndpoint: aws.String(env.Endpoint), HTTPClient: env.Client, Credentials: creds})
	objects := s3.New(s3.Options{Region: "us-east-1", BaseEndpoint: aws.String(env.Endpoint), HTTPClient: env.Client, Credentials: creds})
	ctx := context.Background()

	env.Terraform(t, "init")
	env.Terraform(t, "apply", "-auto-approve")
	var outputs map[string]struct {
		Value string `json:"value"`
	}
	require.NoError(t, json.Unmarshal(env.Terraform(t, "output", "-json"), &outputs))
	assert.Equal(t, outputs["archive_sha256"].Value, outputs["code_sha256"].Value)

	// -detailed-exitcode exits 2 on a diff: the function reads back as written.
	env.Terraform(t, "plan", "-detailed-exitcode")

	archive, err := os.ReadFile(filepath.Join(".", outputs["archive_path"].Value))
	require.NoError(t, err)
	versions, err := objects.ListObjectVersions(ctx, &s3.ListObjectVersionsInput{Bucket: aws.String(outputs["bucket"].Value)})
	require.NoError(t, err)
	for _, version := range versions.Versions {
		_, err := objects.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(outputs["bucket"].Value),
			Key: version.Key, VersionId: version.VersionId})
		require.NoError(t, err)
	}
	got, err := functions.GetFunction(ctx, &lambda.GetFunctionInput{FunctionName: aws.String(outputs["function_name"].Value)})
	require.NoError(t, err)
	download, err := env.Client.Get(aws.ToString(got.Code.Location))
	require.NoError(t, err)
	kept, err := io.ReadAll(download.Body)
	require.NoError(t, download.Body.Close())
	require.NoError(t, err)
	assert.Equal(t, archive, kept, "Lambda serves its copy of the package")

	env.Terraform(t, "destroy", "-auto-approve")
}
