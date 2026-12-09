package aws_cli_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestEC2CLI_IdFormatPerPrincipal expects modify-identity-id-format to change
// only the named principal's ID format, and "all" to reach every principal.
func TestEC2CLI_IdFormatPerPrincipal(t *testing.T) {
	t.Parallel()
	useLong := strings.TrimSpace(runCLI(t, awsCLI("ec2", "describe-id-format",
		"--resource", "vpc",
		"--query", "Statuses[0].UseLongIds", "--output", "text")))
	if useLong != "True" {
		t.Fatalf("describe-id-format UseLongIds: got %q, want True", useLong)
	}

	account := strings.TrimSpace(runCLI(t, awsCLI("sts", "get-caller-identity", "--query", "Account", "--output", "text")))
	role := "arn:aws:iam::" + account + ":role/cli-idformat-role"
	runCLI(t, awsCLI("ec2", "modify-identity-id-format",
		"--principal-arn", role, "--resource", "subnet", "--no-use-long-ids"))

	roleView := strings.TrimSpace(runCLI(t, awsCLI("ec2", "describe-identity-id-format",
		"--principal-arn", role, "--resource", "subnet",
		"--query", "Statuses[0].[Resource,UseLongIds]", "--output", "text")))
	assert.Equal(t, "subnet\tFalse", roleView)
	mine := strings.TrimSpace(runCLI(t, awsCLI("ec2", "describe-id-format", "--resource", "subnet",
		"--query", "Statuses[0].UseLongIds", "--output", "text")))
	assert.Equal(t, "True", mine, "the caller keeps its own ID format")

	agg := strings.TrimSpace(runCLI(t, awsCLI("ec2", "describe-aggregate-id-format",
		"--query", "[UseLongIdsAggregated, Statuses[?Resource=='subnet'].UseLongIds | [0]]", "--output", "text")))
	assert.Equal(t, "False\tFalse", agg)

	principals := runCLI(t, awsCLI("ec2", "describe-principal-id-format", "--resources", "subnet",
		"--query", "Principals[].Arn", "--output", "text"))
	assert.Contains(t, principals, role)
	assert.Contains(t, principals, "arn:aws:iam::"+account+":root")

	runCLI(t, awsCLI("ec2", "modify-identity-id-format",
		"--principal-arn", "all", "--resource", "subnet", "--use-long-ids"))
	agg = strings.TrimSpace(runCLI(t, awsCLI("ec2", "describe-aggregate-id-format",
		"--query", "UseLongIdsAggregated", "--output", "text")))
	assert.Equal(t, "True", agg)
}

func TestEC2CLI_AddressAttributeRoundTrip(t *testing.T) {
	t.Parallel()
	out := runCLI(t, awsCLI("ec2", "allocate-address", "--domain", "vpc",
		"--query", "[AllocationId,PublicIp]", "--output", "text"))
	f := strings.Fields(out)
	if len(f) != 2 {
		t.Fatalf("allocate-address: got %q", strings.TrimSpace(out))
	}
	allocID, publicIP := f[0], f[1]
	defer func() { _ = awsCLI("ec2", "release-address", "--allocation-id", allocID).Run() }()

	ptr := strings.TrimSpace(runCLI(t, awsCLI("ec2", "modify-address-attribute",
		"--allocation-id", allocID, "--domain-name", "example.com",
		"--query", "Address.PtrRecordUpdate.Value", "--output", "text")))
	if ptr != "example.com." {
		t.Fatalf("modify-address-attribute PtrRecordUpdate: got %q, want example.com.", ptr)
	}
	described := strings.TrimSpace(runCLI(t, awsCLI("ec2", "describe-addresses-attribute",
		"--allocation-ids", allocID, "--attribute", "domain-name",
		"--query", "Addresses[0].[PublicIp,PtrRecord]", "--output", "text")))
	if described != publicIP+"\texample.com." {
		t.Fatalf("describe-addresses-attribute: got %q, want %s and example.com.", described, publicIP)
	}
	if out := runCLIExpectError(t, awsCLI("ec2", "release-address", "--allocation-id", allocID)); !strings.Contains(out, "InvalidAddress.Locked") {
		t.Fatalf("releasing an address with a reverse DNS record: %s", out)
	}

	gotAlloc := strings.TrimSpace(runCLI(t, awsCLI("ec2", "reset-address-attribute",
		"--allocation-id", allocID, "--attribute", "domain-name",
		"--query", "Address.AllocationId", "--output", "text")))
	if gotAlloc != allocID {
		t.Fatalf("reset-address-attribute AllocationId: got %q, want %q", gotAlloc, allocID)
	}
	left := strings.TrimSpace(runCLI(t, awsCLI("ec2", "describe-addresses-attribute",
		"--allocation-ids", allocID, "--attribute", "domain-name",
		"--query", "length(Addresses)", "--output", "text")))
	if left != "0" {
		t.Fatalf("describe-addresses-attribute after reset: got %s addresses, want 0", left)
	}

	rcStatus := strings.TrimSpace(runCLI(t, awsCLI("ec2", "restore-address-to-classic",
		"--public-ip", publicIP,
		"--query", "Status", "--output", "text")))
	if rcStatus != "InClassic" {
		t.Fatalf("restore-address-to-classic Status: got %q, want InClassic", rcStatus)
	}

	movedIP := strings.TrimSpace(runCLI(t, awsCLI("ec2", "describe-moving-addresses",
		"--public-ips", publicIP,
		"--query", "MovingAddressStatuses[0].PublicIp", "--output", "text")))
	if movedIP != publicIP {
		t.Fatalf("describe-moving-addresses PublicIp: got %q, want %q", movedIP, publicIP)
	}

	mvStatus := strings.TrimSpace(runCLI(t, awsCLI("ec2", "move-address-to-vpc",
		"--public-ip", publicIP,
		"--query", "Status", "--output", "text")))
	if mvStatus != "InVpc" {
		t.Fatalf("move-address-to-vpc Status: got %q, want InVpc", mvStatus)
	}
}

