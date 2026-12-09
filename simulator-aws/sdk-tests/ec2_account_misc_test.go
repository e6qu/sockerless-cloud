package aws_sdk_test

import (
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/aws/smithy-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestEC2_IdFormatPerPrincipalSDK expects each principal to keep its own ID
// format: ModifyIdFormat sets the caller's, ModifyIdentityIdFormat a named
// principal's or, for "all", every principal's.
func TestEC2_IdFormatPerPrincipalSDK(t *testing.T) {
	t.Parallel()
	c := ec2Client()
	iamc := iamClient()

	user, err := iamc.CreateUser(ctx, &iam.CreateUserInput{UserName: aws.String("idformat-user")})
	require.NoError(t, err)
	userArn := aws.ToString(user.User.Arn)
	_, err = iamc.PutUserPolicy(ctx, &iam.PutUserPolicyInput{
		UserName:       aws.String("idformat-user"),
		PolicyName:     aws.String("ec2"),
		PolicyDocument: aws.String(`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"ec2:*","Resource":"*"}]}`),
	})
	require.NoError(t, err)
	key, err := iamc.CreateAccessKey(ctx, &iam.CreateAccessKeyInput{UserName: aws.String("idformat-user")})
	require.NoError(t, err)
	cfg := sdkConfig()
	cfg.Credentials = credentials.NewStaticCredentialsProvider(
		aws.ToString(key.AccessKey.AccessKeyId), aws.ToString(key.AccessKey.SecretAccessKey), "")
	asUser := ec2.NewFromConfig(cfg, func(o *ec2.Options) { o.BaseEndpoint = aws.String(baseURL) })

	desc, err := c.DescribeIdFormat(ctx, &ec2.DescribeIdFormatInput{Resource: aws.String("vpc")})
	require.NoError(t, err)
	require.Len(t, desc.Statuses, 1)
	assert.Equal(t, "vpc", aws.ToString(desc.Statuses[0].Resource))
	assert.True(t, aws.ToBool(desc.Statuses[0].UseLongIds), "long IDs default on")

	_, err = asUser.ModifyIdFormat(ctx, &ec2.ModifyIdFormatInput{Resource: aws.String("flow-log"), UseLongIds: aws.Bool(false)})
	require.NoError(t, err)
	mine, err := asUser.DescribeIdFormat(ctx, &ec2.DescribeIdFormatInput{Resource: aws.String("flow-log")})
	require.NoError(t, err)
	assert.False(t, aws.ToBool(mine.Statuses[0].UseLongIds), "the caller reads its own choice")
	rootView, err := c.DescribeIdFormat(ctx, &ec2.DescribeIdFormatInput{Resource: aws.String("flow-log")})
	require.NoError(t, err)
	assert.True(t, aws.ToBool(rootView.Statuses[0].UseLongIds), "another principal keeps its own")
	named, err := c.DescribeIdentityIdFormat(ctx, &ec2.DescribeIdentityIdFormatInput{
		PrincipalArn: aws.String(userArn), Resource: aws.String("flow-log")})
	require.NoError(t, err)
	assert.False(t, aws.ToBool(named.Statuses[0].UseLongIds))

	account := strings.Split(userArn, ":")[4]
	role := "arn:aws:iam::" + account + ":role/idformat-role"
	_, err = c.ModifyIdentityIdFormat(ctx, &ec2.ModifyIdentityIdFormatInput{
		PrincipalArn: aws.String(role), Resource: aws.String("export-task"), UseLongIds: aws.Bool(false)})
	require.NoError(t, err)
	idn, err := c.DescribeIdentityIdFormat(ctx, &ec2.DescribeIdentityIdFormatInput{
		PrincipalArn: aws.String(role), Resource: aws.String("export-task")})
	require.NoError(t, err)
	require.Len(t, idn.Statuses, 1)
	assert.False(t, aws.ToBool(idn.Statuses[0].UseLongIds))

	agg, err := c.DescribeAggregateIdFormat(ctx, &ec2.DescribeAggregateIdFormatInput{})
	require.NoError(t, err)
	assert.False(t, aws.ToBool(agg.UseLongIdsAggregated), "a principal on short IDs breaks the aggregate")
	aggByRes := map[string]bool{}
	for _, s := range agg.Statuses {
		aggByRes[aws.ToString(s.Resource)] = aws.ToBool(s.UseLongIds)
	}
	assert.False(t, aggByRes["export-task"])
	assert.True(t, aggByRes["vpc"])

	var principals []string
	pages := ec2.NewDescribePrincipalIdFormatPaginator(c, &ec2.DescribePrincipalIdFormatInput{
		Resources: []string{"export-task"}, MaxResults: aws.Int32(1)})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		require.NoError(t, err)
		require.LessOrEqual(t, len(page.Principals), 1)
		for _, p := range page.Principals {
			principals = append(principals, aws.ToString(p.Arn))
			if aws.ToString(p.Arn) == role {
				assert.False(t, aws.ToBool(p.Statuses[0].UseLongIds))
			}
		}
	}
	assert.Contains(t, principals, "arn:aws:iam::"+account+":root")
	assert.Contains(t, principals, role)
	assert.Contains(t, principals, userArn)

	for _, res := range []string{"flow-log", "export-task"} {
		_, err = c.ModifyIdentityIdFormat(ctx, &ec2.ModifyIdentityIdFormatInput{
			PrincipalArn: aws.String("all"), Resource: aws.String(res), UseLongIds: aws.Bool(true)})
		require.NoError(t, err)
	}
	idn, err = c.DescribeIdentityIdFormat(ctx, &ec2.DescribeIdentityIdFormatInput{
		PrincipalArn: aws.String(role), Resource: aws.String("export-task")})
	require.NoError(t, err)
	assert.True(t, aws.ToBool(idn.Statuses[0].UseLongIds), "all reaches every principal")
	mine, err = asUser.DescribeIdFormat(ctx, &ec2.DescribeIdFormatInput{Resource: aws.String("flow-log")})
	require.NoError(t, err)
	assert.True(t, aws.ToBool(mine.Statuses[0].UseLongIds))
}

