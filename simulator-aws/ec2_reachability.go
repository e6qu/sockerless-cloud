package main

import (
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
)

// Reachability Analyzer traces a path's packet through the simulator's own
// security groups, network ACLs and route tables, hop by hop, as the vendored
// reachability-explanation-codes.md.gz names each blocking component.

type EC2AnalysisComponent struct {
	Id  string
	Arn string
}

type EC2AnalysisPortRange struct {
	From int
	To   int
}

type EC2AnalysisSecurityGroupRule struct {
	Cidr            string
	Direction       string
	SecurityGroupId string
	PortRange       *EC2AnalysisPortRange
	Protocol        string
}

type EC2AnalysisAclRule struct {
	Cidr       string
	Egress     bool
	PortRange  *EC2AnalysisPortRange
	Protocol   string
	RuleAction string
	RuleNumber int
}

type EC2PathComponent struct {
	SequenceNumber    int
	Component         EC2AnalysisComponent
	Subnet            *EC2AnalysisComponent
	Vpc               *EC2AnalysisComponent
	SecurityGroupRule *EC2AnalysisSecurityGroupRule
	AclRule           *EC2AnalysisAclRule
	RouteTableRoute   *EC2Route
}

type EC2Explanation struct {
	ExplanationCode      string
	Direction            string
	Component            *EC2AnalysisComponent
	NetworkInterface     *EC2AnalysisComponent
	SecurityGroup        *EC2AnalysisComponent
	SecurityGroups       []EC2AnalysisComponent
	Acl                  *EC2AnalysisComponent
	AclRule              *EC2AnalysisAclRule
	RouteTable           *EC2AnalysisComponent
	InternetGateway      *EC2AnalysisComponent
	NatGateway           *EC2AnalysisComponent
	VpcPeeringConnection *EC2AnalysisComponent
	Subnet               *EC2AnalysisComponent
	Vpc                  *EC2AnalysisComponent
}

func niaComponent(resourceType, id string) *EC2AnalysisComponent {
	return &EC2AnalysisComponent{Id: id, Arn: ec2ResourceArn(resourceType, id)}
}

// niaEndpoint is one end of a path: a network interface (named directly or
// through its instance) or an internet gateway.
type niaEndpoint struct {
	named EC2AnalysisComponent
	eni   *EC2NetworkInterface
	igw   *EC2InternetGateway
}

// niaResourceID reads the resource ID out of an ARN, or returns a bare ID.
func niaResourceID(ref string) string {
	if a, ok := parseAWSARN(ref); ok {
		return a.Resource[strings.LastIndex(a.Resource, "/")+1:]
	}
	return ref
}

// niaResolve answers the endpoint a path names, false when no such resource
// exists, and an explanation code when it exists but the analyzer cannot
// place it on a network.
func niaResolve(ref string) (niaEndpoint, string) {
	id := niaResourceID(ref)
	switch {
	case strings.HasPrefix(id, "i-"):
		inst, ok := ec2Instances.Get(id)
		if !ok {
			return niaEndpoint{}, "NO_SOURCE_OR_DESTINATION"
		}
		eni, ok := ec2NetworkInterfaces.Get(inst.NetworkInterfaceId)
		if !ok || inst.State == "terminated" {
			return niaEndpoint{}, "UNASSOCIATED_COMPONENT"
		}
		return niaEndpoint{named: *niaComponent("instance", id), eni: &eni}, ""
	case strings.HasPrefix(id, "eni-"):
		eni, ok := ec2NetworkInterfaces.Get(id)
		if !ok {
			return niaEndpoint{}, "NO_SOURCE_OR_DESTINATION"
		}
		return niaEndpoint{named: *niaComponent("network-interface", id), eni: &eni}, ""
	case strings.HasPrefix(id, "igw-"):
		igw, ok := ec2InternetGateways.Get(id)
		if !ok {
			return niaEndpoint{}, "NO_SOURCE_OR_DESTINATION"
		}
		return niaEndpoint{named: *niaComponent("internet-gateway", id), igw: &igw}, ""
	}
	return niaEndpoint{}, "UNSUPPORTED_COMPONENT"
}

// niaPacket is the traffic a path describes: an empty port matches any port.
type niaPacket struct {
	protocol string
	src, dst net.IP
	port     int
	hasPort  bool
}

