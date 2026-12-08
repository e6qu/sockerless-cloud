package cloudtrailmemberaccount_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/cloudtrail"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/e6qu/sockerless-cloud/simulator-aws/terraform-tests/internal/tfsim"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCloudTrailMemberAccountTerraform creates a member account and, in the
// management account, a bucket whose policy admits the member's trail. A
// second configuration's provider assumes the member account's
// OrganizationAccountAccessRole and creates aws_cloudtrail there: the trail
// belongs to the member account, the management account does not list it,
// and it delivers the member account's events under AWSLogs/<member>/.
func TestCloudTrailMemberAccountTerraform(t *testing.T) {
	env := tfsim.Start(t, ".")
	creds := credentials.NewStaticCredentialsProvider("test", "test", "")
	ct := cloudtrail.New(cloudtrail.Options{Region: "us-east-1", BaseEndpoint: aws.String(env.Endpoint), HTTPClient: env.Client, Credentials: creds})
	buckets := s3.New(s3.Options{Region: "us-east-1", BaseEndpoint: aws.String(env.Endpoint), HTTPClient: env.Client, Credentials: creds})
	ctx := context.Background()

	env.Terraform(t, "init")
	env.Terraform(t, "apply", "-auto-approve")
	var outputs map[string]struct {
		Value string `json:"value"`
	}
	require.NoError(t, json.Unmarshal(env.Terraform(t, "output", "-json"), &outputs))
	member, bucket := outputs["member_account_id"].Value, outputs["bucket"].Value
	require.Regexp(t, `^\d{12}$`, member)

	inMember := env.In("member")
	inMember.Terraform(t, "init")
	vars := []string{"-auto-approve", "-var", "member_account_id=" + member, "-var", "bucket=" + bucket}
	inMember.Terraform(t, append([]string{"apply"}, vars...)...)
	require.NoError(t, json.Unmarshal(inMember.Terraform(t, "output", "-json"), &outputs))
	trailARN := "arn:aws:cloudtrail:us-east-1:" + member + ":trail/tf-member-trail"
	assert.Equal(t, trailARN, outputs["trail_arn"].Value, "the trail belongs to the member account")

	listed, err := ct.ListTrails(ctx, &cloudtrail.ListTrailsInput{})
	require.NoError(t, err)
	for _, trail := range listed.Trails {
		assert.NotEqual(t, trailARN, aws.ToString(trail.TrailARN), "the management account lists the member's trail")
	}

	objects, err := buckets.ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: aws.String(bucket), Prefix: aws.String("AWSLogs/")})
	require.NoError(t, err)
	require.NotEmpty(t, objects.Contents, "the member's trail delivers the provider's calls after it started logging")
	for _, object := range objects.Contents {
		assert.Contains(t, aws.ToString(object.Key), "AWSLogs/"+member+"/CloudTrail/us-east-1/")
		got, err := buckets.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(bucket), Key: object.Key})
		require.NoError(t, err)
		compressed, err := io.ReadAll(got.Body)
		require.NoError(t, got.Body.Close())
		require.NoError(t, err)
		unzipped, err := gzip.NewReader(bytes.NewReader(compressed))
		require.NoError(t, err)
		var file struct {
			Records []struct {
				EventName          string `json:"eventName"`
				RecipientAccountId string `json:"recipientAccountId"`
			} `json:"Records"`
		}
		require.NoError(t, json.NewDecoder(unzipped).Decode(&file))
		for _, record := range file.Records {
			assert.Equal(t, member, record.RecipientAccountId, "the member's trail delivers %s of another account", record.EventName)
		}
	}

	inMember.Terraform(t, append([]string{"destroy"}, vars...)...)
	env.Terraform(t, "destroy", "-auto-approve")
}