// TestEC2_AddressAttributeRoundTripSDK covers the PTR record on an Elastic IP
// address.
func TestEC2_AddressAttributeRoundTripSDK(t *testing.T) {
	t.Parallel()
	c := ec2Client()

	eip, err := c.AllocateAddress(ctx, &ec2.AllocateAddressInput{Domain: types.DomainTypeVpc})
	require.NoError(t, err)
	allocID := aws.ToString(eip.AllocationId)
	defer func() { _, _ = c.ReleaseAddress(ctx, &ec2.ReleaseAddressInput{AllocationId: eip.AllocationId}) }()

	mod, err := c.ModifyAddressAttribute(ctx, &ec2.ModifyAddressAttributeInput{
		AllocationId: aws.String(allocID),
		DomainName:   aws.String("example.com"),
	})
	require.NoError(t, err)
	require.NotNil(t, mod.Address)
	assert.Equal(t, allocID, aws.ToString(mod.Address.AllocationId))
	require.NotNil(t, mod.Address.PtrRecordUpdate)
	assert.Equal(t, "example.com.", aws.ToString(mod.Address.PtrRecordUpdate.Value), "the record lands as a pending update")
	assert.Equal(t, "PENDING", aws.ToString(mod.Address.PtrRecordUpdate.Status))
	attrs, err := c.DescribeAddressesAttribute(ctx, &ec2.DescribeAddressesAttributeInput{
		AllocationIds: []string{allocID}, Attribute: types.AddressAttributeNameDomainName})
	require.NoError(t, err)
	require.Len(t, attrs.Addresses, 1)
	assert.Equal(t, aws.ToString(eip.PublicIp), aws.ToString(attrs.Addresses[0].PublicIp))
	assert.Equal(t, "example.com.", aws.ToString(attrs.Addresses[0].PtrRecord))
	_, err = c.DescribeAddressesAttribute(ctx, &ec2.DescribeAddressesAttributeInput{
		AllocationIds: []string{"eipalloc-0123456789abcdef0"}, Attribute: types.AddressAttributeNameDomainName})
	assert.Equal(t, "InvalidAllocationID.NotFound", awsErrCode(err))
	_, err = c.ReleaseAddress(ctx, &ec2.ReleaseAddressInput{AllocationId: eip.AllocationId})
	assert.Equal(t, "InvalidAddress.Locked", awsErrCode(err), "a reverse DNS record locks the address")

	rst, err := c.ResetAddressAttribute(ctx, &ec2.ResetAddressAttributeInput{
		AllocationId: aws.String(allocID),
		Attribute:    types.AddressAttributeNameDomainName,
	})
	require.NoError(t, err)
	require.NotNil(t, rst.Address)
	assert.Equal(t, allocID, aws.ToString(rst.Address.AllocationId))
	assert.Equal(t, "example.com.", aws.ToString(rst.Address.PtrRecord))
	cleared, err := c.DescribeAddressesAttribute(ctx, &ec2.DescribeAddressesAttributeInput{
		AllocationIds: []string{allocID}, Attribute: types.AddressAttributeNameDomainName})
	require.NoError(t, err)
	assert.Empty(t, cleared.Addresses, "an address without a reverse DNS record of its own carries no domain-name attribute")
}

// TestEC2_MovingAddressesRoundTripSDK covers the EC2-Classic and VPC domain
// transitions of an Elastic IP address.
func TestEC2_MovingAddressesRoundTripSDK(t *testing.T) {
	t.Parallel()
	c := ec2Client()

	eip, err := c.AllocateAddress(ctx, &ec2.AllocateAddressInput{Domain: types.DomainTypeVpc})
	require.NoError(t, err)
	publicIP := aws.ToString(eip.PublicIp)
	defer func() { _, _ = c.ReleaseAddress(ctx, &ec2.ReleaseAddressInput{AllocationId: eip.AllocationId}) }()

	rc, err := c.RestoreAddressToClassic(ctx, &ec2.RestoreAddressToClassicInput{PublicIp: aws.String(publicIP)})
	require.NoError(t, err)
	assert.Equal(t, publicIP, aws.ToString(rc.PublicIp))
	assert.Equal(t, types.StatusInClassic, rc.Status)

	mv, err := c.DescribeMovingAddresses(ctx, &ec2.DescribeMovingAddressesInput{PublicIps: []string{publicIP}})
	require.NoError(t, err)
	require.Len(t, mv.MovingAddressStatuses, 1)
	assert.Equal(t, publicIP, aws.ToString(mv.MovingAddressStatuses[0].PublicIp))

	back, err := c.MoveAddressToVpc(ctx, &ec2.MoveAddressToVpcInput{PublicIp: aws.String(publicIP)})
	require.NoError(t, err)
	assert.Equal(t, aws.ToString(eip.AllocationId), aws.ToString(back.AllocationId))
	assert.Equal(t, types.StatusInVpc, back.Status)
}

