package cloudtrailorganizationtrail_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/cloudtrail"
	"github.com/aws/aws-sdk-go-v2/service/organizations"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/e6qu/sockerless-cloud/simulator-aws/terraform-tests/internal/tfsim"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCloudTrailOrganizationTrailTerraform creates an organization trail
// through aws_cloudtrail's is_organization_trail, which CloudTrail refuses
// until AWS Organizations trusts it, under the bucket policy
// cloudtrail-organization-trail-cli gives. The trail logs and delivers the
// management account's events under AWSLogs/<organization>/<account>/.
func TestCloudTrailOrganizationTrailTerraform(t *testing.T) {
	env := tfsim.Start(t, ".")
	creds := credentials.NewStaticCredentialsProvider("test", "test", "")
	ct := cloudtrail.New(cloudtrail.Options{Region: "us-east-1", BaseEndpoint: aws.String(env.Endpoint), HTTPClient: env.Client, Credentials: creds})
	org := organizations.New(organizations.Options{Region: "us-east-1", BaseEndpoint: aws.String(env.Endpoint), HTTPClient: env.Client, Credentials: creds})
	buckets := s3.New(s3.Options{Region: "us-east-1", BaseEndpoint: aws.String(env.Endpoint), HTTPClient: env.Client, Credentials: creds})
	ctx := context.Background()

	env.Terraform(t, "init")
	refused := string(env.TerraformFails(t, "apply", "-auto-approve"))
	assert.Contains(t, refused, "CloudTrailAccessNotEnabledException")
	_, err := org.EnableAWSServiceAccess(ctx, &organizations.EnableAWSServiceAccessInput{ServicePrincipal: aws.String("cloudtrail.amazonaws.com")})
	require.NoError(t, err)
	env.Terraform(t, "apply", "-auto-approve")

	var outputs map[string]struct {
		Value string `json:"value"`
	}
	require.NoError(t, json.Unmarshal(env.Terraform(t, "output", "-json"), &outputs))
	trailARN := outputs["trail_arn"].Value
	assert.Equal(t, "arn:aws:cloudtrail:us-east-1:123456789012:trail/tf-organization-trail", trailARN)
	got, err := ct.GetTrail(ctx, &cloudtrail.GetTrailInput{Name: aws.String(trailARN)})
	require.NoError(t, err)
	assert.True(t, aws.ToBool(got.Trail.IsOrganizationTrail))
	assert.True(t, aws.ToBool(got.Trail.IsMultiRegionTrail))

	prefix := "AWSLogs/" + outputs["organization_id"].Value + "/123456789012/CloudTrail/us-east-1/"
	objects, err := buckets.ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: aws.String(outputs["bucket"].Value), Prefix: aws.String(prefix)})
	require.NoError(t, err)
	assert.NotEmpty(t, objects.Contents, "the organization trail delivers the management account's events under %s", prefix)

	env.Terraform(t, "destroy", "-auto-approve")
}