func niaProtocolNumber(p string) string {
	switch strings.ToLower(p) {
	case "tcp", "6":
		return "6"
	case "udp", "17":
		return "17"
	case "icmp", "1":
		return "1"
	case "-1", "all", "":
		return "-1"
	}
	return p
}

func niaProtocolMatches(ruleProtocol, packetProtocol string) bool {
	rp := niaProtocolNumber(ruleProtocol)
	return rp == "-1" || rp == niaProtocolNumber(packetProtocol)
}

// A nil address stands for any address, as a path to an internet gateway
// without a destination address does: some address in the CIDR is admitted.
func niaCidrContains(cidr string, ip net.IP) bool {
	_, n, err := net.ParseCIDR(cidr)
	return err == nil && (ip == nil || n.Contains(ip))
}

func (p niaPacket) portIn(from, to int) bool {
	return !p.hasPort || (p.port >= from && p.port <= to)
}

// niaPermissionPorts is a permission's port range, nil for every port.
func niaPermissionPorts(perm EC2IpPermission) *EC2AnalysisPortRange {
	if niaProtocolNumber(perm.IpProtocol) == "-1" || (perm.FromPort <= 0 && perm.ToPort <= 0) {
		return nil
	}
	return &EC2AnalysisPortRange{From: perm.FromPort, To: perm.ToPort}
}

// niaSecurityGroupMatch finds the first rule of the interface's security
// groups that admits the packet in the given direction from or to peer.
func niaSecurityGroupMatch(eni EC2NetworkInterface, egress bool, pkt niaPacket, peer net.IP, peerGroups []string) (*EC2AnalysisSecurityGroupRule, []EC2AnalysisComponent, bool) {
	direction := "ingress"
	if egress {
		direction = "egress"
	}
	var groups []EC2AnalysisComponent
	anyRules := false
	for _, gid := range eni.SecurityGroupIds {
		sg, ok := ec2SecurityGroups.Get(gid)
		if !ok {
			continue
		}
		groups = append(groups, *niaComponent("security-group", gid))
		perms := sg.IpPermissions
		if egress {
			perms = sg.IpPermissionsEgress
		}
		anyRules = anyRules || len(perms) > 0
		for _, perm := range perms {
			if !niaProtocolMatches(perm.IpProtocol, pkt.protocol) {
				continue
			}
			ports := niaPermissionPorts(perm)
			if ports != nil && !pkt.portIn(ports.From, ports.To) {
				continue
			}
			rule := &EC2AnalysisSecurityGroupRule{Direction: direction, SecurityGroupId: gid, PortRange: ports, Protocol: perm.IpProtocol}
			for _, rng := range perm.IpRanges {
				if niaCidrContains(rng.CidrIp, peer) {
					rule.Cidr = rng.CidrIp
					return rule, groups, true
				}
			}
			for _, pair := range perm.UserIdGroupPairs {
				for _, pg := range peerGroups {
					if pair.GroupId == pg {
						return rule, groups, true
					}
				}
			}
		}
	}
	return nil, groups, anyRules
}

func niaSubnetNetworkAcl(subnet EC2Subnet) (EC2NetworkAcl, bool) {
	var def EC2NetworkAcl
	found := false
	for _, acl := range ec2NetworkAcls.Filter(func(a EC2NetworkAcl) bool { return a.VpcId == subnet.VpcId }) {
		for _, assoc := range acl.Associations {
			if assoc.SubnetId == subnet.SubnetId {
				return acl, true
			}
		}
		if acl.IsDefault {
			def, found = acl, true
		}
	}
	return def, found
}

// niaAclDecision evaluates the subnet's network ACL in rule-number order;
// the first entry that matches decides.
func niaAclDecision(acl EC2NetworkAcl, egress bool, pkt niaPacket, peer net.IP) *EC2AnalysisAclRule {
	entries := make([]EC2NetworkAclEntry, 0, len(acl.Entries))
	for _, e := range acl.Entries {
		if e.Egress == egress {
			entries = append(entries, e)
		}
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].RuleNumber < entries[j].RuleNumber })
	for _, e := range entries {
		if !niaProtocolMatches(e.Protocol, pkt.protocol) || !niaCidrContains(e.CidrBlock, peer) {
			continue
		}
		var ports *EC2AnalysisPortRange
		if e.HasPortRange && niaProtocolNumber(e.Protocol) != "-1" {
			if !pkt.portIn(e.PortRangeFrom, e.PortRangeTo) {
				continue
			}
			ports = &EC2AnalysisPortRange{From: e.PortRangeFrom, To: e.PortRangeTo}
		}
		return &EC2AnalysisAclRule{Cidr: e.CidrBlock, Egress: egress, PortRange: ports, Protocol: e.Protocol, RuleAction: e.RuleAction, RuleNumber: e.RuleNumber}
	}
	return nil
}