func TestEC2_ClassicLinkRoundTripSDK(t *testing.T) {
	t.Parallel()
	c := ec2Client()

	vpc, err := c.CreateVpc(ctx, &ec2.CreateVpcInput{CidrBlock: aws.String("10.71.0.0/16")})
	require.NoError(t, err)
	defer func() { _, _ = c.DeleteVpc(ctx, &ec2.DeleteVpcInput{VpcId: vpc.Vpc.VpcId}) }()

	run, err := c.RunInstances(ctx, &ec2.RunInstancesInput{
		ImageId:      aws.String(ec2AmazonLinuxAMI(t)),
		InstanceType: types.InstanceTypeT3Micro,
		MinCount:     aws.Int32(1),
		MaxCount:     aws.Int32(1),
	})
	require.NoError(t, err)
	require.NotEmpty(t, run.Instances)
	instID := aws.ToString(run.Instances[0].InstanceId)
	defer func() {
		_, _ = c.TerminateInstances(ctx, &ec2.TerminateInstancesInput{InstanceIds: []string{instID}})
	}()

	att, err := c.AttachClassicLinkVpc(ctx, &ec2.AttachClassicLinkVpcInput{
		InstanceId: aws.String(instID),
		VpcId:      vpc.Vpc.VpcId,
		Groups:     []string{"sg-12345678"},
	})
	require.NoError(t, err)
	assert.True(t, aws.ToBool(att.Return))

	det, err := c.DetachClassicLinkVpc(ctx, &ec2.DetachClassicLinkVpcInput{
		InstanceId: aws.String(instID),
		VpcId:      vpc.Vpc.VpcId,
	})
	require.NoError(t, err)
	assert.True(t, aws.ToBool(det.Return))
}

func TestEC2_EnclaveCertificateRoundTripSDK(t *testing.T) {
	t.Parallel()
	c := ec2Client()
	const certArn = "arn:aws:acm:us-east-1:000000000000:certificate/abcd1234-ef56-7890-abcd-ef1234567890"
	const roleArn = "arn:aws:iam::000000000000:role/enclave-role"

	assoc, err := c.AssociateEnclaveCertificateIamRole(ctx, &ec2.AssociateEnclaveCertificateIamRoleInput{
		CertificateArn: aws.String(certArn),
		RoleArn:        aws.String(roleArn),
	})
	require.NoError(t, err)
	assert.NotEmpty(t, aws.ToString(assoc.CertificateS3BucketName))
	assert.Equal(t, roleArn+"/"+certArn, aws.ToString(assoc.CertificateS3ObjectKey))
	assert.NotEmpty(t, aws.ToString(assoc.EncryptionKmsKeyId))

	get, err := c.GetAssociatedEnclaveCertificateIamRoles(ctx, &ec2.GetAssociatedEnclaveCertificateIamRolesInput{
		CertificateArn: aws.String(certArn),
	})
	require.NoError(t, err)
	require.Len(t, get.AssociatedRoles, 1)
	assert.Equal(t, roleArn, aws.ToString(get.AssociatedRoles[0].AssociatedRoleArn))

	_, err = c.DisassociateEnclaveCertificateIamRole(ctx, &ec2.DisassociateEnclaveCertificateIamRoleInput{
		CertificateArn: aws.String(certArn),
		RoleArn:        aws.String(roleArn),
	})
	require.NoError(t, err)

	get2, err := c.GetAssociatedEnclaveCertificateIamRoles(ctx, &ec2.GetAssociatedEnclaveCertificateIamRolesInput{
		CertificateArn: aws.String(certArn),
	})
	require.NoError(t, err)
	assert.Empty(t, get2.AssociatedRoles)
}

