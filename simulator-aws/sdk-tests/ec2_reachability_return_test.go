package aws_sdk_test

import (
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// niaAnalyzeFiltered starts an analysis of an existing path with the given
// filters and reads the finished one.
func niaAnalyzeFiltered(t *testing.T, c *ec2.Client, pathID *string, filterIn, filterOut []string) types.NetworkInsightsAnalysis {
	t.Helper()
	started, err := c.StartNetworkInsightsAnalysis(ctx, &ec2.StartNetworkInsightsAnalysisInput{
		NetworkInsightsPathId: pathID, FilterInArns: filterIn, FilterOutArns: filterOut})
	require.NoError(t, err)
	anaID := started.NetworkInsightsAnalysis.NetworkInsightsAnalysisId
	t.Cleanup(func() {
		_, _ = c.DeleteNetworkInsightsAnalysis(ctx, &ec2.DeleteNetworkInsightsAnalysisInput{NetworkInsightsAnalysisId: anaID})
	})
	desc, err := c.DescribeNetworkInsightsAnalyses(ctx, &ec2.DescribeNetworkInsightsAnalysesInput{NetworkInsightsAnalysisIds: []string{aws.ToString(anaID)}})
	require.NoError(t, err)
	require.Len(t, desc.NetworkInsightsAnalyses, 1)
	return desc.NetworkInsightsAnalyses[0]
}

// TestEC2_NetworkInsightsReturnPath expects a found path to carry the reply's
// path from destination to source, a network ACL that refuses the reply to
// block the path, and the include and exclude filters to keep only paths
// through, or around, the resources they name.
func TestEC2_NetworkInsightsReturnPath(t *testing.T) {
	t.Parallel()
	c := ec2Client()
	vpc, err := c.CreateVpc(ctx, &ec2.CreateVpcInput{CidrBlock: aws.String("10.237.0.0/16")})
	require.NoError(t, err)
	vpcID := vpc.Vpc.VpcId
	subnetA := createSubnetFor(t, c, vpcID, "10.237.1.0/24")
	subnetB := createSubnetFor(t, c, vpcID, "10.237.2.0/24")
	sg, err := c.CreateSecurityGroup(ctx, &ec2.CreateSecurityGroupInput{GroupName: aws.String("nia-return"), Description: aws.String("both ends"), VpcId: vpcID})
	require.NoError(t, err)
	_, err = c.AuthorizeSecurityGroupIngress(ctx, &ec2.AuthorizeSecurityGroupIngressInput{
		GroupId: sg.GroupId,
		IpPermissions: []types.IpPermission{{IpProtocol: aws.String("tcp"), FromPort: aws.Int32(443), ToPort: aws.Int32(443),
			UserIdGroupPairs: []types.UserIdGroupPair{{GroupId: sg.GroupId}}}},
	})
	require.NoError(t, err)
	eniA, err := c.CreateNetworkInterface(ctx, &ec2.CreateNetworkInterfaceInput{SubnetId: subnetA, Groups: []string{aws.ToString(sg.GroupId)}})
	require.NoError(t, err)
	eniB, err := c.CreateNetworkInterface(ctx, &ec2.CreateNetworkInterfaceInput{SubnetId: subnetB, Groups: []string{aws.ToString(sg.GroupId)}})
	require.NoError(t, err)
	a, b := aws.ToString(eniA.NetworkInterface.NetworkInterfaceId), aws.ToString(eniB.NetworkInterface.NetworkInterfaceId)

	https := niaAnalyze(t, c, niaTCP(a, b, 443))
	require.True(t, aws.ToBool(https.NetworkPathFound), "%+v", https.Explanations)
	back := https.ReturnPathComponents
	require.NotEmpty(t, back)
	assert.Equal(t, b, aws.ToString(back[0].Component.Id), "the reply leaves the destination")
	assert.Equal(t, a, aws.ToString(back[len(back)-1].Component.Id), "the reply reaches the source")
	assert.Nil(t, back[0].SecurityGroupRule, "security groups admit the reply without a rule")
	var routeArn string
	var acls int
	for i, hop := range back {
		assert.Equal(t, int32(i+1), aws.ToInt32(hop.SequenceNumber))
		if hop.RouteTableRoute != nil {
			assert.Equal(t, "local", aws.ToString(hop.RouteTableRoute.GatewayId))
		}
		if hop.AclRule != nil {
			acls++
		}
	}
	assert.Equal(t, 2, acls, "the reply crosses both subnets' network ACLs")
	for _, hop := range https.ForwardPathComponents {
		if hop.RouteTableRoute != nil {
			routeArn = aws.ToString(hop.Component.Arn)
		}
	}
	require.NotEmpty(t, routeArn)

	pathID := https.NetworkInsightsPathId
	through := niaAnalyzeFiltered(t, c, pathID, []string{routeArn}, nil)
	assert.True(t, aws.ToBool(through.NetworkPathFound), "the path crosses the route table it must traverse")
	assert.Equal(t, []string{routeArn}, through.FilterInArns)
	around := niaAnalyzeFiltered(t, c, pathID, nil, []string{routeArn})
	assert.False(t, aws.ToBool(around.NetworkPathFound), "no path avoids the only route table")
	assert.Equal(t, []string{routeArn}, around.FilterOutArns)
	assert.Empty(t, around.ForwardPathComponents)

	acl, err := c.CreateNetworkAcl(ctx, &ec2.CreateNetworkAclInput{VpcId: vpcID})
	require.NoError(t, err)
	aclID := acl.NetworkAcl.NetworkAclId
	for _, egress := range []bool{false, true} {
		cidr := "0.0.0.0/0"
		if !egress {
			cidr = "10.237.9.0/24"
		}
		_, err = c.CreateNetworkAclEntry(ctx, &ec2.CreateNetworkAclEntryInput{NetworkAclId: aclID, RuleNumber: aws.Int32(100),
			Protocol: aws.String("-1"), RuleAction: types.RuleActionAllow, Egress: aws.Bool(egress), CidrBlock: aws.String(cidr)})
		require.NoError(t, err)
	}
	assoc, err := c.DescribeNetworkAcls(ctx, &ec2.DescribeNetworkAclsInput{Filters: []types.Filter{
		{Name: aws.String("association.subnet-id"), Values: []string{aws.ToString(subnetA)}}}})
	require.NoError(t, err)
	require.Len(t, assoc.NetworkAcls, 1)
	var assocID *string
	for _, as := range assoc.NetworkAcls[0].Associations {
		if aws.ToString(as.SubnetId) == aws.ToString(subnetA) {
			assocID = as.NetworkAclAssociationId
		}
	}
	_, err = c.ReplaceNetworkAclAssociation(ctx, &ec2.ReplaceNetworkAclAssociationInput{AssociationId: assocID, NetworkAclId: aclID})
	require.NoError(t, err)
	refused := niaAnalyze(t, c, niaTCP(a, b, 443))
	assert.False(t, aws.ToBool(refused.NetworkPathFound), "the source subnet's network ACL refuses the reply")
	require.Len(t, refused.Explanations, 1)
	e := refused.Explanations[0]
	assert.Equal(t, "SUBNET_ACL_RESTRICTION", aws.ToString(e.ExplanationCode))
	assert.Equal(t, "ingress", aws.ToString(e.Direction))
	assert.Equal(t, aws.ToString(aclID), aws.ToString(e.Acl.Id))
}
