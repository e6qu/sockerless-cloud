package main

import "github.com/e6qu/sockerless-cloud/sim"

// ec2TagStore is one EC2 store whose resources CreateTags, DeleteTags and
// DescribeTags reach, under the resource-type DescribeTags reports.
type ec2TagStore struct {
	resourceType string
	// retag applies f to the tags of the resource id names, reporting whether
	// this store holds it.
	retag func(id string, f func([]EC2Tag) []EC2Tag) bool
	each  func(yield func(id string, tags []EC2Tag))
	get   func(id string) ([]EC2Tag, bool)
}

// ec2TagStoreOf registers a store keyed by its resources' IDs. It reads the
// package variable at each call, so a store a test swaps in is the one served.
func ec2TagStoreOf[T any](resourceType string, store *sim.Store[T], id func(*T) string, tags func(*T) *[]EC2Tag) ec2TagStore {
	return ec2TagStore{
		resourceType: resourceType,
		retag: func(rid string, f func([]EC2Tag) []EC2Tag) bool {
			return *store != nil && (*store).Update(rid, func(v *T) { t := tags(v); *t = f(*t) })
		},
		each: func(yield func(string, []EC2Tag)) {
			if *store == nil {
				return
			}
			for _, v := range (*store).List() {
				yield(id(&v), *tags(&v))
			}
		},
		get: func(rid string) ([]EC2Tag, bool) {
			if *store == nil {
				return nil, false
			}
			v, ok := (*store).Get(rid)
			if !ok {
				return nil, false
			}
			return *tags(&v), true
		},
	}
}

// ec2NamedTagStoreOf registers a store keyed by name, whose resources the tag
// operations still address by ID.
func ec2NamedTagStoreOf[T any](resourceType string, store *sim.Store[T], id, name func(*T) string, tags func(*T) *[]EC2Tag) ec2TagStore {
	byName := ec2TagStoreOf(resourceType, store, id, tags)
	keyOf := func(rid string) (string, bool) {
		if *store == nil {
			return "", false
		}
		for _, v := range (*store).Filter(func(v T) bool { return id(&v) == rid }) {
			return name(&v), true
		}
		return "", false
	}
	return ec2TagStore{
		resourceType: resourceType,
		retag: func(rid string, f func([]EC2Tag) []EC2Tag) bool {
			key, ok := keyOf(rid)
			return ok && byName.retag(key, f)
		},
		each: byName.each,
		get: func(rid string) ([]EC2Tag, bool) {
			key, ok := keyOf(rid)
			if !ok {
				return nil, false
			}
			return byName.get(key)
		},
	}
}

