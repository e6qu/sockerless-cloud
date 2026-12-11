package aws_sdk_test

import (
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/smithy-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func ec2DescribeResourceTags(t *testing.T, client *ec2.Client, id string) map[string]string {
	t.Helper()
	out, err := client.DescribeTags(ctx, &ec2.DescribeTagsInput{
		Filters: []types.Filter{{Name: aws.String("resource-id"), Values: []string{id}}},
	})
	require.NoError(t, err)
	tags := map[string]string{}
	for _, tag := range out.Tags {
		require.Equal(t, id, aws.ToString(tag.ResourceId))
		tags[aws.ToString(tag.Key)] = aws.ToString(tag.Value)
	}
	return tags
}

// TestEC2_TagsReachEveryResourceType tags a VPC, a subnet and a security
// group through CreateTags, reads them back through DescribeTags under each
// resource's type and through the resource's own Describe, and removes them
// through DeleteTags as the model defines its Tags parameter.
func TestEC2_TagsReachEveryResourceType(t *testing.T) {
	t.Parallel()
	client := ec2Client()
	vpc, err := client.CreateVpc(ctx, &ec2.CreateVpcInput{CidrBlock: aws.String("10.214.0.0/16")})
	require.NoError(t, err)
	vpcID := aws.ToString(vpc.Vpc.VpcId)
	subnet, err := client.CreateSubnet(ctx, &ec2.CreateSubnetInput{VpcId: aws.String(vpcID), CidrBlock: aws.String("10.214.1.0/24")})
	require.NoError(t, err)
	subnetID := aws.ToString(subnet.Subnet.SubnetId)
	group, err := client.CreateSecurityGroup(ctx, &ec2.CreateSecurityGroupInput{
		GroupName: aws.String("sdk-tags-reach"), Description: aws.String("tags"), VpcId: aws.String(vpcID),
	})
	require.NoError(t, err)
	groupID := aws.ToString(group.GroupId)
	t.Cleanup(func() {
		_, _ = client.DeleteSecurityGroup(ctx, &ec2.DeleteSecurityGroupInput{GroupId: aws.String(groupID)})
		_, _ = client.DeleteSubnet(ctx, &ec2.DeleteSubnetInput{SubnetId: aws.String(subnetID)})
		_, _ = client.DeleteVpc(ctx, &ec2.DeleteVpcInput{VpcId: aws.String(vpcID)})
	})

	resources := []string{vpcID, subnetID, groupID}
	_, err = client.CreateTags(ctx, &ec2.CreateTagsInput{
		Resources: resources,
		Tags: []types.Tag{
			{Key: aws.String("env"), Value: aws.String("test")},
			{Key: aws.String("team"), Value: aws.String("infra")},
			{Key: aws.String("blank"), Value: aws.String("")},
		},
	})
	require.NoError(t, err)

	wantType := map[string]string{vpcID: "vpc", subnetID: "subnet", groupID: "security-group"}
	for _, id := range resources {
		out, err := client.DescribeTags(ctx, &ec2.DescribeTagsInput{
			Filters: []types.Filter{{Name: aws.String("resource-id"), Values: []string{id}}},
		})
		require.NoError(t, err)
		require.Len(t, out.Tags, 3)
		for _, tag := range out.Tags {
			assert.Equal(t, wantType[id], string(tag.ResourceType))
		}
	}
	vpcs, err := client.DescribeVpcs(ctx, &ec2.DescribeVpcsInput{VpcIds: []string{vpcID}})
	require.NoError(t, err)
	require.Len(t, vpcs.Vpcs, 1)
	assert.Len(t, vpcs.Vpcs[0].Tags, 3, "DescribeVpcs carries the tags CreateTags wrote")

	// A value that differs keeps the tag; an empty value matches only an
	// empty tag value; a key alone matches any value.
	_, err = client.DeleteTags(ctx, &ec2.DeleteTagsInput{
		Resources: resources,
		Tags: []types.Tag{
			{Key: aws.String("team"), Value: aws.String("data")},
			{Key: aws.String("env"), Value: aws.String("")},
			{Key: aws.String("blank"), Value: aws.String("")},
		},
	})
	require.NoError(t, err)
	for _, id := range resources {
		assert.Equal(t, map[string]string{"env": "test", "team": "infra"}, ec2DescribeResourceTags(t, client, id))
	}
	_, err = client.DeleteTags(ctx, &ec2.DeleteTagsInput{
		Resources: []string{vpcID},
		Tags:      []types.Tag{{Key: aws.String("team")}},
	})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"env": "test"}, ec2DescribeResourceTags(t, client, vpcID))

	// No Tags deletes every user-defined tag.
	_, err = client.DeleteTags(ctx, &ec2.DeleteTagsInput{Resources: []string{subnetID, groupID}})
	require.NoError(t, err)
	assert.Empty(t, ec2DescribeResourceTags(t, client, subnetID))
	assert.Empty(t, ec2DescribeResourceTags(t, client, groupID))

	_, err = client.CreateTags(ctx, &ec2.CreateTagsInput{
		Resources: []string{vpcID, "vpc-0000000000000dead"},
		Tags:      []types.Tag{{Key: aws.String("late"), Value: aws.String("x")}},
	})
	var apiErr smithy.APIError
	require.True(t, errors.As(err, &apiErr), "CreateTags on an ID no resource holds: %v", err)
	assert.Equal(t, "InvalidID", apiErr.ErrorCode())
	assert.Equal(t, map[string]string{"env": "test"}, ec2DescribeResourceTags(t, client, vpcID), "a refused request tags nothing")

	many := make([]types.Tag, 50)
	for i := range many {
		many[i] = types.Tag{Key: aws.String("k" + string(rune('A'+i/26)) + string(rune('a'+i%26))), Value: aws.String("v")}
	}
	_, err = client.CreateTags(ctx, &ec2.CreateTagsInput{Resources: []string{vpcID}, Tags: many})
	require.True(t, errors.As(err, &apiErr), "a 51st tag: %v", err)
	assert.Equal(t, "TagLimitExceeded", apiErr.ErrorCode())
}
