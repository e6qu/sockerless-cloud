package aws_sdk_test

import (
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/smithy-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestEC2_DescribeRefusesUnknownIDs names a security group, an allocation and
// a public IP that do not exist: each describe refuses with the code Amazon
// EC2 documents instead of answering an empty set, while a known ID beside
// them still answers.
func TestEC2_DescribeRefusesUnknownIDs(t *testing.T) {
	t.Parallel()
	c := ec2Client()
	code := func(err error) string {
		var apiErr smithy.APIError
		require.ErrorAs(t, err, &apiErr)
		return apiErr.ErrorCode()
	}

	_, err := c.DescribeSecurityGroups(ctx, &ec2.DescribeSecurityGroupsInput{GroupIds: []string{"sg-0123456789abcdef0"}})
	assert.Equal(t, "InvalidGroup.NotFound", code(err))
	_, err = c.DescribeAddresses(ctx, &ec2.DescribeAddressesInput{AllocationIds: []string{"eipalloc-0123456789abcdef0"}})
	assert.Equal(t, "InvalidAllocationID.NotFound", code(err))
	_, err = c.DescribeAddresses(ctx, &ec2.DescribeAddressesInput{PublicIps: []string{"203.0.113.250"}})
	assert.Equal(t, "InvalidAddress.NotFound", code(err))

	allocated, err := c.AllocateAddress(ctx, &ec2.AllocateAddressInput{})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = c.ReleaseAddress(ctx, &ec2.ReleaseAddressInput{AllocationId: allocated.AllocationId}) })
	got, err := c.DescribeAddresses(ctx, &ec2.DescribeAddressesInput{AllocationIds: []string{aws.ToString(allocated.AllocationId)}})
	require.NoError(t, err)
	require.Len(t, got.Addresses, 1)
	assert.Equal(t, aws.ToString(allocated.PublicIp), aws.ToString(got.Addresses[0].PublicIp))
	_, err = c.DescribeAddresses(ctx, &ec2.DescribeAddressesInput{
		AllocationIds: []string{aws.ToString(allocated.AllocationId), "eipalloc-0123456789abcdef1"},
	})
	assert.Equal(t, "InvalidAllocationID.NotFound", code(err))
}