var ec2TagStores = []ec2TagStore{
	ec2TagStoreOf("application-status-check", &ec2AppStatusChecks, func(v *EC2ApplicationStatusCheck) string { return v.ApplicationStatusCheckId }, func(v *EC2ApplicationStatusCheck) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("capacity-block", &ec2CapacityBlocks, func(v *EC2CapacityBlock) string { return v.CapacityBlockId }, func(v *EC2CapacityBlock) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("capacity-manager-data-export", &ec2CapacityManagerDataExports, func(v *EC2CapacityManagerDataExport) string { return v.CapacityManagerDataExportId }, func(v *EC2CapacityManagerDataExport) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("capacity-reservation", &ec2CapacityReservations, func(v *EC2CapacityReservation) string { return v.CapacityReservationId }, func(v *EC2CapacityReservation) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("capacity-reservation-fleet", &ec2CapacityReservationFleets, func(v *EC2CapacityReservationFleet) string { return v.CapacityReservationFleetId }, func(v *EC2CapacityReservationFleet) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("capacity-reservation-modification-quote", &ec2CapacityQuotes, func(v *EC2CapacityReservationQuote) string { return v.QuoteId }, func(v *EC2CapacityReservationQuote) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("carrier-gateway", &ec2CarrierGateways, func(v *EC2CarrierGateway) string { return v.CarrierGatewayId }, func(v *EC2CarrierGateway) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("client-vpn-endpoint", &ec2ClientVpnEndpoint, func(v *EC2ClientVpnEndpoint) string { return v.ClientVpnEndpointId }, func(v *EC2ClientVpnEndpoint) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("coip-pool", &ec2CoipPools, func(v *EC2CoipPool) string { return v.PoolId }, func(v *EC2CoipPool) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("customer-gateway", &ec2CustomerGateways, func(v *EC2CustomerGateway) string { return v.CustomerGatewayId }, func(v *EC2CustomerGateway) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("declarative-policies-report", &ec2DeclarativePoliciesReports, func(v *EC2DeclarativePoliciesReport) string { return v.ReportId }, func(v *EC2DeclarativePoliciesReport) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("dedicated-host", &ec2Hosts, func(v *EC2Host) string { return v.HostId }, func(v *EC2Host) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("dhcp-options", &ec2DhcpOptions, func(v *EC2DhcpOptions) string { return v.DhcpOptionsId }, func(v *EC2DhcpOptions) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("egress-only-internet-gateway", &ec2EgressOnlyGateways, func(v *EC2EgressOnlyInternetGateway) string { return v.EgressOnlyInternetGatewayId }, func(v *EC2EgressOnlyInternetGateway) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("elastic-ip", &ec2ElasticIPs, func(v *EC2ElasticIP) string { return v.AllocationId }, func(v *EC2ElasticIP) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("export-image-task", &ec2ExportImageTasks, func(v *EC2ExportImageTask) string { return v.ExportImageTaskId }, func(v *EC2ExportImageTask) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("export-instance-task", &ec2InstanceExportTasks, func(v *EC2InstanceExportTask) string { return v.ExportTaskId }, func(v *EC2InstanceExportTask) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("fleet", &ec2Fleets, func(v *EC2Fleet) string { return v.FleetId }, func(v *EC2Fleet) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("fpga-image", &ec2FpgaImages, func(v *EC2FpgaImage) string { return v.FpgaImageId }, func(v *EC2FpgaImage) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("host-reservation", &ec2HostReservations, func(v *EC2HostReservation) string { return v.HostReservationId }, func(v *EC2HostReservation) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("image", &ec2Images, func(v *EC2Image) string { return v.ImageId }, func(v *EC2Image) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("image-usage-report", &ec2ImageUsageReports, func(v *EC2ImageUsageReport) string { return v.ReportId }, func(v *EC2ImageUsageReport) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("import-image-task", &ec2ImportImageTasks, func(v *EC2ImportImageTask) string { return v.ImportTaskId }, func(v *EC2ImportImageTask) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("import-snapshot-task", &ec2ImportSnapshotTasks, func(v *EC2ImportSnapshotTask) string { return v.ImportTaskId }, func(v *EC2ImportSnapshotTask) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("instance", &ec2Instances, func(v *EC2Instance) string { return v.InstanceId }, func(v *EC2Instance) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("instance-connect-endpoint", &ec2InstanceConnectEndpoints, func(v *EC2InstanceConnectEndpoint) string { return v.InstanceConnectEndpointId }, func(v *EC2InstanceConnectEndpoint) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("instance-event-window", &ec2EventWindows, func(v *EC2InstanceEventWindow) string { return v.InstanceEventWindowId }, func(v *EC2InstanceEventWindow) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("internet-gateway", &ec2InternetGateways, func(v *EC2InternetGateway) string { return v.InternetGatewayId }, func(v *EC2InternetGateway) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("ipam", &ec2Ipams, func(v *EC2Ipam) string { return v.IpamId }, func(v *EC2Ipam) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("ipam-external-resource-verification-token", &ec2IpamExtResTokens, func(v *EC2IpamExternalResourceVerificationToken) string {
		return v.IpamExternalResourceVerificationTokenId
	}, func(v *EC2IpamExternalResourceVerificationToken) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("ipam-internet-registry-association", &ec2IpamRegistryAssociations, func(v *EC2IpamInternetRegistryAssociation) string { return v.IpamInternetRegistryAssociationId }, func(v *EC2IpamInternetRegistryAssociation) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("ipam-policy", &ec2IpamPolicies, func(v *EC2IpamPolicy) string { return v.IpamPolicyId }, func(v *EC2IpamPolicy) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("ipam-pool", &ec2IpamPools, func(v *EC2IpamPool) string { return v.IpamPoolId }, func(v *EC2IpamPool) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("ipam-prefix-list-resolver", &ec2IpamPLResolvers, func(v *EC2IpamPrefixListResolver) string { return v.IpamPrefixListResolverId }, func(v *EC2IpamPrefixListResolver) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("ipam-prefix-list-resolver-target", &ec2IpamPLResolverTgts, func(v *EC2IpamPrefixListResolverTarget) string { return v.IpamPrefixListResolverTargetId }, func(v *EC2IpamPrefixListResolverTarget) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("ipam-resource-discovery", &ec2IpamResourceDiscos, func(v *EC2IpamResourceDiscovery) string { return v.IpamResourceDiscoveryId }, func(v *EC2IpamResourceDiscovery) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("ipam-resource-discovery-association", &ec2IpamResourceDiscoAsns, func(v *EC2IpamResourceDiscoveryAssociation) string { return v.IpamResourceDiscoveryAssociationId }, func(v *EC2IpamResourceDiscoveryAssociation) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("ipam-scope", &ec2IpamScopes, func(v *EC2IpamScope) string { return v.IpamScopeId }, func(v *EC2IpamScope) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("ipv4pool-ec2", &ec2PublicIpv4Pools, func(v *EC2PublicIpv4Pool) string { return v.PoolId }, func(v *EC2PublicIpv4Pool) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("ipv6pool-ec2", &ec2Ipv6Pools, func(v *EC2Ipv6Pool) string { return v.PoolId }, func(v *EC2Ipv6Pool) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("launch-template", &ec2LaunchTemplates, func(v *EC2LaunchTemplate) string { return v.LaunchTemplateId }, func(v *EC2LaunchTemplate) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("local-gateway", &ec2LocalGateways, func(v *EC2LocalGateway) string { return v.LocalGatewayId }, func(v *EC2LocalGateway) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("local-gateway-route-table", &ec2LocalGatewayRouteTables, func(v *EC2LocalGatewayRouteTable) string { return v.LocalGatewayRouteTableId }, func(v *EC2LocalGatewayRouteTable) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("local-gateway-route-table-virtual-interface-group-association", &ec2LocalGatewayVigAssocs, func(v *EC2LocalGatewayRouteTableVigAssociation) string { return v.AssociationId }, func(v *EC2LocalGatewayRouteTableVigAssociation) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("local-gateway-route-table-vpc-association", &ec2LocalGatewayVpcAssocs, func(v *EC2LocalGatewayRouteTableVpcAssociation) string { return v.AssociationId }, func(v *EC2LocalGatewayRouteTableVpcAssociation) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("local-gateway-virtual-interface", &ec2LocalGatewayVifs, func(v *EC2LocalGatewayVirtualInterface) string { return v.LocalGatewayVirtualInterfaceId }, func(v *EC2LocalGatewayVirtualInterface) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("local-gateway-virtual-interface-group", &ec2LocalGatewayVifGroups, func(v *EC2LocalGatewayVirtualInterfaceGroup) string { return v.LocalGatewayVirtualInterfaceGroupId }, func(v *EC2LocalGatewayVirtualInterfaceGroup) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("mac-modification-task", &ec2MacModificationTasks, func(v *EC2MacModificationTask) string { return v.MacModificationTaskId }, func(v *EC2MacModificationTask) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("natgateway", &ec2NatGateways, func(v *EC2NatGateway) string { return v.NatGatewayId }, func(v *EC2NatGateway) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("network-acl", &ec2NetworkAcls, func(v *EC2NetworkAcl) string { return v.NetworkAclId }, func(v *EC2NetworkAcl) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("network-insights-access-scope", &ec2NetworkInsightsAccessScopes, func(v *EC2NetworkInsightsAccessScope) string { return v.NetworkInsightsAccessScopeId }, func(v *EC2NetworkInsightsAccessScope) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("network-insights-access-scope-analysis", &ec2NetworkInsightsScopeAnalyses, func(v *EC2NetworkInsightsAccessScopeAnalysis) string { return v.NetworkInsightsAccessScopeAnalysisId }, func(v *EC2NetworkInsightsAccessScopeAnalysis) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("network-insights-analysis", &ec2NetworkInsightsAnalyses, func(v *EC2NetworkInsightsAnalysis) string { return v.NetworkInsightsAnalysisId }, func(v *EC2NetworkInsightsAnalysis) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("network-insights-path", &ec2NetworkInsightsPaths, func(v *EC2NetworkInsightsPath) string { return v.NetworkInsightsPathId }, func(v *EC2NetworkInsightsPath) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("network-interface", &ec2NetworkInterfaces, func(v *EC2NetworkInterface) string { return v.NetworkInterfaceId }, func(v *EC2NetworkInterface) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("prefix-list", &ec2ManagedPrefixLists, func(v *EC2ManagedPrefixList) string { return v.PrefixListId }, func(v *EC2ManagedPrefixList) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("replace-root-volume-task", &ec2ReplaceRootVolumeTasks, func(v *EC2ReplaceRootVolumeTask) string { return v.ReplaceRootVolumeTaskId }, func(v *EC2ReplaceRootVolumeTask) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("reserved-instances", &ec2ReservedInstances, func(v *EC2ReservedInstances) string { return v.ReservedInstancesId }, func(v *EC2ReservedInstances) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("route-server", &ec2RouteServers, func(v *EC2RouteServer) string { return v.RouteServerId }, func(v *EC2RouteServer) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("route-server-endpoint", &ec2RouteServerEndpoints, func(v *EC2RouteServerEndpoint) string { return v.RouteServerEndpointId }, func(v *EC2RouteServerEndpoint) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("route-server-peer", &ec2RouteServerPeers, func(v *EC2RouteServerPeer) string { return v.RouteServerPeerId }, func(v *EC2RouteServerPeer) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("route-table", &ec2RouteTables, func(v *EC2RouteTable) string { return v.RouteTableId }, func(v *EC2RouteTable) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("secondary-network", &ec2SecondaryNetworks, func(v *EC2SecondaryNetwork) string { return v.SecondaryNetworkId }, func(v *EC2SecondaryNetwork) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("secondary-subnet", &ec2SecondarySubnets, func(v *EC2SecondarySubnet) string { return v.SecondarySubnetId }, func(v *EC2SecondarySubnet) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("security-group", &ec2SecurityGroups, func(v *EC2SecurityGroup) string { return v.GroupId }, func(v *EC2SecurityGroup) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("security-group-rule", &ec2SecurityGroupRules, func(v *EC2SecurityGroupRule) string { return v.RuleId }, func(v *EC2SecurityGroupRule) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("snapshot", &ec2Snapshots, func(v *EC2Snapshot) string { return v.SnapshotId }, func(v *EC2Snapshot) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("spot-fleet-request", &ec2SpotFleetRequests, func(v *EC2SpotFleetRequest) string { return v.SpotFleetRequestId }, func(v *EC2SpotFleetRequest) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("spot-instances-request", &ec2SpotInstanceRequests, func(v *EC2SpotInstanceRequest) string { return v.SpotInstanceRequestId }, func(v *EC2SpotInstanceRequest) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("subnet", &ec2Subnets, func(v *EC2Subnet) string { return v.SubnetId }, func(v *EC2Subnet) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("subnet-cidr-reservation", &ec2SubnetCidrReservations, func(v *EC2SubnetCidrReservation) string { return v.SubnetCidrReservationId }, func(v *EC2SubnetCidrReservation) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("traffic-mirror-filter", &ec2TmFilters, func(v *EC2TrafficMirrorFilter) string { return v.TrafficMirrorFilterId }, func(v *EC2TrafficMirrorFilter) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("traffic-mirror-session", &ec2TmSessions, func(v *EC2TrafficMirrorSession) string { return v.TrafficMirrorSessionId }, func(v *EC2TrafficMirrorSession) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("traffic-mirror-target", &ec2TmTargets, func(v *EC2TrafficMirrorTarget) string { return v.TrafficMirrorTargetId }, func(v *EC2TrafficMirrorTarget) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("transit-gateway", &ec2TransitGateways, func(v *EC2TransitGateway) string { return v.TransitGatewayId }, func(v *EC2TransitGateway) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("transit-gateway-attachment", &ec2TGWConnects, func(v *EC2TransitGatewayConnect) string { return v.TransitGatewayAttachmentId }, func(v *EC2TransitGatewayConnect) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("transit-gateway-attachment", &ec2TGWPeeringAttachments, func(v *EC2TransitGatewayPeeringAttachment) string { return v.TransitGatewayAttachmentId }, func(v *EC2TransitGatewayPeeringAttachment) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("transit-gateway-attachment", &ec2TGWVpcAttachments, func(v *EC2TransitGatewayVpcAttachment) string { return v.TransitGatewayAttachmentId }, func(v *EC2TransitGatewayVpcAttachment) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("transit-gateway-connect-peer", &ec2TGWConnectPeers, func(v *EC2TransitGatewayConnectPeer) string { return v.TransitGatewayConnectPeerId }, func(v *EC2TransitGatewayConnectPeer) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("transit-gateway-metering-policy", &ec2TGWMeteringPolicies, func(v *EC2TGWMeteringPolicy) string { return v.TransitGatewayMeteringPolicyId }, func(v *EC2TGWMeteringPolicy) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("transit-gateway-multicast-domain", &ec2TGWMulticastDomains, func(v *EC2TransitGatewayMulticastDomain) string { return v.TransitGatewayMulticastDomainId }, func(v *EC2TransitGatewayMulticastDomain) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("transit-gateway-policy-table", &ec2TGWPolicyTables, func(v *EC2TGWPolicyTable) string { return v.TransitGatewayPolicyTableId }, func(v *EC2TGWPolicyTable) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("transit-gateway-route-table", &ec2TransitGatewayRouteTables, func(v *EC2TransitGatewayRouteTable) string { return v.TransitGatewayRouteTableId }, func(v *EC2TransitGatewayRouteTable) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("transit-gateway-route-table-announcement", &ec2TGWRouteTableAnnouncement, func(v *EC2TGWRouteTableAnnouncement) string { return v.TransitGatewayRouteTableAnnouncementId }, func(v *EC2TGWRouteTableAnnouncement) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("verified-access-endpoint", &ec2VaEndpoints, func(v *EC2VerifiedAccessEndpoint) string { return v.VerifiedAccessEndpointId }, func(v *EC2VerifiedAccessEndpoint) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("verified-access-group", &ec2VaGroups, func(v *EC2VerifiedAccessGroup) string { return v.VerifiedAccessGroupId }, func(v *EC2VerifiedAccessGroup) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("verified-access-instance", &ec2VaInstances, func(v *EC2VerifiedAccessInstance) string { return v.VerifiedAccessInstanceId }, func(v *EC2VerifiedAccessInstance) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("verified-access-trust-provider", &ec2VaTrustProviders, func(v *EC2VerifiedAccessTrustProvider) string { return v.VerifiedAccessTrustProviderId }, func(v *EC2VerifiedAccessTrustProvider) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("volume", &ec2Volumes, func(v *EC2Volume) string { return v.VolumeId }, func(v *EC2Volume) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("vpc", &ec2Vpcs, func(v *EC2Vpc) string { return v.VpcId }, func(v *EC2Vpc) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("vpc-block-public-access-exclusion", &ec2VpcBpaExclusions, func(v *EC2VpcBpaExclusion) string { return v.ExclusionId }, func(v *EC2VpcBpaExclusion) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("vpc-encryption-control", &ec2VpcEncryptionControls, func(v *EC2VpcEncryptionControl) string { return v.VpcEncryptionControlId }, func(v *EC2VpcEncryptionControl) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("vpc-endpoint", &ec2VpcEndpoints, func(v *EC2VpcEndpoint) string { return v.VpcEndpointId }, func(v *EC2VpcEndpoint) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("vpc-endpoint-connection", &ec2VpcEndpointConns, func(v *EC2VpcEndpointConnection) string { return v.VpcEndpointConnectionId }, func(v *EC2VpcEndpointConnection) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("vpc-endpoint-service", &ec2VpcEndpointServices, func(v *EC2VpcEndpointServiceConfiguration) string { return v.ServiceId }, func(v *EC2VpcEndpointServiceConfiguration) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("vpc-flow-log", &ec2FlowLogs, func(v *EC2FlowLog) string { return v.FlowLogId }, func(v *EC2FlowLog) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("vpc-peering-connection", &ec2VpcPeerings, func(v *EC2VpcPeeringConnection) string { return v.VpcPeeringConnectionId }, func(v *EC2VpcPeeringConnection) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("vpn-concentrator", &ec2VpnConcentrators, func(v *EC2VpnConcentrator) string { return v.VpnConcentratorId }, func(v *EC2VpnConcentrator) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("vpn-connection", &ec2VpnConnections, func(v *EC2VpnConnection) string { return v.VpnConnectionId }, func(v *EC2VpnConnection) *[]EC2Tag { return &v.Tags }),
	ec2TagStoreOf("vpn-gateway", &ec2VpnGateways, func(v *EC2VpnGateway) string { return v.VpnGatewayId }, func(v *EC2VpnGateway) *[]EC2Tag { return &v.Tags }),
	ec2NamedTagStoreOf("key-pair", &ec2KeyPairs, func(v *EC2KeyPair) string { return v.KeyPairId }, func(v *EC2KeyPair) string { return v.KeyName }, func(v *EC2KeyPair) *[]EC2Tag { return &v.Tags }),
	ec2NamedTagStoreOf("placement-group", &ec2PlacementGroups, func(v *EC2PlacementGroup) string { return v.GroupId }, func(v *EC2PlacementGroup) string { return v.GroupName }, func(v *EC2PlacementGroup) *[]EC2Tag { return &v.Tags }),
}