func TestEC2CLI_ClassicLinkRoundTrip(t *testing.T) {
	t.Parallel()
	vpcID := strings.TrimSpace(runCLI(t, awsCLI("ec2", "create-vpc",
		"--cidr-block", "10.73.0.0/16", "--query", "Vpc.VpcId", "--output", "text")))
	defer func() { _ = awsCLI("ec2", "delete-vpc", "--vpc-id", vpcID).Run() }()

	instID := strings.TrimSpace(runCLI(t, awsCLI("ec2", "run-instances",
		"--image-id", ec2AmazonLinuxAMI(t), "--instance-type", "t3.micro",
		"--query", "Instances[0].InstanceId", "--output", "text")))
	defer func() { _ = awsCLI("ec2", "terminate-instances", "--instance-ids", instID).Run() }()

	ret := strings.TrimSpace(runCLI(t, awsCLI("ec2", "attach-classic-link-vpc",
		"--instance-id", instID, "--vpc-id", vpcID, "--groups", "sg-12345678",
		"--query", "Return", "--output", "text")))
	if ret != "True" {
		t.Fatalf("attach-classic-link-vpc Return: got %q, want True", ret)
	}

	ret = strings.TrimSpace(runCLI(t, awsCLI("ec2", "detach-classic-link-vpc",
		"--instance-id", instID, "--vpc-id", vpcID,
		"--query", "Return", "--output", "text")))
	if ret != "True" {
		t.Fatalf("detach-classic-link-vpc Return: got %q, want True", ret)
	}
}

func TestEC2CLI_EnclaveCertificateRoundTrip(t *testing.T) {
	t.Parallel()
	const certArn = "arn:aws:acm:us-east-1:000000000000:certificate/cli-1234"
	const roleArn = "arn:aws:iam::000000000000:role/cli-enclave-role"

	bucket := strings.TrimSpace(runCLI(t, awsCLI("ec2", "associate-enclave-certificate-iam-role",
		"--certificate-arn", certArn, "--role-arn", roleArn,
		"--query", "CertificateS3BucketName", "--output", "text")))
	if bucket == "" || bucket == "None" {
		t.Fatalf("associate-enclave-certificate-iam-role CertificateS3BucketName: got %q", bucket)
	}

	gotRole := strings.TrimSpace(runCLI(t, awsCLI("ec2", "get-associated-enclave-certificate-iam-roles",
		"--certificate-arn", certArn,
		"--query", "AssociatedRoles[0].AssociatedRoleArn", "--output", "text")))
	if gotRole != roleArn {
		t.Fatalf("get-associated-enclave-certificate-iam-roles AssociatedRoleArn: got %q, want %q", gotRole, roleArn)
	}

	runCLI(t, awsCLI("ec2", "disassociate-enclave-certificate-iam-role",
		"--certificate-arn", certArn, "--role-arn", roleArn))
}