func TestEC2_ClientVpnExportRoundTripSDK(t *testing.T) {
	t.Parallel()
	c := ec2Client()

	ep, err := c.CreateClientVpnEndpoint(ctx, &ec2.CreateClientVpnEndpointInput{
		ClientCidrBlock:      aws.String("10.200.0.0/22"),
		ServerCertificateArn: aws.String("arn:aws:acm:us-east-1:000000000000:certificate/server"),
		AuthenticationOptions: []types.ClientVpnAuthenticationRequest{{
			Type: types.ClientVpnAuthenticationTypeCertificateAuthentication,
			MutualAuthentication: &types.CertificateAuthenticationRequest{
				ClientRootCertificateChainArn: aws.String("arn:aws:acm:us-east-1:000000000000:certificate/client"),
			},
		}},
		ConnectionLogOptions: &types.ConnectionLogOptions{Enabled: aws.Bool(false)},
	})
	require.NoError(t, err)
	epID := aws.ToString(ep.ClientVpnEndpointId)
	defer func() {
		_, _ = c.DeleteClientVpnEndpoint(ctx, &ec2.DeleteClientVpnEndpointInput{ClientVpnEndpointId: aws.String(epID)})
	}()

	cfg, err := c.ExportClientVpnClientConfiguration(ctx, &ec2.ExportClientVpnClientConfigurationInput{
		ClientVpnEndpointId: aws.String(epID),
	})
	require.NoError(t, err)
	assert.Contains(t, aws.ToString(cfg.ClientConfiguration), "client")

	const crlPem = "-----BEGIN X509 CRL-----\nMIIBxzCCAS0CAQEw...\n-----END X509 CRL-----\n"
	_, err = c.ImportClientVpnClientCertificateRevocationList(ctx, &ec2.ImportClientVpnClientCertificateRevocationListInput{
		ClientVpnEndpointId:       aws.String(epID),
		CertificateRevocationList: aws.String(crlPem),
	})
	require.NoError(t, err)

	exp, err := c.ExportClientVpnClientCertificateRevocationList(ctx, &ec2.ExportClientVpnClientCertificateRevocationListInput{
		ClientVpnEndpointId: aws.String(epID),
	})
	require.NoError(t, err)
	assert.Equal(t, crlPem, aws.ToString(exp.CertificateRevocationList))
	require.NotNil(t, exp.Status)
	assert.Equal(t, types.ClientCertificateRevocationListStatusCodeActive, exp.Status.Code)
}

func TestEC2_TgwConnectPeerRoundTripSDK(t *testing.T) {
	t.Parallel()
	c := ec2Client()

	tgw, err := c.CreateTransitGateway(ctx, &ec2.CreateTransitGatewayInput{})
	require.NoError(t, err)
	tgwID := aws.ToString(tgw.TransitGateway.TransitGatewayId)
	defer func() {
		_, _ = c.DeleteTransitGateway(ctx, &ec2.DeleteTransitGatewayInput{TransitGatewayId: aws.String(tgwID)})
	}()

	vpc, err := c.CreateVpc(ctx, &ec2.CreateVpcInput{CidrBlock: aws.String("10.81.0.0/16")})
	require.NoError(t, err)
	defer func() { _, _ = c.DeleteVpc(ctx, &ec2.DeleteVpcInput{VpcId: vpc.Vpc.VpcId}) }()
	subnet, err := c.CreateSubnet(ctx, &ec2.CreateSubnetInput{
		VpcId: vpc.Vpc.VpcId, CidrBlock: aws.String("10.81.1.0/24"),
	})
	require.NoError(t, err)
	att, err := c.CreateTransitGatewayVpcAttachment(ctx, &ec2.CreateTransitGatewayVpcAttachmentInput{
		TransitGatewayId: aws.String(tgwID),
		VpcId:            vpc.Vpc.VpcId,
		SubnetIds:        []string{aws.ToString(subnet.Subnet.SubnetId)},
	})
	require.NoError(t, err)
	attID := aws.ToString(att.TransitGatewayVpcAttachment.TransitGatewayAttachmentId)

	conn, err := c.CreateTransitGatewayConnect(ctx, &ec2.CreateTransitGatewayConnectInput{
		TransportTransitGatewayAttachmentId: aws.String(attID),
		Options:                             &types.CreateTransitGatewayConnectRequestOptions{Protocol: types.ProtocolValueGre},
	})
	require.NoError(t, err)
	connAttID := aws.ToString(conn.TransitGatewayConnect.TransitGatewayAttachmentId)

	peer, err := c.CreateTransitGatewayConnectPeer(ctx, &ec2.CreateTransitGatewayConnectPeerInput{
		TransitGatewayAttachmentId: aws.String(connAttID),
		PeerAddress:                aws.String("10.81.2.10"),
		InsideCidrBlocks:           []string{"169.254.6.0/29"},
		BgpOptions:                 &types.TransitGatewayConnectRequestBgpOptions{PeerAsn: aws.Int64(64513)},
	})
	require.NoError(t, err)
	require.NotNil(t, peer.TransitGatewayConnectPeer)
	peerID := aws.ToString(peer.TransitGatewayConnectPeer.TransitGatewayConnectPeerId)
	assert.Equal(t, connAttID, aws.ToString(peer.TransitGatewayConnectPeer.TransitGatewayAttachmentId))
	require.NotNil(t, peer.TransitGatewayConnectPeer.ConnectPeerConfiguration)
	assert.Equal(t, "10.81.2.10", aws.ToString(peer.TransitGatewayConnectPeer.ConnectPeerConfiguration.PeerAddress))

	desc, err := c.DescribeTransitGatewayConnectPeers(ctx, &ec2.DescribeTransitGatewayConnectPeersInput{
		TransitGatewayConnectPeerIds: []string{peerID},
	})
	require.NoError(t, err)
	require.Len(t, desc.TransitGatewayConnectPeers, 1)
	assert.Equal(t, peerID, aws.ToString(desc.TransitGatewayConnectPeers[0].TransitGatewayConnectPeerId))

	del, err := c.DeleteTransitGatewayConnectPeer(ctx, &ec2.DeleteTransitGatewayConnectPeerInput{
		TransitGatewayConnectPeerId: aws.String(peerID),
	})
	require.NoError(t, err)
	assert.Equal(t, peerID, aws.ToString(del.TransitGatewayConnectPeer.TransitGatewayConnectPeerId))
}

