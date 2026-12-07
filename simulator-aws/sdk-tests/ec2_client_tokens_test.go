package aws_sdk_test

import (
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/smithy-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEC2_ClientTokenReplaysACreate(t *testing.T) {
	t.Parallel()
	c := ec2Client()
	create := func(name, imageID string) (*ec2.CreateLaunchTemplateOutput, error) {
		return c.CreateLaunchTemplate(ctx, &ec2.CreateLaunchTemplateInput{
			LaunchTemplateName: aws.String(name),
			LaunchTemplateData: &ec2types.RequestLaunchTemplateData{ImageId: aws.String(imageID)},
			ClientToken:        aws.String("launch-template-token"),
		})
	}

	first, err := create("client-token-template", "ami-0123456789abcdef0")
	require.NoError(t, err)
	retry, err := create("client-token-template", "ami-0123456789abcdef0")
	require.NoError(t, err, "a retry under the same client token must not fail as a duplicate name")
	assert.Equal(t, aws.ToString(first.LaunchTemplate.LaunchTemplateId), aws.ToString(retry.LaunchTemplate.LaunchTemplateId))

	_, err = create("client-token-other", "ami-0123456789abcdef0")
	var apiErr smithy.APIError
	require.True(t, errors.As(err, &apiErr), "other parameters under the same token: %v", err)
	assert.Equal(t, "IdempotentParameterMismatch", apiErr.ErrorCode())

	described, err := c.DescribeLaunchTemplates(ctx, &ec2.DescribeLaunchTemplatesInput{
		LaunchTemplateNames: []string{"client-token-template"},
	})
	require.NoError(t, err)
	assert.Len(t, described.LaunchTemplates, 1)
	_, err = c.DescribeLaunchTemplates(ctx, &ec2.DescribeLaunchTemplatesInput{
		LaunchTemplateNames: []string{"client-token-other"},
	})
	require.True(t, errors.As(err, &apiErr), "the refused request created a template")
	assert.Equal(t, "InvalidLaunchTemplateName.NotFoundException", apiErr.ErrorCode())
}

// A zonal action holds a token in each Availability Zone apart
// (ec2-api-idempotency.md.gz).
func TestEC2_ClientTokenIsZonal(t *testing.T) {
	t.Parallel()
	c := ec2Client()
	create := func(zone string) string {
		out, err := c.CreateVolume(ctx, &ec2.CreateVolumeInput{
			AvailabilityZone: aws.String(zone),
			Size:             aws.Int32(1),
			ClientToken:      aws.String("zonal-volume-token"),
		})
		require.NoError(t, err)
		return aws.ToString(out.VolumeId)
	}
	inA := create("us-east-1a")
	assert.Equal(t, inA, create("us-east-1a"), "a retry in the same zone replays the volume")
	inB := create("us-east-1b")
	assert.NotEqual(t, inA, inB, "the token creates anew in another zone")
	for _, id := range []string{inA, inB} {
		_, err := c.DeleteVolume(ctx, &ec2.DeleteVolumeInput{VolumeId: aws.String(id)})
		require.NoError(t, err)
	}
}