// niaRoute is the route table's most specific active route covering ip; for
// any address, the route that sends traffic toward the destination internet
// gateway, directly or through a NAT gateway.
func niaRoute(rt EC2RouteTable, ip net.IP, gatewayID string) (EC2Route, bool) {
	best, bestLen := EC2Route{}, -1
	for _, route := range rt.Routes {
		if route.State != "" && route.State != "active" {
			continue
		}
		_, n, err := net.ParseCIDR(route.DestinationCidrBlock)
		if err != nil || (ip != nil && !n.Contains(ip)) || (ip == nil && route.GatewayId != gatewayID && route.NatGatewayId == "") {
			continue
		}
		if ones, _ := n.Mask.Size(); ones > bestLen {
			best, bestLen = route, ones
		}
	}
	return best, bestLen >= 0
}

// niaPublicIP is the public address an interface sends to the internet from:
// an Elastic IP address associated with it, else its instance's public IP.
func niaPublicIP(eni EC2NetworkInterface) string {
	for _, eip := range ec2ElasticIPs.List() {
		if eip.NetworkInterfaceId == eni.NetworkInterfaceId || (eni.InstanceId != "" && eip.InstanceId == eni.InstanceId) {
			return eip.PublicIp
		}
	}
	if inst, ok := ec2Instances.Get(eni.InstanceId); ok {
		return inst.PublicIpAddress
	}
	return ""
}

func niaInterfaceAt(vpcID string, ip net.IP) (EC2NetworkInterface, bool) {
	for _, eni := range ec2NetworkInterfaces.Filter(func(e EC2NetworkInterface) bool { return e.VpcId == vpcID }) {
		if net.ParseIP(eni.PrivateIpAddress).Equal(ip) {
			return eni, true
		}
	}
	return EC2NetworkInterface{}, false
}

// niaTrace accumulates a trace's components and the hops the forward path
// took, which its return path retraces.
type niaTrace struct {
	components []EC2PathComponent
	pkt        niaPacket
	src, dst   niaEndpoint
	sameSubnet bool
	pcxID      string
	natgw      *EC2NatGateway
	igwID      string
}

func (t *niaTrace) add(c EC2PathComponent) {
	c.SequenceNumber = len(t.components) + 1
	t.components = append(t.components, c)
}

// niaResult is a finished trace: the path found with its forward components,
// or the explanation of the component that blocks it, or the component the
// simulator cannot trace a packet through, which fails the analysis.
type niaResult struct {
	found       bool
	forward     []EC2PathComponent
	ret         []EC2PathComponent
	explanation *EC2Explanation
	untraced    string
}

func niaBlocked(e EC2Explanation) niaResult { return niaResult{explanation: &e} }

func niaSecurityGroupBlock(eni EC2NetworkInterface, direction string, groups []EC2AnalysisComponent, anyRules bool) niaResult {
	subnet, vpc := niaComponent("subnet", eni.SubnetId), niaComponent("vpc", eni.VpcId)
	nic := niaComponent("network-interface", eni.NetworkInterfaceId)
	if !anyRules && len(groups) > 0 {
		return niaBlocked(EC2Explanation{ExplanationCode: "SG_HAS_NO_RULES", Direction: direction, SecurityGroup: &groups[0], NetworkInterface: nic, Subnet: subnet, Vpc: vpc})
	}
	return niaBlocked(EC2Explanation{ExplanationCode: "ENI_SG_RULES_MISMATCH", Direction: direction, NetworkInterface: nic, SecurityGroups: groups, Subnet: subnet, Vpc: vpc})
}