func TestEC2_TgwClientVpnAttachmentSDK(t *testing.T) {
	t.Parallel()
	c := ec2Client()
	const attID = "tgw-attach-0123456789abcdef0"

	acc, err := c.AcceptTransitGatewayClientVpnAttachment(ctx, &ec2.AcceptTransitGatewayClientVpnAttachmentInput{
		TransitGatewayAttachmentId: aws.String(attID),
	})
	require.NoError(t, err)
	require.NotNil(t, acc.TransitGatewayClientVpnAttachment)
	assert.Equal(t, attID, aws.ToString(acc.TransitGatewayClientVpnAttachment.TransitGatewayAttachmentId))

	rej, err := c.RejectTransitGatewayClientVpnAttachment(ctx, &ec2.RejectTransitGatewayClientVpnAttachmentInput{
		TransitGatewayAttachmentId: aws.String(attID),
	})
	require.NoError(t, err)
	require.NotNil(t, rej.TransitGatewayClientVpnAttachment)

	del, err := c.DeleteTransitGatewayClientVpnAttachment(ctx, &ec2.DeleteTransitGatewayClientVpnAttachmentInput{
		TransitGatewayAttachmentId: aws.String(attID),
	})
	require.NoError(t, err)
	require.NotNil(t, del.TransitGatewayClientVpnAttachment)

	pol, err := c.DescribeTransitGatewayMeteringPolicies(ctx, &ec2.DescribeTransitGatewayMeteringPoliciesInput{})
	require.NoError(t, err)
	assert.Empty(t, pol.TransitGatewayMeteringPolicies)
}

func TestEC2_VpcPeeringOptionsRoundTripSDK(t *testing.T) {
	t.Parallel()
	c := ec2Client()

	a, err := c.CreateVpc(ctx, &ec2.CreateVpcInput{CidrBlock: aws.String("10.91.0.0/16")})
	require.NoError(t, err)
	defer func() { _, _ = c.DeleteVpc(ctx, &ec2.DeleteVpcInput{VpcId: a.Vpc.VpcId}) }()
	b, err := c.CreateVpc(ctx, &ec2.CreateVpcInput{CidrBlock: aws.String("10.92.0.0/16")})
	require.NoError(t, err)
	defer func() { _, _ = c.DeleteVpc(ctx, &ec2.DeleteVpcInput{VpcId: b.Vpc.VpcId}) }()

	pcx, err := c.CreateVpcPeeringConnection(ctx, &ec2.CreateVpcPeeringConnectionInput{
		VpcId:     a.Vpc.VpcId,
		PeerVpcId: b.Vpc.VpcId,
	})
	require.NoError(t, err)
	pcxID := aws.ToString(pcx.VpcPeeringConnection.VpcPeeringConnectionId)

	opts, err := c.ModifyVpcPeeringConnectionOptions(ctx, &ec2.ModifyVpcPeeringConnectionOptionsInput{
		VpcPeeringConnectionId: aws.String(pcxID),
		RequesterPeeringConnectionOptions: &types.PeeringConnectionOptionsRequest{
			AllowDnsResolutionFromRemoteVpc: aws.Bool(true),
		},
	})
	require.NoError(t, err)
	require.NotNil(t, opts.RequesterPeeringConnectionOptions)
	assert.True(t, aws.ToBool(opts.RequesterPeeringConnectionOptions.AllowDnsResolutionFromRemoteVpc))

	// Reject a separate peering: rejecting the one above would leave it
	// undeletable for the cleanup.
	d, err := c.CreateVpc(ctx, &ec2.CreateVpcInput{CidrBlock: aws.String("10.93.0.0/16")})
	require.NoError(t, err)
	defer func() { _, _ = c.DeleteVpc(ctx, &ec2.DeleteVpcInput{VpcId: d.Vpc.VpcId}) }()
	pcx2, err := c.CreateVpcPeeringConnection(ctx, &ec2.CreateVpcPeeringConnectionInput{
		VpcId:     a.Vpc.VpcId,
		PeerVpcId: d.Vpc.VpcId,
	})
	require.NoError(t, err)
	rej, err := c.RejectVpcPeeringConnection(ctx, &ec2.RejectVpcPeeringConnectionInput{
		VpcPeeringConnectionId: pcx2.VpcPeeringConnection.VpcPeeringConnectionId,
	})
	require.NoError(t, err)
	assert.True(t, aws.ToBool(rej.Return))

	_, _ = c.DeleteVpcPeeringConnection(ctx, &ec2.DeleteVpcPeeringConnectionInput{VpcPeeringConnectionId: aws.String(pcxID)})
}