func TestEC2CLI_TgwConnectPeerRoundTrip(t *testing.T) {
	t.Parallel()
	tgwID := strings.TrimSpace(runCLI(t, awsCLI("ec2", "create-transit-gateway",
		"--query", "TransitGateway.TransitGatewayId", "--output", "text")))
	defer func() { _ = awsCLI("ec2", "delete-transit-gateway", "--transit-gateway-id", tgwID).Run() }()

	vpcID := strings.TrimSpace(runCLI(t, awsCLI("ec2", "create-vpc",
		"--cidr-block", "10.82.0.0/16", "--query", "Vpc.VpcId", "--output", "text")))
	defer func() { _ = awsCLI("ec2", "delete-vpc", "--vpc-id", vpcID).Run() }()
	subnetID := strings.TrimSpace(runCLI(t, awsCLI("ec2", "create-subnet",
		"--vpc-id", vpcID, "--cidr-block", "10.82.1.0/24",
		"--query", "Subnet.SubnetId", "--output", "text")))

	attID := strings.TrimSpace(runCLI(t, awsCLI("ec2", "create-transit-gateway-vpc-attachment",
		"--transit-gateway-id", tgwID, "--vpc-id", vpcID, "--subnet-ids", subnetID,
		"--query", "TransitGatewayVpcAttachment.TransitGatewayAttachmentId", "--output", "text")))

	connAttID := strings.TrimSpace(runCLI(t, awsCLI("ec2", "create-transit-gateway-connect",
		"--transport-transit-gateway-attachment-id", attID,
		"--options", "Protocol=gre",
		"--query", "TransitGatewayConnect.TransitGatewayAttachmentId", "--output", "text")))

	peerID := strings.TrimSpace(runCLI(t, awsCLI("ec2", "create-transit-gateway-connect-peer",
		"--transit-gateway-attachment-id", connAttID,
		"--peer-address", "10.82.2.10",
		"--inside-cidr-blocks", "169.254.6.0/29",
		"--bgp-options", "PeerAsn=64513",
		"--query", "TransitGatewayConnectPeer.TransitGatewayConnectPeerId", "--output", "text")))
	if peerID == "" || !strings.HasPrefix(peerID, "tgw-connect-peer-") {
		t.Fatalf("create-transit-gateway-connect-peer id: got %q", peerID)
	}

	gotID := strings.TrimSpace(runCLI(t, awsCLI("ec2", "describe-transit-gateway-connect-peers",
		"--transit-gateway-connect-peer-ids", peerID,
		"--query", "TransitGatewayConnectPeers[0].TransitGatewayConnectPeerId", "--output", "text")))
	if gotID != peerID {
		t.Fatalf("describe-transit-gateway-connect-peers id: got %q, want %q", gotID, peerID)
	}

	runCLI(t, awsCLI("ec2", "delete-transit-gateway-connect-peer",
		"--transit-gateway-connect-peer-id", peerID))
}