// niaCrossAcl admits the packet through a subnet's network ACL in one
// direction, toward or from peer, adding the ACL hop to the trace.
func (t *niaTrace) crossAcl(subnetID string, egress bool, pkt niaPacket, peer net.IP) *niaResult {
	subnet, ok := ec2Subnets.Get(subnetID)
	if !ok {
		return nil
	}
	acl, ok := niaSubnetNetworkAcl(subnet)
	if !ok {
		return nil
	}
	subnetComp, vpcComp := niaComponent("subnet", subnetID), niaComponent("vpc", subnet.VpcId)
	aclComp := niaComponent("network-acl", acl.NetworkAclId)
	decision := niaAclDecision(acl, egress, pkt, peer)
	if decision == nil || decision.RuleAction != "allow" {
		direction := "ingress"
		if egress {
			direction = "egress"
		}
		r := niaBlocked(EC2Explanation{ExplanationCode: "SUBNET_ACL_RESTRICTION", Direction: direction, Acl: aclComp, AclRule: decision, Subnet: subnetComp, Vpc: vpcComp})
		return &r
	}
	t.add(EC2PathComponent{Component: *aclComp, Subnet: subnetComp, Vpc: vpcComp, AclRule: decision})
	return nil
}

// route looks up the subnet's route table for the packet, adding the route
// table hop to the trace.
func (t *niaTrace) route(subnetID, vpcID string, dst net.IP, igwID string) (EC2Route, *EC2AnalysisComponent, *niaResult) {
	rt, _ := ec2SubnetRouteTable(subnetID)
	rtComp := niaComponent("route-table", rt.RouteTableId)
	subnetComp, vpcComp := niaComponent("subnet", subnetID), niaComponent("vpc", vpcID)
	route, ok := niaRoute(rt, dst, igwID)
	if !ok {
		r := niaBlocked(EC2Explanation{ExplanationCode: "NO_ROUTE_TO_DESTINATION", RouteTable: rtComp, Subnet: subnetComp, Vpc: vpcComp})
		return route, rtComp, &r
	}
	t.add(EC2PathComponent{Component: *rtComp, Subnet: subnetComp, Vpc: vpcComp, RouteTableRoute: &route})
	return route, rtComp, nil
}

// internet carries the packet out through the internet gateway the route
// names, from the public address publicIP.
func (t *niaTrace) internet(route EC2Route, rtComp *EC2AnalysisComponent, vpcID, publicIP string, nic *EC2AnalysisComponent, dst niaEndpoint) niaResult {
	vpcComp := niaComponent("vpc", vpcID)
	igwComp := niaComponent("internet-gateway", route.GatewayId)
	if dst.eni != nil || (dst.igw != nil && dst.igw.InternetGatewayId != route.GatewayId) {
		return niaBlocked(EC2Explanation{ExplanationCode: "NO_ROUTE_TO_DESTINATION", RouteTable: rtComp, Vpc: vpcComp})
	}
	igw, ok := ec2InternetGateways.Get(route.GatewayId)
	if !ok || !niaAttachedTo(igw, vpcID) {
		return niaBlocked(EC2Explanation{ExplanationCode: "BAD_STATE_ROUTE", RouteTable: rtComp, InternetGateway: igwComp, Vpc: vpcComp})
	}
	if publicIP == "" {
		return niaBlocked(EC2Explanation{ExplanationCode: "IGW_PUBLIC_IP_ASSOCIATION_FOR_EGRESS", InternetGateway: igwComp, Component: nic, Vpc: vpcComp})
	}
	t.add(EC2PathComponent{Component: *igwComp, Vpc: vpcComp})
	t.igwID = route.GatewayId
	return niaResult{found: true, forward: t.components}
}

