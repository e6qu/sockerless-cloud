package aws_sdk_test

import (
	"sort"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/smithy-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestEC2_RunInstancesClientTokenIdempotency expects a RunInstances retried
// with the same ClientToken to replay the original reservation. aws-sdk-go-v2
// fills ClientToken (the Smithy idempotencyToken trait) and resends it on
// every retry, so without deduplication a retry doubles the instances. A
// request naming a subnet is idempotent per Availability Zone: the token
// launches anew in another zone, and a retry with other parameters in the
// same zone is refused.
func TestEC2_RunInstancesClientTokenIdempotency(t *testing.T) {
	t.Parallel()
	c := ec2Client()

	vpc, err := c.CreateVpc(ctx, &ec2.CreateVpcInput{CidrBlock: aws.String("10.43.0.0/16")})
	require.NoError(t, err)
	subnet, err := c.CreateSubnet(ctx, &ec2.CreateSubnetInput{
		VpcId: vpc.Vpc.VpcId, CidrBlock: aws.String("10.43.1.0/24"),
		AvailabilityZone: aws.String("us-east-1a"),
	})
	require.NoError(t, err)

	in := &ec2.RunInstancesInput{
		ImageId:      aws.String(ec2AmazonLinuxAMI(t)),
		InstanceType: ec2types.InstanceTypeT3Micro,
		MinCount:     aws.Int32(2),
		MaxCount:     aws.Int32(2),
		SubnetId:     subnet.Subnet.SubnetId,
		ClientToken:  aws.String("fixed-idempotency-token-abc"),
		TagSpecifications: []ec2types.TagSpecification{{
			ResourceType: ec2types.ResourceTypeInstance,
			Tags:         []ec2types.Tag{{Key: aws.String("idem-test"), Value: aws.String("yes")}},
		}},
	}

	ids := func(o *ec2.RunInstancesOutput) []string {
		out := make([]string, 0, len(o.Instances))
		for _, inst := range o.Instances {
			out = append(out, aws.ToString(inst.InstanceId))
		}
		sort.Strings(out)
		return out
	}

	first, err := c.RunInstances(ctx, in)
	require.NoError(t, err)
	terminateEC2InstancesOnCleanup(t, c, first)
	firstIDs := ids(first)
	require.Len(t, firstIDs, 2)

	second, err := c.RunInstances(ctx, in)
	require.NoError(t, err)
	assert.Equal(t, firstIDs, ids(second), "same ClientToken replays the original reservation")
	assert.Equal(t, aws.ToString(first.ReservationId), aws.ToString(second.ReservationId), "same reservation id")

	desc, err := c.DescribeInstances(ctx, &ec2.DescribeInstancesInput{
		Filters: []ec2types.Filter{{Name: aws.String("tag:idem-test"), Values: []string{"yes"}}},
	})
	require.NoError(t, err)
	n := 0
	for _, res := range desc.Reservations {
		n += len(res.Instances)
	}
	assert.Equal(t, 2, n, "retried RunInstances created no extra instances")

	changed := *in
	changed.MaxCount, changed.MinCount = aws.Int32(1), aws.Int32(1)
	_, err = c.RunInstances(ctx, &changed)
	var apiErr smithy.APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, "IdempotentParameterMismatch", apiErr.ErrorCode())

	otherZone, err := c.CreateSubnet(ctx, &ec2.CreateSubnetInput{
		VpcId: vpc.Vpc.VpcId, CidrBlock: aws.String("10.43.2.0/24"),
		AvailabilityZone: aws.String("us-east-1b"),
	})
	require.NoError(t, err)
	elsewhere := changed
	elsewhere.SubnetId = otherZone.Subnet.SubnetId
	third, err := c.RunInstances(ctx, &elsewhere)
	require.NoError(t, err)
	terminateEC2InstancesOnCleanup(t, c, third)
	assert.NotEqual(t, aws.ToString(first.ReservationId), aws.ToString(third.ReservationId),
		"the token launches anew in another Availability Zone")
}