func TestEC2CLI_VpcPeeringOptionsRoundTrip(t *testing.T) {
	t.Parallel()
	vpcA := strings.TrimSpace(runCLI(t, awsCLI("ec2", "create-vpc",
		"--cidr-block", "10.95.0.0/16", "--query", "Vpc.VpcId", "--output", "text")))
	defer func() { _ = awsCLI("ec2", "delete-vpc", "--vpc-id", vpcA).Run() }()
	vpcB := strings.TrimSpace(runCLI(t, awsCLI("ec2", "create-vpc",
		"--cidr-block", "10.96.0.0/16", "--query", "Vpc.VpcId", "--output", "text")))
	defer func() { _ = awsCLI("ec2", "delete-vpc", "--vpc-id", vpcB).Run() }()

	pcxID := strings.TrimSpace(runCLI(t, awsCLI("ec2", "create-vpc-peering-connection",
		"--vpc-id", vpcA, "--peer-vpc-id", vpcB,
		"--query", "VpcPeeringConnection.VpcPeeringConnectionId", "--output", "text")))

	gotDns := strings.TrimSpace(runCLI(t, awsCLI("ec2", "modify-vpc-peering-connection-options",
		"--vpc-peering-connection-id", pcxID,
		"--requester-peering-connection-options", "AllowDnsResolutionFromRemoteVpc=true",
		"--query", "RequesterPeeringConnectionOptions.AllowDnsResolutionFromRemoteVpc", "--output", "text")))
	if gotDns != "True" {
		t.Fatalf("modify-vpc-peering-connection-options AllowDnsResolutionFromRemoteVpc: got %q, want True", gotDns)
	}

	// Reject a separate peering, leaving the one above to its cleanup.
	vpcC := strings.TrimSpace(runCLI(t, awsCLI("ec2", "create-vpc",
		"--cidr-block", "10.97.0.0/16", "--query", "Vpc.VpcId", "--output", "text")))
	defer func() { _ = awsCLI("ec2", "delete-vpc", "--vpc-id", vpcC).Run() }()
	pcx2ID := strings.TrimSpace(runCLI(t, awsCLI("ec2", "create-vpc-peering-connection",
		"--vpc-id", vpcA, "--peer-vpc-id", vpcC,
		"--query", "VpcPeeringConnection.VpcPeeringConnectionId", "--output", "text")))
	ret := strings.TrimSpace(runCLI(t, awsCLI("ec2", "reject-vpc-peering-connection",
		"--vpc-peering-connection-id", pcx2ID,
		"--query", "Return", "--output", "text")))
	if ret != "True" {
		t.Fatalf("reject-vpc-peering-connection Return: got %q, want True", ret)
	}

	_ = awsCLI("ec2", "delete-vpc-peering-connection", "--vpc-peering-connection-id", pcxID).Run()
}

func TestEC2CLI_NetworkAclAssociationRoundTrip(t *testing.T) {
	t.Parallel()
	vpcID := strings.TrimSpace(runCLI(t, awsCLI("ec2", "create-vpc",
		"--cidr-block", "10.98.0.0/16", "--query", "Vpc.VpcId", "--output", "text")))
	defer func() { _ = awsCLI("ec2", "delete-vpc", "--vpc-id", vpcID).Run() }()
	subnetID := strings.TrimSpace(runCLI(t, awsCLI("ec2", "create-subnet",
		"--vpc-id", vpcID, "--cidr-block", "10.98.1.0/24",
		"--query", "Subnet.SubnetId", "--output", "text")))

	acl1 := strings.TrimSpace(runCLI(t, awsCLI("ec2", "create-network-acl",
		"--vpc-id", vpcID, "--query", "NetworkAcl.NetworkAclId", "--output", "text")))
	defer func() { _ = awsCLI("ec2", "delete-network-acl", "--network-acl-id", acl1).Run() }()
	acl2 := strings.TrimSpace(runCLI(t, awsCLI("ec2", "create-network-acl",
		"--vpc-id", vpcID, "--query", "NetworkAcl.NetworkAclId", "--output", "text")))
	defer func() { _ = awsCLI("ec2", "delete-network-acl", "--network-acl-id", acl2).Run() }()

	defaultAssoc := strings.TrimSpace(runCLI(t, awsCLI("ec2", "describe-network-acls",
		"--filters", "Name=association.subnet-id,Values="+subnetID, "Name=default,Values=true",
		"--query", "NetworkAcls[0].Associations[?SubnetId=='"+subnetID+"'].NetworkAclAssociationId | [0]", "--output", "text")))
	if !strings.HasPrefix(defaultAssoc, "aclassoc-") {
		t.Fatalf("a new subnet must start on the default network ACL; association: got %q", defaultAssoc)
	}
	if out := runCLIExpectError(t, awsCLI("ec2", "replace-network-acl-association",
		"--association-id", "aclassoc-0123456789abcdef0", "--network-acl-id", acl1)); !strings.Contains(out, "InvalidAssociationID.NotFound") {
		t.Fatalf("an unknown association must be refused: %s", out)
	}

	seedAssoc := strings.TrimSpace(runCLI(t, awsCLI("ec2", "replace-network-acl-association",
		"--association-id", defaultAssoc, "--network-acl-id", acl1,
		"--query", "NewAssociationId", "--output", "text")))
	if seedAssoc == "" || seedAssoc == "None" {
		t.Fatalf("seed replace-network-acl-association NewAssociationId: got %q", seedAssoc)
	}

	newAssoc := strings.TrimSpace(runCLI(t, awsCLI("ec2", "replace-network-acl-association",
		"--association-id", seedAssoc, "--network-acl-id", acl2,
		"--query", "NewAssociationId", "--output", "text")))
	if newAssoc == "" || newAssoc == "None" || newAssoc == seedAssoc {
		t.Fatalf("replace-network-acl-association NewAssociationId: got %q", newAssoc)
	}
	if out := runCLIExpectError(t, awsCLI("ec2", "delete-network-acl", "--network-acl-id", acl2)); !strings.Contains(out, "DependencyViolation") {
		t.Fatalf("an associated ACL must not delete: %s", out)
	}
	runCLI(t, awsCLI("ec2", "delete-subnet", "--subnet-id", subnetID))
	runCLI(t, awsCLI("ec2", "delete-network-acl", "--network-acl-id", acl2))
}