// TestEC2_NetworkAclAssociationRoundTripSDK swaps a subnet's network ACL
// association to a new ACL.
func TestEC2_NetworkAclAssociationRoundTripSDK(t *testing.T) {
	t.Parallel()
	c := ec2Client()

	vpc, err := c.CreateVpc(ctx, &ec2.CreateVpcInput{CidrBlock: aws.String("10.94.0.0/16")})
	require.NoError(t, err)
	defer func() { _, _ = c.DeleteVpc(ctx, &ec2.DeleteVpcInput{VpcId: vpc.Vpc.VpcId}) }()
	subnet, err := c.CreateSubnet(ctx, &ec2.CreateSubnetInput{
		VpcId: vpc.Vpc.VpcId, CidrBlock: aws.String("10.94.1.0/24"),
	})
	require.NoError(t, err)
	subnetID := aws.ToString(subnet.Subnet.SubnetId)

	acl1, err := c.CreateNetworkAcl(ctx, &ec2.CreateNetworkAclInput{VpcId: vpc.Vpc.VpcId})
	require.NoError(t, err)
	acl1ID := aws.ToString(acl1.NetworkAcl.NetworkAclId)
	defer func() { _, _ = c.DeleteNetworkAcl(ctx, &ec2.DeleteNetworkAclInput{NetworkAclId: aws.String(acl1ID)}) }()
	acl2, err := c.CreateNetworkAcl(ctx, &ec2.CreateNetworkAclInput{VpcId: vpc.Vpc.VpcId})
	require.NoError(t, err)
	acl2ID := aws.ToString(acl2.NetworkAcl.NetworkAclId)
	defer func() { _, _ = c.DeleteNetworkAcl(ctx, &ec2.DeleteNetworkAclInput{NetworkAclId: aws.String(acl2ID)}) }()

	// A new subnet starts on the VPC's default network ACL.
	byDefault, err := c.DescribeNetworkAcls(ctx, &ec2.DescribeNetworkAclsInput{Filters: []types.Filter{
		{Name: aws.String("association.subnet-id"), Values: []string{subnetID}},
	}})
	require.NoError(t, err)
	require.Len(t, byDefault.NetworkAcls, 1)
	defaultACL := byDefault.NetworkAcls[0]
	assert.True(t, aws.ToBool(defaultACL.IsDefault))
	assert.Equal(t, aws.ToString(vpc.Vpc.VpcId), aws.ToString(defaultACL.VpcId))
	allows := map[bool]bool{}
	for _, e := range defaultACL.Entries {
		if aws.ToInt32(e.RuleNumber) == 100 && e.RuleAction == types.RuleActionAllow && aws.ToString(e.CidrBlock) == "0.0.0.0/0" {
			allows[aws.ToBool(e.Egress)] = true
		}
	}
	assert.Equal(t, map[bool]bool{false: true, true: true}, allows, "the default ACL allows all traffic in and out")
	var defaultAssocID string
	for _, a := range defaultACL.Associations {
		if aws.ToString(a.SubnetId) == subnetID {
			defaultAssocID = aws.ToString(a.NetworkAclAssociationId)
		}
	}
	require.NotEmpty(t, defaultAssocID)

	_, err = c.ReplaceNetworkAclAssociation(ctx, &ec2.ReplaceNetworkAclAssociationInput{
		AssociationId: aws.String("aclassoc-0123456789abcdef0"),
		NetworkAclId:  aws.String(acl1ID),
	})
	var apiErr smithy.APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, "InvalidAssociationID.NotFound", apiErr.ErrorCode())

	seedAssoc, err := c.ReplaceNetworkAclAssociation(ctx, &ec2.ReplaceNetworkAclAssociationInput{
		AssociationId: aws.String(defaultAssocID),
		NetworkAclId:  aws.String(acl1ID),
	})
	require.NoError(t, err)
	assocID := aws.ToString(seedAssoc.NewAssociationId)
	require.NotEmpty(t, assocID)

	repl, err := c.ReplaceNetworkAclAssociation(ctx, &ec2.ReplaceNetworkAclAssociationInput{
		AssociationId: aws.String(assocID),
		NetworkAclId:  aws.String(acl2ID),
	})
	require.NoError(t, err)
	assert.NotEmpty(t, aws.ToString(repl.NewAssociationId))
	assert.NotEqual(t, assocID, aws.ToString(repl.NewAssociationId))

	desc, err := c.DescribeNetworkAcls(ctx, &ec2.DescribeNetworkAclsInput{NetworkAclIds: []string{acl2ID}})
	require.NoError(t, err)
	require.Len(t, desc.NetworkAcls, 1)
	var found bool
	for _, a := range desc.NetworkAcls[0].Associations {
		if aws.ToString(a.NetworkAclAssociationId) == aws.ToString(repl.NewAssociationId) {
			found = true
		}
	}
	assert.True(t, found, "new association must live on the target ACL")

	_, err = c.DeleteNetworkAcl(ctx, &ec2.DeleteNetworkAclInput{NetworkAclId: aws.String(acl2ID)})
	require.ErrorAs(t, err, &apiErr, "an ACL associated with a subnet cannot be deleted")
	assert.Equal(t, "DependencyViolation", apiErr.ErrorCode())
	_, err = c.DeleteNetworkAcl(ctx, &ec2.DeleteNetworkAclInput{NetworkAclId: defaultACL.NetworkAclId})
	require.ErrorAs(t, err, &apiErr, "the default ACL cannot be deleted")

	_, err = c.DeleteSubnet(ctx, &ec2.DeleteSubnetInput{SubnetId: aws.String(subnetID)})
	require.NoError(t, err)
	_, err = c.DeleteNetworkAcl(ctx, &ec2.DeleteNetworkAclInput{NetworkAclId: aws.String(acl2ID)})
	require.NoError(t, err, "deleting the subnet ends its association")
}

