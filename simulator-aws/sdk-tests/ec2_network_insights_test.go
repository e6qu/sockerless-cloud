package aws_sdk_test

import (
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// niaAnalyze creates a path, starts its analysis and reads the finished one.
func niaAnalyze(t *testing.T, c *ec2.Client, in *ec2.CreateNetworkInsightsPathInput) types.NetworkInsightsAnalysis {
	t.Helper()
	path, err := c.CreateNetworkInsightsPath(ctx, in)
	require.NoError(t, err)
	pathID := path.NetworkInsightsPath.NetworkInsightsPathId
	t.Cleanup(func() {
		_, _ = c.DeleteNetworkInsightsPath(ctx, &ec2.DeleteNetworkInsightsPathInput{NetworkInsightsPathId: pathID})
	})
	started, err := c.StartNetworkInsightsAnalysis(ctx, &ec2.StartNetworkInsightsAnalysisInput{NetworkInsightsPathId: pathID})
	require.NoError(t, err)
	assert.Equal(t, types.AnalysisStatusRunning, started.NetworkInsightsAnalysis.Status, "an analysis starts running")
	anaID := started.NetworkInsightsAnalysis.NetworkInsightsAnalysisId
	t.Cleanup(func() {
		_, _ = c.DeleteNetworkInsightsAnalysis(ctx, &ec2.DeleteNetworkInsightsAnalysisInput{NetworkInsightsAnalysisId: anaID})
	})
	desc, err := c.DescribeNetworkInsightsAnalyses(ctx, &ec2.DescribeNetworkInsightsAnalysesInput{
		NetworkInsightsAnalysisIds: []string{aws.ToString(anaID)}})
	require.NoError(t, err)
	require.Len(t, desc.NetworkInsightsAnalyses, 1)
	ana := desc.NetworkInsightsAnalyses[0]
	require.Equal(t, types.AnalysisStatusSucceeded, ana.Status)
	assert.Equal(t, aws.ToString(pathID), aws.ToString(ana.NetworkInsightsPathId))
	return ana
}

func niaTCP(src, dst string, port int32) *ec2.CreateNetworkInsightsPathInput {
	return &ec2.CreateNetworkInsightsPathInput{Source: aws.String(src), Destination: aws.String(dst),
		Protocol: types.ProtocolTcp, DestinationPort: aws.Int32(port)}
}

// TestEC2_NetworkInsightsReachability expects each analysis to trace its path
// through the security groups, network ACLs and route tables, and to name the
// component that blocks a path it cannot find.
func TestEC2_NetworkInsightsReachability(t *testing.T) {
	t.Parallel()
	c := ec2Client()
	vpc, err := c.CreateVpc(ctx, &ec2.CreateVpcInput{CidrBlock: aws.String("10.235.0.0/16")})
	require.NoError(t, err)
	vpcID := vpc.Vpc.VpcId
	subnetA := createSubnetFor(t, c, vpcID, "10.235.1.0/24")
	subnetB := createSubnetFor(t, c, vpcID, "10.235.2.0/24")
	srcSG, err := c.CreateSecurityGroup(ctx, &ec2.CreateSecurityGroupInput{GroupName: aws.String("nia-src"), Description: aws.String("client"), VpcId: vpcID})
	require.NoError(t, err)
	dstSG, err := c.CreateSecurityGroup(ctx, &ec2.CreateSecurityGroupInput{GroupName: aws.String("nia-dst"), Description: aws.String("server"), VpcId: vpcID})
	require.NoError(t, err)
	_, err = c.AuthorizeSecurityGroupIngress(ctx, &ec2.AuthorizeSecurityGroupIngressInput{
		GroupId: dstSG.GroupId,
		IpPermissions: []types.IpPermission{{IpProtocol: aws.String("tcp"), FromPort: aws.Int32(443), ToPort: aws.Int32(443),
			UserIdGroupPairs: []types.UserIdGroupPair{{GroupId: srcSG.GroupId}}}},
	})
	require.NoError(t, err)
	eniA, err := c.CreateNetworkInterface(ctx, &ec2.CreateNetworkInterfaceInput{SubnetId: subnetA, Groups: []string{aws.ToString(srcSG.GroupId)}})
	require.NoError(t, err)
	eniB, err := c.CreateNetworkInterface(ctx, &ec2.CreateNetworkInterfaceInput{SubnetId: subnetB, Groups: []string{aws.ToString(dstSG.GroupId)}})
	require.NoError(t, err)
	a, b := aws.ToString(eniA.NetworkInterface.NetworkInterfaceId), aws.ToString(eniB.NetworkInterface.NetworkInterfaceId)

	https := niaAnalyze(t, c, niaTCP(a, b, 443))
	require.True(t, aws.ToBool(https.NetworkPathFound), "%+v", https.Explanations)
	hops := https.ForwardPathComponents
	require.NotEmpty(t, hops)
	assert.Equal(t, a, aws.ToString(hops[0].Component.Id))
	assert.Equal(t, "egress", aws.ToString(hops[0].SecurityGroupRule.Direction))
	last := hops[len(hops)-1]
	assert.Equal(t, b, aws.ToString(last.Component.Id))
	assert.Equal(t, aws.ToString(dstSG.GroupId), aws.ToString(last.SecurityGroupRule.SecurityGroupId))
	var local bool
	for _, hop := range hops {
		local = local || (hop.RouteTableRoute != nil && aws.ToString(hop.RouteTableRoute.GatewayId) == "local")
	}
	assert.True(t, local, "the path crosses the VPC's local route")

	ssh := niaAnalyze(t, c, niaTCP(a, b, 22))
	assert.False(t, aws.ToBool(ssh.NetworkPathFound))
	require.Len(t, ssh.Explanations, 1)
	assert.Equal(t, "ENI_SG_RULES_MISMATCH", aws.ToString(ssh.Explanations[0].ExplanationCode))
	assert.Equal(t, "ingress", aws.ToString(ssh.Explanations[0].Direction))
	assert.Equal(t, b, aws.ToString(ssh.Explanations[0].NetworkInterface.Id))

	acl, err := c.CreateNetworkAcl(ctx, &ec2.CreateNetworkAclInput{VpcId: vpcID})
	require.NoError(t, err)
	aclID := acl.NetworkAcl.NetworkAclId
	assoc, err := c.DescribeNetworkAcls(ctx, &ec2.DescribeNetworkAclsInput{Filters: []types.Filter{
		{Name: aws.String("association.subnet-id"), Values: []string{aws.ToString(subnetB)}}}})
	require.NoError(t, err)
	require.Len(t, assoc.NetworkAcls, 1)
	var assocID *string
	for _, as := range assoc.NetworkAcls[0].Associations {
		if aws.ToString(as.SubnetId) == aws.ToString(subnetB) {
			assocID = as.NetworkAclAssociationId
		}
	}
	_, err = c.ReplaceNetworkAclAssociation(ctx, &ec2.ReplaceNetworkAclAssociationInput{AssociationId: assocID, NetworkAclId: aclID})
	require.NoError(t, err)
	blocked := niaAnalyze(t, c, niaTCP(a, b, 443))
	assert.False(t, aws.ToBool(blocked.NetworkPathFound))
	require.Len(t, blocked.Explanations, 1)
	e := blocked.Explanations[0]
	assert.Equal(t, "SUBNET_ACL_RESTRICTION", aws.ToString(e.ExplanationCode))
	assert.Equal(t, "ingress", aws.ToString(e.Direction))
	assert.Equal(t, aws.ToString(aclID), aws.ToString(e.Acl.Id))
	assert.Equal(t, int32(32767), aws.ToInt32(e.AclRule.RuleNumber), "a new network ACL denies through its last rule")

	igw, err := c.CreateInternetGateway(ctx, &ec2.CreateInternetGatewayInput{})
	require.NoError(t, err)
	igwID := aws.ToString(igw.InternetGateway.InternetGatewayId)
	_, err = c.AttachInternetGateway(ctx, &ec2.AttachInternetGatewayInput{InternetGatewayId: aws.String(igwID), VpcId: vpcID})
	require.NoError(t, err)
	rt, err := c.CreateRouteTable(ctx, &ec2.CreateRouteTableInput{VpcId: vpcID})
	require.NoError(t, err)
	_, err = c.CreateRoute(ctx, &ec2.CreateRouteInput{RouteTableId: rt.RouteTable.RouteTableId,
		DestinationCidrBlock: aws.String("0.0.0.0/0"), GatewayId: aws.String(igwID)})
	require.NoError(t, err)
	_, err = c.AssociateRouteTable(ctx, &ec2.AssociateRouteTableInput{RouteTableId: rt.RouteTable.RouteTableId, SubnetId: subnetA})
	require.NoError(t, err)
	toInternet := &ec2.CreateNetworkInsightsPathInput{Source: aws.String(a), Destination: aws.String(igwID), Protocol: types.ProtocolTcp}
	private := niaAnalyze(t, c, toInternet)
	assert.False(t, aws.ToBool(private.NetworkPathFound))
	require.Len(t, private.Explanations, 1)
	assert.Equal(t, "IGW_PUBLIC_IP_ASSOCIATION_FOR_EGRESS", aws.ToString(private.Explanations[0].ExplanationCode))

	eip, err := c.AllocateAddress(ctx, &ec2.AllocateAddressInput{Domain: types.DomainTypeVpc})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = c.ReleaseAddress(ctx, &ec2.ReleaseAddressInput{AllocationId: eip.AllocationId}) })
	eipAssoc, err := c.AssociateAddress(ctx, &ec2.AssociateAddressInput{AllocationId: eip.AllocationId, NetworkInterfaceId: aws.String(a)})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = c.DisassociateAddress(ctx, &ec2.DisassociateAddressInput{AssociationId: eipAssoc.AssociationId})
	})
	public := niaAnalyze(t, c, toInternet)
	require.True(t, aws.ToBool(public.NetworkPathFound), "%+v", public.Explanations)
	out := public.ForwardPathComponents
	assert.Equal(t, igwID, aws.ToString(out[len(out)-1].Component.Id))

	natSubnet := createSubnetFor(t, c, vpcID, "10.235.3.0/24")
	_, err = c.AssociateRouteTable(ctx, &ec2.AssociateRouteTableInput{RouteTableId: rt.RouteTable.RouteTableId, SubnetId: natSubnet})
	require.NoError(t, err)
	natEIP, err := c.AllocateAddress(ctx, &ec2.AllocateAddressInput{Domain: types.DomainTypeVpc})
	require.NoError(t, err)
	nat, err := c.CreateNatGateway(ctx, &ec2.CreateNatGatewayInput{SubnetId: natSubnet, AllocationId: natEIP.AllocationId})
	require.NoError(t, err)
	natID := aws.ToString(nat.NatGateway.NatGatewayId)
	t.Cleanup(func() {
		_, _ = c.DeleteNatGateway(ctx, &ec2.DeleteNatGatewayInput{NatGatewayId: aws.String(natID)})
		_ = ec2.NewNatGatewayDeletedWaiter(c).Wait(ctx, &ec2.DescribeNatGatewaysInput{NatGatewayIds: []string{natID}}, 2*time.Minute)
		_, _ = c.ReleaseAddress(ctx, &ec2.ReleaseAddressInput{AllocationId: natEIP.AllocationId})
	})
	require.NoError(t, ec2.NewNatGatewayAvailableWaiter(c).Wait(ctx, &ec2.DescribeNatGatewaysInput{NatGatewayIds: []string{natID}}, 2*time.Minute))
	privateSubnet := createSubnetFor(t, c, vpcID, "10.235.4.0/24")
	natRT, err := c.CreateRouteTable(ctx, &ec2.CreateRouteTableInput{VpcId: vpcID})
	require.NoError(t, err)
	_, err = c.CreateRoute(ctx, &ec2.CreateRouteInput{RouteTableId: natRT.RouteTable.RouteTableId,
		DestinationCidrBlock: aws.String("0.0.0.0/0"), NatGatewayId: aws.String(natID)})
	require.NoError(t, err)
	_, err = c.AssociateRouteTable(ctx, &ec2.AssociateRouteTableInput{RouteTableId: natRT.RouteTable.RouteTableId, SubnetId: privateSubnet})
	require.NoError(t, err)
	eniD, err := c.CreateNetworkInterface(ctx, &ec2.CreateNetworkInterfaceInput{SubnetId: privateSubnet, Groups: []string{aws.ToString(srcSG.GroupId)}})
	require.NoError(t, err)
	viaNat := niaAnalyze(t, c, &ec2.CreateNetworkInsightsPathInput{Source: eniD.NetworkInterface.NetworkInterfaceId,
		Destination: aws.String(igwID), Protocol: types.ProtocolTcp})
	require.True(t, aws.ToBool(viaNat.NetworkPathFound), "%+v", viaNat.Explanations)
	var crossed bool
	for _, hop := range viaNat.ForwardPathComponents {
		crossed = crossed || aws.ToString(hop.Component.Id) == natID
	}
	assert.True(t, crossed, "the path crosses the NAT gateway")
	hops = viaNat.ForwardPathComponents
	assert.Equal(t, igwID, aws.ToString(hops[len(hops)-1].Component.Id))
}