// niaAnalyze traces the path from its source network interface: out through
// the source's security groups and subnet network ACL, along the subnet's
// route table (and a NAT gateway's, when the route names one), then in
// through the destination's network ACL and security groups, or out through
// an internet gateway.
func (t *niaTrace) forward(path EC2NetworkInsightsPath) niaResult {
	src, code := niaResolve(path.Source)
	if code == "UNSUPPORTED_COMPONENT" {
		return niaResult{untraced: niaResourceID(path.Source)}
	}
	if code != "" {
		return niaBlocked(EC2Explanation{ExplanationCode: code, Component: &EC2AnalysisComponent{Id: niaResourceID(path.Source)}})
	}
	if src.eni == nil {
		return niaResult{untraced: src.named.Id}
	}
	var dst niaEndpoint
	if path.Destination != "" {
		dst, code = niaResolve(path.Destination)
		if code == "UNSUPPORTED_COMPONENT" {
			return niaResult{untraced: niaResourceID(path.Destination)}
		}
		if code != "" {
			return niaBlocked(EC2Explanation{ExplanationCode: code, Component: &EC2AnalysisComponent{Id: niaResourceID(path.Destination)}})
		}
	}
	srcENI := *src.eni
	pkt := niaPacket{protocol: path.Protocol, port: int(path.DestinationPort), hasPort: path.HasDestinationPort}
	pkt.src = net.ParseIP(srcENI.PrivateIpAddress)
	if path.SourceIp != "" {
		pkt.src = net.ParseIP(path.SourceIp)
	}
	switch {
	case path.DestinationIp != "":
		pkt.dst = net.ParseIP(path.DestinationIp)
	case dst.eni != nil:
		pkt.dst = net.ParseIP(dst.eni.PrivateIpAddress)
	}
	if dst.eni == nil && dst.igw == nil {
		if pkt.dst == nil {
			return niaBlocked(EC2Explanation{ExplanationCode: "NO_PATH"})
		}
		if eni, ok := niaInterfaceAt(srcENI.VpcId, pkt.dst); ok {
			dst = niaEndpoint{named: *niaComponent("network-interface", eni.NetworkInterfaceId), eni: &eni}
		}
	}
	var dstGroups []string
	var igwID string
	if dst.eni != nil {
		dstGroups = dst.eni.SecurityGroupIds
	}
	if dst.igw != nil {
		igwID = dst.igw.InternetGatewayId
	}

	t.pkt, t.src, t.dst = pkt, src, dst
	rule, groups, anyRules := niaSecurityGroupMatch(srcENI, true, pkt, pkt.dst, dstGroups)
	if rule == nil {
		return niaSecurityGroupBlock(srcENI, "egress", groups, anyRules)
	}
	t.add(EC2PathComponent{Component: src.named, Subnet: niaComponent("subnet", srcENI.SubnetId), Vpc: niaComponent("vpc", srcENI.VpcId), SecurityGroupRule: rule})

	sameSubnet := dst.eni != nil && dst.eni.SubnetId == srcENI.SubnetId
	t.sameSubnet = sameSubnet
	if !sameSubnet {
		if r := t.crossAcl(srcENI.SubnetId, true, pkt, pkt.dst); r != nil {
			return *r
		}
	}
	route, rtComp, blocked := t.route(srcENI.SubnetId, srcENI.VpcId, pkt.dst, igwID)
	if blocked != nil {
		return *blocked
	}

	switch {
	case route.GatewayId == "local":
		if dst.eni == nil || dst.eni.VpcId != srcENI.VpcId {
			return niaBlocked(EC2Explanation{ExplanationCode: "NO_ROUTE_TO_DESTINATION", RouteTable: rtComp, Vpc: niaComponent("vpc", srcENI.VpcId)})
		}
	case strings.HasPrefix(route.GatewayId, "igw-"):
		return t.internet(route, rtComp, srcENI.VpcId, niaPublicIP(srcENI), niaComponent("network-interface", srcENI.NetworkInterfaceId), dst)
	case route.NatGatewayId != "":
		return t.natGateway(route, rtComp, srcENI, pkt, dst, igwID)
	case route.VpcPeeringConnectionId != "":
		pcxComp := niaComponent("vpc-peering-connection", route.VpcPeeringConnectionId)
		pcx, ok := ec2VpcPeerings.Get(route.VpcPeeringConnectionId)
		if !ok || pcx.StatusCode != "active" {
			return niaBlocked(EC2Explanation{ExplanationCode: "BAD_STATE_ROUTE", RouteTable: rtComp, VpcPeeringConnection: pcxComp, Vpc: niaComponent("vpc", srcENI.VpcId)})
		}
		peerVpc := pcx.AccepterVpcId
		if peerVpc == srcENI.VpcId {
			peerVpc = pcx.RequesterVpcId
		}
		if dst.eni == nil || dst.eni.VpcId != peerVpc {
			return niaBlocked(EC2Explanation{ExplanationCode: "NO_ROUTE_TO_DESTINATION", RouteTable: rtComp, VpcPeeringConnection: pcxComp, Vpc: niaComponent("vpc", srcENI.VpcId)})
		}
		t.add(EC2PathComponent{Component: *pcxComp})
		t.pcxID = pcx.VpcPeeringConnectionId
	default:
		return niaResult{untraced: niaRouteTarget(route)}
	}

	dstENI := *dst.eni
	if !sameSubnet {
		if r := t.crossAcl(dstENI.SubnetId, false, pkt, pkt.src); r != nil {
			return *r
		}
	}
	rule, groups, anyRules = niaSecurityGroupMatch(dstENI, false, pkt, pkt.src, srcENI.SecurityGroupIds)
	if rule == nil {
		return niaSecurityGroupBlock(dstENI, "ingress", groups, anyRules)
	}
	t.add(EC2PathComponent{Component: dst.named, Subnet: niaComponent("subnet", dstENI.SubnetId), Vpc: niaComponent("vpc", dstENI.VpcId), SecurityGroupRule: rule})
	return niaResult{found: true, forward: t.components}
}