func TestEC2_VpnTunnelReplacementSDK(t *testing.T) {
	t.Parallel()
	c := ec2Client()

	cgw, err := c.CreateCustomerGateway(ctx, &ec2.CreateCustomerGatewayInput{
		BgpAsn:    aws.Int32(65010),
		IpAddress: aws.String("198.51.100.99"),
		Type:      types.GatewayTypeIpsec1,
	})
	require.NoError(t, err)
	cgwID := aws.ToString(cgw.CustomerGateway.CustomerGatewayId)
	defer func() {
		_, _ = c.DeleteCustomerGateway(ctx, &ec2.DeleteCustomerGatewayInput{CustomerGatewayId: aws.String(cgwID)})
	}()

	vgw, err := c.CreateVpnGateway(ctx, &ec2.CreateVpnGatewayInput{Type: types.GatewayTypeIpsec1})
	require.NoError(t, err)
	vgwID := aws.ToString(vgw.VpnGateway.VpnGatewayId)
	defer func() { _, _ = c.DeleteVpnGateway(ctx, &ec2.DeleteVpnGatewayInput{VpnGatewayId: aws.String(vgwID)}) }()

	conn, err := c.CreateVpnConnection(ctx, &ec2.CreateVpnConnectionInput{
		CustomerGatewayId: aws.String(cgwID),
		VpnGatewayId:      aws.String(vgwID),
		Type:              aws.String("ipsec.1"),
	})
	require.NoError(t, err)
	connID := aws.ToString(conn.VpnConnection.VpnConnectionId)
	require.NotEmpty(t, conn.VpnConnection.VgwTelemetry)
	outsideIP := aws.ToString(conn.VpnConnection.VgwTelemetry[0].OutsideIpAddress)
	defer func() {
		_, _ = c.DeleteVpnConnection(ctx, &ec2.DeleteVpnConnectionInput{VpnConnectionId: aws.String(connID)})
	}()

	status, err := c.GetVpnTunnelReplacementStatus(ctx, &ec2.GetVpnTunnelReplacementStatusInput{
		VpnConnectionId:           aws.String(connID),
		VpnTunnelOutsideIpAddress: aws.String(outsideIP),
	})
	require.NoError(t, err)
	assert.Equal(t, connID, aws.ToString(status.VpnConnectionId))
	assert.Equal(t, outsideIP, aws.ToString(status.VpnTunnelOutsideIpAddress))

	cert, err := c.ModifyVpnTunnelCertificate(ctx, &ec2.ModifyVpnTunnelCertificateInput{
		VpnConnectionId:           aws.String(connID),
		VpnTunnelOutsideIpAddress: aws.String(outsideIP),
	})
	require.NoError(t, err)
	require.NotNil(t, cert.VpnConnection)
	assert.Equal(t, connID, aws.ToString(cert.VpnConnection.VpnConnectionId))
	for _, tel := range cert.VpnConnection.VgwTelemetry {
		if aws.ToString(tel.OutsideIpAddress) == outsideIP {
			assert.Equal(t, conn.VpnConnection.VgwTelemetry[0].Status, tel.Status, "rotating the certificate keeps the tunnel's status")
		}
	}
	_, err = c.ModifyVpnTunnelCertificate(ctx, &ec2.ModifyVpnTunnelCertificateInput{
		VpnConnectionId:           aws.String(connID),
		VpnTunnelOutsideIpAddress: aws.String("192.0.2.250"),
	})
	var apiErr smithy.APIError
	require.ErrorAs(t, err, &apiErr, "a tunnel the connection does not have is refused")
	assert.Equal(t, "InvalidParameterValue", apiErr.ErrorCode())

	repl, err := c.ReplaceVpnTunnel(ctx, &ec2.ReplaceVpnTunnelInput{
		VpnConnectionId:           aws.String(connID),
		VpnTunnelOutsideIpAddress: aws.String(outsideIP),
	})
	require.NoError(t, err)
	assert.True(t, aws.ToBool(repl.Return))
}