// TestEC2_NetworkInsightsAccessScope runs a Network Access Analyzer scope
// analysis that finds nothing.
func TestEC2_NetworkInsightsAccessScope(t *testing.T) {
	t.Parallel()
	client := ec2Client()

	scopeOut, err := client.CreateNetworkInsightsAccessScope(ctx, &ec2.CreateNetworkInsightsAccessScopeInput{
		TagSpecifications: []types.TagSpecification{{
			ResourceType: types.ResourceTypeNetworkInsightsAccessScope,
			Tags:         []types.Tag{{Key: aws.String("Name"), Value: aws.String("nis-sdk")}},
		}},
	})
	require.NoError(t, err)
	scope := scopeOut.NetworkInsightsAccessScope
	require.NotNil(t, scope)
	scopeID := aws.ToString(scope.NetworkInsightsAccessScopeId)
	assert.Contains(t, scopeID, "nis-")
	assert.Contains(t, aws.ToString(scope.NetworkInsightsAccessScopeArn), "network-insights-access-scope/")
	require.NotNil(t, scopeOut.NetworkInsightsAccessScopeContent)
	assert.Equal(t, scopeID, aws.ToString(scopeOut.NetworkInsightsAccessScopeContent.NetworkInsightsAccessScopeId))
	defer func() {
		_, _ = client.DeleteNetworkInsightsAccessScope(ctx, &ec2.DeleteNetworkInsightsAccessScopeInput{
			NetworkInsightsAccessScopeId: aws.String(scopeID),
		})
	}()

	descScope, err := client.DescribeNetworkInsightsAccessScopes(ctx, &ec2.DescribeNetworkInsightsAccessScopesInput{
		NetworkInsightsAccessScopeIds: []string{scopeID},
	})
	require.NoError(t, err)
	require.Len(t, descScope.NetworkInsightsAccessScopes, 1)

	contentOut, err := client.GetNetworkInsightsAccessScopeContent(ctx, &ec2.GetNetworkInsightsAccessScopeContentInput{
		NetworkInsightsAccessScopeId: aws.String(scopeID),
	})
	require.NoError(t, err)
	require.NotNil(t, contentOut.NetworkInsightsAccessScopeContent)
	assert.Equal(t, scopeID, aws.ToString(contentOut.NetworkInsightsAccessScopeContent.NetworkInsightsAccessScopeId))

	scopeAnaOut, err := client.StartNetworkInsightsAccessScopeAnalysis(ctx, &ec2.StartNetworkInsightsAccessScopeAnalysisInput{
		NetworkInsightsAccessScopeId: aws.String(scopeID),
	})
	require.NoError(t, err)
	scopeAna := scopeAnaOut.NetworkInsightsAccessScopeAnalysis
	require.NotNil(t, scopeAna)
	scopeAnaID := aws.ToString(scopeAna.NetworkInsightsAccessScopeAnalysisId)
	assert.Contains(t, scopeAnaID, "nisa-")
	assert.Equal(t, types.AnalysisStatusSucceeded, scopeAna.Status)
	assert.Equal(t, types.FindingsFoundFalse, scopeAna.FindingsFound)
	defer func() {
		_, _ = client.DeleteNetworkInsightsAccessScopeAnalysis(ctx, &ec2.DeleteNetworkInsightsAccessScopeAnalysisInput{
			NetworkInsightsAccessScopeAnalysisId: aws.String(scopeAnaID),
		})
	}()

	descScopeAna, err := client.DescribeNetworkInsightsAccessScopeAnalyses(ctx, &ec2.DescribeNetworkInsightsAccessScopeAnalysesInput{
		NetworkInsightsAccessScopeAnalysisIds: []string{scopeAnaID},
	})
	require.NoError(t, err)
	require.Len(t, descScopeAna.NetworkInsightsAccessScopeAnalyses, 1)

	findingsOut, err := client.GetNetworkInsightsAccessScopeAnalysisFindings(ctx, &ec2.GetNetworkInsightsAccessScopeAnalysisFindingsInput{
		NetworkInsightsAccessScopeAnalysisId: aws.String(scopeAnaID),
	})
	require.NoError(t, err)
	assert.Equal(t, types.AnalysisStatusSucceeded, findingsOut.AnalysisStatus)
	assert.Empty(t, findingsOut.AnalysisFindings)
}