// TestEC2CLI_MiscHonestEmpty covers the read-only operations aws CLI 2.26.6
// supports: describe-vpc-endpoint-associations, describe-elastic-gpus and
// enable-reachability-analyzer-organization-sharing.
//
// The rest lack an aws CLI 2.26.6 verb, so the SDK suite
// (TestEC2_MiscHonestEmptySDK, TestEC2_OutpostLagsAndFlowLogsTemplateSDK,
// TestEC2_TgwClientVpnAttachmentSDK) covers them:
// describe-secondary-interfaces, describe-service-link-virtual-interfaces,
// describe-outpost-lags, describe-transit-gateway-metering-policies,
// get-managed-resource-visibility, modify-managed-resource-visibility,
// get-vpc-resources-blocking-encryption-enforcement and
// get-flow-logs-integration-template.
func TestEC2CLI_MiscHonestEmpty(t *testing.T) {
	t.Parallel()
	// Assert the account's empty collections: a handler answering with another
	// account's resources fails here.
	var associations struct {
		VpcEndpointAssociations []json.RawMessage `json:"VpcEndpointAssociations"`
	}
	parseJSON(t, runCLI(t, awsCLI("ec2", "describe-vpc-endpoint-associations", "--output", "json")), &associations)
	assert.Empty(t, associations.VpcEndpointAssociations)

	var gpus struct {
		ElasticGpuSet []json.RawMessage `json:"ElasticGpuSet"`
	}
	parseJSON(t, runCLI(t, awsCLI("ec2", "describe-elastic-gpus", "--output", "json")), &gpus)
	assert.Empty(t, gpus.ElasticGpuSet)

	// The operation returns only whether sharing took.
	var sharing struct {
		ReturnValue bool `json:"ReturnValue"`
	}
	parseJSON(t, runCLI(t, awsCLI("ec2", "enable-reachability-analyzer-organization-sharing", "--output", "json")), &sharing)
	assert.True(t, sharing.ReturnValue)
}

func TestEC2CLI_ClientVpnExportRoundTrip(t *testing.T) {
	t.Parallel()
	epID := strings.TrimSpace(runCLI(t, awsCLI("ec2", "create-client-vpn-endpoint",
		"--client-cidr-block", "10.210.0.0/22",
		"--server-certificate-arn", "arn:aws:acm:us-east-1:000000000000:certificate/server",
		"--authentication-options", "Type=certificate-authentication,MutualAuthentication={ClientRootCertificateChainArn=arn:aws:acm:us-east-1:000000000000:certificate/client}",
		"--connection-log-options", "Enabled=false",
		"--query", "ClientVpnEndpointId", "--output", "text")))
	defer func() { _ = awsCLI("ec2", "delete-client-vpn-endpoint", "--client-vpn-endpoint-id", epID).Run() }()

	cfg := runCLI(t, awsCLI("ec2", "export-client-vpn-client-configuration",
		"--client-vpn-endpoint-id", epID,
		"--query", "ClientConfiguration", "--output", "text"))
	if !strings.Contains(cfg, "client") {
		t.Fatalf("export-client-vpn-client-configuration: got %q", strings.TrimSpace(cfg))
	}

	runCLI(t, awsCLI("ec2", "import-client-vpn-client-certificate-revocation-list",
		"--client-vpn-endpoint-id", epID,
		"--certificate-revocation-list", "-----BEGIN X509 CRL-----\nMIIBxzCC\n-----END X509 CRL-----\n"))

	code := strings.TrimSpace(runCLI(t, awsCLI("ec2", "export-client-vpn-client-certificate-revocation-list",
		"--client-vpn-endpoint-id", epID,
		"--query", "Status.Code", "--output", "text")))
	if code != "active" {
		t.Fatalf("export-client-vpn-client-certificate-revocation-list Status.Code: got %q, want active", code)
	}
}