// TestEC2_OutpostLagsAndFlowLogsTemplateSDK covers DescribeOutpostLags, which
// the local aws CLI lacks, and GetFlowLogsIntegrationTemplate.
func TestEC2_OutpostLagsAndFlowLogsTemplateSDK(t *testing.T) {
	t.Parallel()
	c := ec2Client()

	lags, err := c.DescribeOutpostLags(ctx, &ec2.DescribeOutpostLagsInput{})
	require.NoError(t, err)
	assert.Empty(t, lags.OutpostLags)

	// GetFlowLogsIntegrationTemplate needs a flow log, here on the default VPC.
	vpcs, err := c.DescribeVpcs(ctx, &ec2.DescribeVpcsInput{})
	require.NoError(t, err)
	require.NotEmpty(t, vpcs.Vpcs)
	vpcID := aws.ToString(vpcs.Vpcs[0].VpcId)

	fl, err := c.CreateFlowLogs(ctx, &ec2.CreateFlowLogsInput{
		ResourceIds:        []string{vpcID},
		ResourceType:       types.FlowLogsResourceTypeVpc,
		TrafficType:        types.TrafficTypeAll,
		LogDestinationType: types.LogDestinationTypeS3,
		LogDestination:     aws.String("arn:aws:s3:::flow-logs-bucket"),
	})
	require.NoError(t, err)
	require.NotEmpty(t, fl.FlowLogIds)
	flID := fl.FlowLogIds[0]
	defer func() { _, _ = c.DeleteFlowLogs(ctx, &ec2.DeleteFlowLogsInput{FlowLogIds: []string{flID}}) }()

	tmpl, err := c.GetFlowLogsIntegrationTemplate(ctx, &ec2.GetFlowLogsIntegrationTemplateInput{
		FlowLogId:                      aws.String(flID),
		ConfigDeliveryS3DestinationArn: aws.String("arn:aws:s3:::flow-logs-bucket/templates"),
		IntegrateServices: &types.IntegrateServices{
			AthenaIntegrations: []types.AthenaIntegration{{
				IntegrationResultS3DestinationArn: aws.String("arn:aws:s3:::flow-logs-bucket/athena"),
				PartitionLoadFrequency:            types.PartitionLoadFrequencyNone,
			}},
		},
	})
	require.NoError(t, err)
	assert.Contains(t, aws.ToString(tmpl.Result), "AWSTemplateFormatVersion")
}

// TestEC2_MiscHonestEmptySDK covers DescribeVpcEndpointAssociations,
// DescribeElasticGpus, DescribeSecondaryInterfaces,
// DescribeServiceLinkVirtualInterfaces,
// EnableReachabilityAnalyzerOrganizationSharing,
// GetVpcResourcesBlockingEncryptionEnforcement, GetManagedResourceVisibility
// and ModifyManagedResourceVisibility. aws CLI 2.26.6 lacks the last six.
func TestEC2_MiscHonestEmptySDK(t *testing.T) {
	t.Parallel()
	c := ec2Client()

	assoc, err := c.DescribeVpcEndpointAssociations(ctx, &ec2.DescribeVpcEndpointAssociationsInput{})
	require.NoError(t, err)
	assert.Empty(t, assoc.VpcEndpointAssociations)

	gpus, err := c.DescribeElasticGpus(ctx, &ec2.DescribeElasticGpusInput{})
	require.NoError(t, err)
	assert.Empty(t, gpus.ElasticGpuSet)

	sec, err := c.DescribeSecondaryInterfaces(ctx, &ec2.DescribeSecondaryInterfacesInput{})
	require.NoError(t, err)
	assert.Empty(t, sec.SecondaryInterfaces)

	slvi, err := c.DescribeServiceLinkVirtualInterfaces(ctx, &ec2.DescribeServiceLinkVirtualInterfacesInput{})
	require.NoError(t, err)
	assert.Empty(t, slvi.ServiceLinkVirtualInterfaces)

	share, err := c.EnableReachabilityAnalyzerOrganizationSharing(ctx, &ec2.EnableReachabilityAnalyzerOrganizationSharingInput{})
	require.NoError(t, err)
	assert.True(t, aws.ToBool(share.ReturnValue))

	vpcs, err := c.DescribeVpcs(ctx, &ec2.DescribeVpcsInput{})
	require.NoError(t, err)
	require.NotEmpty(t, vpcs.Vpcs)
	enc, err := c.GetVpcResourcesBlockingEncryptionEnforcement(ctx, &ec2.GetVpcResourcesBlockingEncryptionEnforcementInput{
		VpcId: vpcs.Vpcs[0].VpcId,
	})
	require.NoError(t, err)
	assert.Empty(t, enc.NonCompliantResources)

	vis, err := c.GetManagedResourceVisibility(ctx, &ec2.GetManagedResourceVisibilityInput{})
	require.NoError(t, err)
	require.NotNil(t, vis.Visibility)

	mod, err := c.ModifyManagedResourceVisibility(ctx, &ec2.ModifyManagedResourceVisibilityInput{
		DefaultVisibility: types.ManagedResourceDefaultVisibilityHidden,
	})
	require.NoError(t, err)
	require.NotNil(t, mod.Visibility)
	assert.Equal(t, types.ManagedResourceDefaultVisibilityHidden, mod.Visibility.DefaultVisibility)
	// Restore the default so the account setting stays out of other tests.
	_, _ = c.ModifyManagedResourceVisibility(ctx, &ec2.ModifyManagedResourceVisibilityInput{
		DefaultVisibility: types.ManagedResourceDefaultVisibilityVisible,
	})
}