// natGateway carries the packet through a public NAT gateway in its own
// subnet: in through that subnet's network ACL, then along its route table to
// the internet gateway from the NAT gateway's public address.
func (t *niaTrace) natGateway(route EC2Route, rtComp *EC2AnalysisComponent, srcENI EC2NetworkInterface, pkt niaPacket, dst niaEndpoint, igwID string) niaResult {
	natComp := niaComponent("natgateway", route.NatGatewayId)
	natgw, ok := ec2NatGateways.Get(route.NatGatewayId)
	if !ok || natgw.State != "available" {
		return niaBlocked(EC2Explanation{ExplanationCode: "BAD_STATE_ROUTE", RouteTable: rtComp, NatGateway: natComp, Vpc: niaComponent("vpc", srcENI.VpcId)})
	}
	if natgw.SubnetId == "" || natgw.ConnectivityType == "private" || len(natgw.NatGatewayAddresses) == 0 {
		return niaResult{untraced: natgw.NatGatewayId}
	}
	if natgw.SubnetId != srcENI.SubnetId {
		if r := t.crossAcl(natgw.SubnetId, false, pkt, pkt.src); r != nil {
			return *r
		}
	}
	t.add(EC2PathComponent{Component: *natComp, Subnet: niaComponent("subnet", natgw.SubnetId), Vpc: niaComponent("vpc", natgw.VpcId)})
	t.natgw = &natgw
	if r := t.crossAcl(natgw.SubnetId, true, pkt, pkt.dst); r != nil {
		return *r
	}
	next, natRT, blocked := t.route(natgw.SubnetId, natgw.VpcId, pkt.dst, igwID)
	if blocked != nil {
		return *blocked
	}
	if !strings.HasPrefix(next.GatewayId, "igw-") {
		return niaBlocked(EC2Explanation{ExplanationCode: "NO_ROUTE_TO_DESTINATION", RouteTable: natRT, NatGateway: natComp, Vpc: niaComponent("vpc", natgw.VpcId)})
	}
	return t.internet(next, natRT, natgw.VpcId, natgw.NatGatewayAddresses[0].PublicIp, natComp, dst)
}

func niaAttachedTo(igw EC2InternetGateway, vpcID string) bool {
	for _, a := range igw.Attachments {
		if a.VpcId == vpcID && (a.State == "available" || a.State == "attached") {
			return true
		}
	}
	return false
}

func niaRouteTarget(route EC2Route) string {
	for _, id := range []string{route.NatGatewayId, route.TransitGatewayId, route.NetworkInterfaceId, route.InstanceId,
		route.VpcEndpointId, route.EgressOnlyInternetGatewayId, route.LocalGatewayId, route.CarrierGatewayId, route.GatewayId, route.CoreNetworkArn} {
		if id != "" {
			return id
		}
	}
	return ""
}

func niaComponentXML(name string, c *EC2AnalysisComponent) string {
	if c == nil {
		return ""
	}
	s := "<" + name + "><id>" + c.Id + "</id>"
	if c.Arn != "" {
		s += "<arn>" + c.Arn + "</arn>"
	}
	return s + "</" + name + ">"
}

func niaPortRangeXML(name string, p *EC2AnalysisPortRange) string {
	if p == nil {
		return ""
	}
	return fmt.Sprintf("<%s><from>%d</from><to>%d</to></%s>", name, p.From, p.To, name)
}