func TestEC2_RouteServerCore(t *testing.T) {
	t.Parallel()
	client := ec2Client()

	vpcOut, err := client.CreateVpc(ctx, &ec2.CreateVpcInput{CidrBlock: aws.String("10.70.0.0/16")})
	require.NoError(t, err)
	vpcID := aws.ToString(vpcOut.Vpc.VpcId)
	subnetOut, err := client.CreateSubnet(ctx, &ec2.CreateSubnetInput{
		VpcId: aws.String(vpcID), CidrBlock: aws.String("10.70.1.0/24"),
	})
	require.NoError(t, err)
	subnetID := aws.ToString(subnetOut.Subnet.SubnetId)

	rsOut, err := client.CreateRouteServer(ctx, &ec2.CreateRouteServerInput{
		AmazonSideAsn: aws.Int64(65001),
		TagSpecifications: []types.TagSpecification{{
			ResourceType: types.ResourceTypeRouteServer,
			Tags:         []types.Tag{{Key: aws.String("Name"), Value: aws.String("rs-sdk")}},
		}},
	})
	require.NoError(t, err)
	rs := rsOut.RouteServer
	require.NotNil(t, rs)
	rsID := aws.ToString(rs.RouteServerId)
	assert.Contains(t, rsID, "rs-")
	assert.Equal(t, int64(65001), aws.ToInt64(rs.AmazonSideAsn))
	assert.Equal(t, types.RouteServerStateAvailable, rs.State)
	defer func() {
		_, _ = client.DeleteRouteServer(ctx, &ec2.DeleteRouteServerInput{RouteServerId: aws.String(rsID)})
	}()

	descRS, err := client.DescribeRouteServers(ctx, &ec2.DescribeRouteServersInput{RouteServerIds: []string{rsID}})
	require.NoError(t, err)
	require.Len(t, descRS.RouteServers, 1)

	modRS, err := client.ModifyRouteServer(ctx, &ec2.ModifyRouteServerInput{
		RouteServerId: aws.String(rsID),
		PersistRoutes: types.RouteServerPersistRoutesActionEnable,
	})
	require.NoError(t, err)
	assert.Equal(t, types.RouteServerPersistRoutesStateEnabled, modRS.RouteServer.PersistRoutesState)

	assocOut, err := client.AssociateRouteServer(ctx, &ec2.AssociateRouteServerInput{
		RouteServerId: aws.String(rsID), VpcId: aws.String(vpcID),
	})
	require.NoError(t, err)
	require.NotNil(t, assocOut.RouteServerAssociation)
	assert.Equal(t, vpcID, aws.ToString(assocOut.RouteServerAssociation.VpcId))
	assert.Equal(t, types.RouteServerAssociationStateAssociated, assocOut.RouteServerAssociation.State)

	getAssoc, err := client.GetRouteServerAssociations(ctx, &ec2.GetRouteServerAssociationsInput{
		RouteServerId: aws.String(rsID),
	})
	require.NoError(t, err)
	require.Len(t, getAssoc.RouteServerAssociations, 1)
	assert.Equal(t, vpcID, aws.ToString(getAssoc.RouteServerAssociations[0].VpcId))

	epOut, err := client.CreateRouteServerEndpoint(ctx, &ec2.CreateRouteServerEndpointInput{
		RouteServerId: aws.String(rsID), SubnetId: aws.String(subnetID),
	})
	require.NoError(t, err)
	ep := epOut.RouteServerEndpoint
	require.NotNil(t, ep)
	epID := aws.ToString(ep.RouteServerEndpointId)
	assert.Contains(t, epID, "rse-")
	assert.Equal(t, subnetID, aws.ToString(ep.SubnetId))
	defer func() {
		_, _ = client.DeleteRouteServerEndpoint(ctx, &ec2.DeleteRouteServerEndpointInput{
			RouteServerEndpointId: aws.String(epID),
		})
	}()

	descEP, err := client.DescribeRouteServerEndpoints(ctx, &ec2.DescribeRouteServerEndpointsInput{
		RouteServerEndpointIds: []string{epID},
	})
	require.NoError(t, err)
	require.Len(t, descEP.RouteServerEndpoints, 1)

	peerOut, err := client.CreateRouteServerPeer(ctx, &ec2.CreateRouteServerPeerInput{
		RouteServerEndpointId: aws.String(epID),
		PeerAddress:           aws.String("10.70.1.20"),
		BgpOptions: &types.RouteServerBgpOptionsRequest{
			PeerAsn:               aws.Int64(65002),
			PeerLivenessDetection: types.RouteServerPeerLivenessModeBgpKeepalive,
		},
	})
	require.NoError(t, err)
	peer := peerOut.RouteServerPeer
	require.NotNil(t, peer)
	peerID := aws.ToString(peer.RouteServerPeerId)
	assert.Contains(t, peerID, "rsp-")
	assert.Equal(t, "10.70.1.20", aws.ToString(peer.PeerAddress))
	require.NotNil(t, peer.BgpOptions)
	assert.Equal(t, int64(65002), aws.ToInt64(peer.BgpOptions.PeerAsn))
	defer func() {
		_, _ = client.DeleteRouteServerPeer(ctx, &ec2.DeleteRouteServerPeerInput{
			RouteServerPeerId: aws.String(peerID),
		})
	}()

	descPeer, err := client.DescribeRouteServerPeers(ctx, &ec2.DescribeRouteServerPeersInput{
		RouteServerPeerIds: []string{peerID},
	})
	require.NoError(t, err)
	require.Len(t, descPeer.RouteServerPeers, 1)

	rtOut, err := client.CreateRouteTable(ctx, &ec2.CreateRouteTableInput{VpcId: aws.String(vpcID)})
	require.NoError(t, err)
	rtID := aws.ToString(rtOut.RouteTable.RouteTableId)

	enProp, err := client.EnableRouteServerPropagation(ctx, &ec2.EnableRouteServerPropagationInput{
		RouteServerId: aws.String(rsID), RouteTableId: aws.String(rtID),
	})
	require.NoError(t, err)
	require.NotNil(t, enProp.RouteServerPropagation)
	assert.Equal(t, rtID, aws.ToString(enProp.RouteServerPropagation.RouteTableId))

	getProp, err := client.GetRouteServerPropagations(ctx, &ec2.GetRouteServerPropagationsInput{
		RouteServerId: aws.String(rsID),
	})
	require.NoError(t, err)
	require.Len(t, getProp.RouteServerPropagations, 1)
	assert.Equal(t, rtID, aws.ToString(getProp.RouteServerPropagations[0].RouteTableId))

	dbOut, err := client.GetRouteServerRoutingDatabase(ctx, &ec2.GetRouteServerRoutingDatabaseInput{
		RouteServerId: aws.String(rsID),
	})
	require.NoError(t, err)
	assert.True(t, aws.ToBool(dbOut.AreRoutesPersisted))
	assert.Empty(t, dbOut.Routes)

	_, err = client.DisableRouteServerPropagation(ctx, &ec2.DisableRouteServerPropagationInput{
		RouteServerId: aws.String(rsID), RouteTableId: aws.String(rtID),
	})
	require.NoError(t, err)

	_, err = client.DisassociateRouteServer(ctx, &ec2.DisassociateRouteServerInput{
		RouteServerId: aws.String(rsID), VpcId: aws.String(vpcID),
	})
	require.NoError(t, err)
}