func niaAclRuleXML(r *EC2AnalysisAclRule) string {
	if r == nil {
		return ""
	}
	return "<aclRule><cidr>" + r.Cidr + "</cidr><egress>" + strconv.FormatBool(r.Egress) + "</egress>" +
		niaPortRangeXML("portRange", r.PortRange) + "<protocol>" + r.Protocol + "</protocol><ruleAction>" + r.RuleAction +
		"</ruleAction><ruleNumber>" + strconv.Itoa(r.RuleNumber) + "</ruleNumber></aclRule>"
}

func niaSecurityGroupRuleXML(r *EC2AnalysisSecurityGroupRule) string {
	if r == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString("<securityGroupRule>")
	if r.Cidr != "" {
		b.WriteString("<cidr>" + r.Cidr + "</cidr>")
	}
	b.WriteString("<direction>" + r.Direction + "</direction><securityGroupId>" + r.SecurityGroupId + "</securityGroupId>")
	b.WriteString(niaPortRangeXML("portRange", r.PortRange))
	b.WriteString("<protocol>" + r.Protocol + "</protocol></securityGroupRule>")
	return b.String()
}

func niaRouteXML(r *EC2Route) string {
	if r == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString("<routeTableRoute><destinationCidr>" + r.DestinationCidrBlock + "</destinationCidr>")
	for _, f := range []struct{ name, v string }{
		{"egressOnlyInternetGatewayId", r.EgressOnlyInternetGatewayId}, {"gatewayId", r.GatewayId},
		{"instanceId", r.InstanceId}, {"natGatewayId", r.NatGatewayId}, {"networkInterfaceId", r.NetworkInterfaceId},
		{"origin", r.Origin}, {"transitGatewayId", r.TransitGatewayId}, {"vpcPeeringConnectionId", r.VpcPeeringConnectionId},
		{"state", r.State},
	} {
		if f.v != "" {
			b.WriteString("<" + f.name + ">" + f.v + "</" + f.name + ">")
		}
	}
	b.WriteString("</routeTableRoute>")
	return b.String()
}

func niaPathComponentsXML(name string, cs []EC2PathComponent) string {
	if len(cs) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("<" + name + ">")
	for _, c := range cs {
		comp := c.Component
		fmt.Fprintf(&b, "<item><sequenceNumber>%d</sequenceNumber>%s%s%s%s%s%s</item>", c.SequenceNumber,
			niaAclRuleXML(c.AclRule), niaComponentXML("component", &comp), niaRouteXML(c.RouteTableRoute),
			niaSecurityGroupRuleXML(c.SecurityGroupRule), niaComponentXML("subnet", c.Subnet), niaComponentXML("vpc", c.Vpc))
	}
	b.WriteString("</" + name + ">")
	return b.String()
}

func niaExplanationsXML(es []EC2Explanation) string {
	if len(es) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("<explanationSet>")
	for _, e := range es {
		b.WriteString("<item>")
		b.WriteString(niaComponentXML("acl", e.Acl))
		b.WriteString(niaAclRuleXML(e.AclRule))
		b.WriteString(niaComponentXML("component", e.Component))
		if e.Direction != "" {
			b.WriteString("<direction>" + e.Direction + "</direction>")
		}
		b.WriteString("<explanationCode>" + e.ExplanationCode + "</explanationCode>")
		b.WriteString(niaComponentXML("internetGateway", e.InternetGateway))
		b.WriteString(niaComponentXML("natGateway", e.NatGateway))
		b.WriteString(niaComponentXML("networkInterface", e.NetworkInterface))
		b.WriteString(niaComponentXML("vpcPeeringConnection", e.VpcPeeringConnection))
		b.WriteString(niaComponentXML("routeTable", e.RouteTable))
		b.WriteString(niaComponentXML("securityGroup", e.SecurityGroup))
		if len(e.SecurityGroups) > 0 {
			b.WriteString("<securityGroupSet>")
			for _, g := range e.SecurityGroups {
				g := g
				b.WriteString(niaComponentXML("item", &g))
			}
			b.WriteString("</securityGroupSet>")
		}
		b.WriteString(niaComponentXML("subnet", e.Subnet))
		b.WriteString(niaComponentXML("vpc", e.Vpc))
		b.WriteString("</item>")
	}
	b.WriteString("</explanationSet>")
	return b.String()
}