func TestEC2_LocalGatewayRouteCRUD(t *testing.T) {
	t.Parallel()
	client := ec2Client()

	rtID := "lgw-rtb-0123456789abcdef0"
	routeOut, err := client.CreateLocalGatewayRoute(ctx, &ec2.CreateLocalGatewayRouteInput{
		LocalGatewayRouteTableId:            aws.String(rtID),
		DestinationCidrBlock:                aws.String("192.168.10.0/24"),
		LocalGatewayVirtualInterfaceGroupId: aws.String("lgw-vif-grp-0123456789abcdef0"),
	})
	require.NoError(t, err)
	route := routeOut.Route
	require.NotNil(t, route)
	assert.Equal(t, "192.168.10.0/24", aws.ToString(route.DestinationCidrBlock))
	assert.Equal(t, types.LocalGatewayRouteTypeStatic, route.Type)
	assert.Equal(t, types.LocalGatewayRouteStateActive, route.State)
	assert.Equal(t, rtID, aws.ToString(route.LocalGatewayRouteTableId))

	searchOut, err := client.SearchLocalGatewayRoutes(ctx, &ec2.SearchLocalGatewayRoutesInput{
		LocalGatewayRouteTableId: aws.String(rtID),
		Filters: []types.Filter{{
			Name:   aws.String("type"),
			Values: []string{"static"},
		}},
	})
	require.NoError(t, err)
	require.NotEmpty(t, searchOut.Routes)
	var found bool
	for _, rt := range searchOut.Routes {
		if aws.ToString(rt.DestinationCidrBlock) == "192.168.10.0/24" {
			found = true
		}
	}
	assert.True(t, found, "created route should appear in search results")

	modOut, err := client.ModifyLocalGatewayRoute(ctx, &ec2.ModifyLocalGatewayRouteInput{
		LocalGatewayRouteTableId: aws.String(rtID),
		DestinationCidrBlock:     aws.String("192.168.10.0/24"),
		NetworkInterfaceId:       aws.String("eni-0123456789abcdef0"),
	})
	require.NoError(t, err)
	assert.Equal(t, "eni-0123456789abcdef0", aws.ToString(modOut.Route.NetworkInterfaceId))

	delOut, err := client.DeleteLocalGatewayRoute(ctx, &ec2.DeleteLocalGatewayRouteInput{
		LocalGatewayRouteTableId: aws.String(rtID),
		DestinationCidrBlock:     aws.String("192.168.10.0/24"),
	})
	require.NoError(t, err)
	assert.Equal(t, types.LocalGatewayRouteStateDeleted, delOut.Route.State)
}
