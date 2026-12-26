package main

import (
	"encoding/xml"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
)

// Gateway endpoints are available at once. An interface endpoint to a locally
// registered PrivateLink service waits pending-acceptance in both views.
type EC2VpcEndpoint struct {
	VpcEndpointId       string
	VpcEndpointType     string
	VpcId               string
	ServiceName         string
	State               string
	PolicyDocument      string
	RouteTableIds       []string
	SubnetIds           []string
	SecurityGroupIds    []string
	PrivateDnsEnabled   bool
	RequesterManaged    bool
	IpAddressType       string
	DnsOptions          EC2VpcEndpointDnsOptions
	NetworkInterfaceIds []string
	DnsEntries          []EC2DnsEntry
	// DnsLabel is the first label of the endpoint's Regional DNS name,
	// <endpoint-id>-<suffix>; its zonal names add the Availability Zone.
	DnsLabel               string
	DnsHostedZoneId        string
	PrivateDnsHostedZoneId string
	OwnerId                string
	CreationTimestamp      string
	PayerResponsibilities  []EC2PayerResponsibilityEntry
	Tags                   []EC2Tag
}

type EC2PayerResponsibilityEntry struct {
	Scope                   string
	PayerResponsibilityType string
}

type EC2DnsEntry struct {
	DnsName      string
	HostedZoneId string
}

func handleCreateVpcEndpoint(w http.ResponseWriter, r *http.Request) {
	serviceName := r.FormValue("ServiceName")
	if serviceName == "" {
		ec2ErrorXML(w, "MissingParameter", "The request must contain the parameter ServiceName", http.StatusBadRequest)
		return
	}
	vpcId := r.FormValue("VpcId")
	if vpcId == "" {
		ec2ErrorXML(w, "MissingParameter", "The request must contain the parameter VpcId", http.StatusBadRequest)
		return
	}
	if _, ok := ec2Vpcs.Get(vpcId); !ok {
		ec2ErrorXML(w, "InvalidVpcID.NotFound", fmt.Sprintf("The vpc ID %q does not exist", vpcId), http.StatusBadRequest)
		return
	}

	endpointType := r.FormValue("VpcEndpointType")
	if endpointType == "" {
		// VpcEndpointType defaults to Gateway.
		endpointType = "Gateway"
	}

	id := ec2ID("vpce")
	subnetIds := ec2ParamList(r, "SubnetId")
	ipRequest := ec2ReadEndpointIPRequest(r)
	for _, cfg := range ipRequest.SubnetConfigurations {
		if cfg.SubnetId != "" && !slices.Contains(subnetIds, cfg.SubnetId) {
			subnetIds = append(subnetIds, cfg.SubnetId)
		}
	}
	routeTableIds := ec2ParamList(r, "RouteTableId")
	sgIds := ec2ParamList(r, "SecurityGroupId")
	if endpointType == "Interface" && len(sgIds) == 0 {
		// An interface endpoint named no group joins the VPC's default group.
		sgIds = ec2DefaultSecurityGroupIDs(vpcId)
	}
	var endpointService *EC2VpcEndpointServiceConfiguration
	for _, cfg := range ec2VpcEndpointServices.List() {
		if cfg.ServiceName == serviceName {
			matched := cfg
			endpointService = &matched
			break
		}
	}

	ep := EC2VpcEndpoint{
		VpcEndpointId:     id,
		VpcEndpointType:   endpointType,
		VpcId:             vpcId,
		ServiceName:       serviceName,
		PolicyDocument:    ec2EndpointPolicyOrDefault(endpointType, serviceName, r.FormValue("PolicyDocument")),
		RouteTableIds:     routeTableIds,
		SubnetIds:         subnetIds,
		SecurityGroupIds:  sgIds,
		PrivateDnsEnabled: r.FormValue("PrivateDnsEnabled") == "true",
		RequesterManaged:  false,
		IpAddressType:     ipRequest.IpAddressType,
		DnsOptions:        EC2VpcEndpointDnsOptions{DnsRecordIpType: ipRequest.DnsRecordIpType},
		OwnerId:           ec2Owner(),
		CreationTimestamp: time.Now().UTC().Format(time.RFC3339),
		PayerResponsibilities: []EC2PayerResponsibilityEntry{{
			Scope:                   "vpc-endpoint-charges",
			PayerResponsibilityType: "vpc-endpoint-account",
		}},
		Tags: parseTags(r),
	}

	// Interface endpoints get a network interface with an address in each
	// subnet and a DNS entry; gateway endpoints, programmed into route tables,
	// get neither. A Gateway Load Balancer endpoint's address is the next hop
	// a route naming the endpoint goes to.
	if ipRequest.PrivateDnsOnly != nil {
		ep.DnsOptions.PrivateDnsOnlyForInboundResolverEndpoint = *ipRequest.PrivateDnsOnly
	}
	if err := ec2CheckPrivateDNSOnly(ep); err != nil {
		ec2ErrorXML(w, "InvalidParameter", err.Error(), http.StatusBadRequest)
		return
	}
	if endpointType == "Interface" || endpointType == "GatewayLoadBalancer" {
		interfaceType := "vpc_endpoint"
		if endpointType == "GatewayLoadBalancer" {
			interfaceType = elbv2EndpointInterfaceType
		}
		for _, subnetID := range subnetIds {
			if subnet, ok := ec2Subnets.Get(subnetID); !ok || subnet.VpcId != vpcId {
				ec2ErrorXML(w, "InvalidSubnetID.NotFound", fmt.Sprintf("The subnet ID '%s' does not exist", subnetID), http.StatusBadRequest)
				return
			}
		}
		if ep.IpAddressType == "" {
			ep.IpAddressType = "ipv4"
		}
		if err := ec2CheckEndpointIPAddressType(serviceName, ep.IpAddressType, subnetIds); err != nil {
			ec2ErrorXML(w, "InvalidParameter", err.Error(), http.StatusBadRequest)
			return
		}
		if endpointType == "Interface" {
			if ep.DnsOptions.DnsRecordIpType == "" {
				ep.DnsOptions.DnsRecordIpType = ep.IpAddressType
			}
			if err := ec2CheckEndpointDNSRecordType(ep.IpAddressType, ep.DnsOptions.DnsRecordIpType); err != nil {
				ec2ErrorXML(w, "InvalidParameter", err.Error(), http.StatusBadRequest)
				return
			}
		}
		for _, subnetID := range subnetIds {
			cfg, _ := ec2EndpointSubnetConfiguration(ipRequest.SubnetConfigurations, subnetID)
			eni, err := ec2CreateEndpointInterface(id, subnetID, interfaceType, ep.IpAddressType, cfg, sgIds)
			if err != nil {
				ec2RemoveEndpointInterfaces(ep)
				ec2ErrorXML(w, "InvalidParameterValue", err.Error(), http.StatusBadRequest)
				return
			}
			ep.NetworkInterfaceIds = append(ep.NetworkInterfaceIds, eni.NetworkInterfaceId)
		}
		ep.DnsLabel = id + "-" + sim.NewUUID()[:8]
		ep.DnsHostedZoneId = "Z" + strings.ToUpper(sim.NewUUID()[:13])
		ep.PrivateDnsHostedZoneId = "Z" + strings.ToUpper(sim.NewUUID()[:20])
		ep.DnsEntries = ec2EndpointDNSEntries(ep)
	}

	ep.State = ec2EndpointReadyState(ep)
	if endpointService != nil && endpointService.AcceptanceRequired {
		ep.State = "PendingAcceptance"
	}
	state := ep.State
	ec2VpcEndpoints.Put(id, ep)
	elbv2RequestGatewayReconcile()
	ec2RequestEndpointNodeReconcile()
	if endpointService != nil {
		connectionID := ec2ID("vpce-conn")
		ec2VpcEndpointConns.Put(connectionID, EC2VpcEndpointConnection{
			VpcEndpointConnectionId: connectionID,
			ServiceId:               endpointService.ServiceId,
			VpcEndpointId:           id,
			VpcEndpointOwner:        ec2Owner(),
			VpcEndpointState:        state,
			IpAddressType:           ep.IpAddressType,
			VpcEndpointRegion:       awsRegion(),
			CreationTimestamp:       ep.CreationTimestamp,
			PayerResponsibilities:   append([]EC2PayerResponsibilityEntry(nil), ep.PayerResponsibilities...),
			Tags:                    append([]EC2Tag(nil), ep.Tags...),
		})
	}

	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<CreateVpcEndpointResponse %s>
  <requestId>%s</requestId>
  <vpcEndpoint>%s</vpcEndpoint>
</CreateVpcEndpointResponse>`, ec2Xmlns(), sim.NewUUID(), vpcEndpointFieldsXML(ep))
}

func handleDescribeVpcEndpoints(w http.ResponseWriter, r *http.Request) {
	eps, ok := ec2NamedOrMatching(w, r, ec2VpcEndpoints, "VpcEndpointId", "InvalidVpcEndpointId.NotFound",
		"The Vpc Endpoint Id %q does not exist", ec2VpcEndpointMatchesFilters)
	if !ok {
		return
	}

	var items strings.Builder
	for _, ep := range eps {
		items.WriteString("<item>" + vpcEndpointFieldsXML(ep) + "</item>")
	}

	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<DescribeVpcEndpointsResponse %s>
  <requestId>%s</requestId>
  <vpcEndpointSet>%s</vpcEndpointSet>
</DescribeVpcEndpointsResponse>`, ec2Xmlns(), sim.NewUUID(), items.String())
}

func handleDeleteVpcEndpoints(w http.ResponseWriter, r *http.Request) {
	ids := ec2ParamList(r, "VpcEndpointId")
	var unsuccessful strings.Builder
	for _, id := range ids {
		if _, ok := ec2VpcEndpoints.Get(id); !ok {
			// An unknown id goes in the unsuccessful set, never a top-level error.
			fmt.Fprintf(&unsuccessful, `<item><resourceId>%s</resourceId><error><code>InvalidVpcEndpointId.NotFound</code><message>The Vpc Endpoint Id %s does not exist</message></error></item>`, id, id)
			continue
		}
		if ep, ok := ec2VpcEndpoints.Get(id); ok {
			ec2RemoveEndpointInterfaces(ep)
		}
		ec2VpcEndpoints.Delete(id)
		elbv2RequestGatewayReconcile()
		ec2RequestEndpointNodeReconcile()
		for _, connection := range ec2VpcEndpointConns.List() {
			if connection.VpcEndpointId == id {
				ec2VpcEndpointConns.Delete(connection.VpcEndpointConnectionId)
			}
		}
	}

	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<DeleteVpcEndpointsResponse %s>
  <requestId>%s</requestId>
  <unsuccessful>%s</unsuccessful>
</DeleteVpcEndpointsResponse>`, ec2Xmlns(), sim.NewUUID(), unsuccessful.String())
}

// AWS attaches a full-access policy to an endpoint of an AWS service created
// without one, and reads it back in a different form for each endpoint type.
const (
	ec2GatewayEndpointDefaultPolicy   = `{"Version":"2008-10-17","Statement":[{"Effect":"Allow","Principal":"*","Action":"*","Resource":"*"}]}`
	ec2InterfaceEndpointDefaultPolicy = "{\n  \"Statement\": [\n    {\n      \"Action\": \"*\", \n      \"Effect\": \"Allow\", \n      \"Principal\": \"*\", \n      \"Resource\": \"*\"\n    }\n  ]\n}"
)

// ec2EndpointPolicyOrDefault is the policy an endpoint holds: the one it was
// given, else the default for a gateway or interface endpoint of an AWS
// service. A Gateway Load Balancer endpoint and an endpoint of another
// account's endpoint service take no policy.
func ec2EndpointPolicyOrDefault(endpointType, serviceName, policy string) string {
	if policy != "" || !strings.HasPrefix(serviceName, "com.amazonaws.") {
		return policy
	}
	switch endpointType {
	case "Gateway":
		return ec2GatewayEndpointDefaultPolicy
	case "Interface":
		return ec2InterfaceEndpointDefaultPolicy
	}
	return policy
}

// The xmlNames of ec2.smithy.json#VpcEndpoint.
func vpcEndpointFieldsXML(ep EC2VpcEndpoint) string {
	var b strings.Builder
	fmt.Fprintf(&b, "<vpcEndpointId>%s</vpcEndpointId>", ep.VpcEndpointId)
	fmt.Fprintf(&b, "<vpcEndpointType>%s</vpcEndpointType>", ep.VpcEndpointType)
	fmt.Fprintf(&b, "<vpcId>%s</vpcId>", ep.VpcId)
	fmt.Fprintf(&b, "<serviceName>%s</serviceName>", ep.ServiceName)
	fmt.Fprintf(&b, "<state>%s</state>", ec2EndpointWireState(ep.VpcEndpointType, ep.State))
	if ep.PolicyDocument != "" {
		fmt.Fprintf(&b, "<policyDocument>%s</policyDocument>", vpceXMLEscape(ep.PolicyDocument))
	}
	b.WriteString(vpceIDSetXML("routeTableIdSet", ep.RouteTableIds))
	b.WriteString(vpceIDSetXML("subnetIdSet", ep.SubnetIds))
	b.WriteString(vpceGroupSetXML(ep.SecurityGroupIds))
	if ep.IpAddressType != "" {
		fmt.Fprintf(&b, "<ipAddressType>%s</ipAddressType>", ep.IpAddressType)
	}
	b.WriteString(vpceDnsOptionsXML(ep))
	fmt.Fprintf(&b, "<privateDnsEnabled>%t</privateDnsEnabled>", ep.PrivateDnsEnabled)
	fmt.Fprintf(&b, "<requesterManaged>%t</requesterManaged>", ep.RequesterManaged)
	b.WriteString(vpceIDSetXML("networkInterfaceIdSet", ep.NetworkInterfaceIds))
	b.WriteString(vpceDnsEntrySetXML(ep.DnsEntries))
	fmt.Fprintf(&b, "<creationTimestamp>%s</creationTimestamp>", ep.CreationTimestamp)
	b.WriteString(vpcePayerResponsibilitiesXML(ep.PayerResponsibilities))
	b.WriteString(writeTagSetXML(ep.Tags))
	fmt.Fprintf(&b, "<ownerId>%s</ownerId>", ep.OwnerId)
	return b.String()
}

func vpcePayerResponsibilitiesXML(entries []EC2PayerResponsibilityEntry) string {
	var b strings.Builder
	b.WriteString("<payerResponsibilitySet>")
	for _, entry := range entries {
		fmt.Fprintf(&b, "<item><scope>%s</scope><payerResponsibilityType>%s</payerResponsibilityType></item>",
			entry.Scope, entry.PayerResponsibilityType)
	}
	b.WriteString("</payerResponsibilitySet>")
	return b.String()
}

func vpceIDSetXML(elem string, ids []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "<%s>", elem)
	for _, id := range ids {
		fmt.Fprintf(&b, "<item>%s</item>", id)
	}
	fmt.Fprintf(&b, "</%s>", elem)
	return b.String()
}

func vpceGroupSetXML(sgIds []string) string {
	var b strings.Builder
	b.WriteString("<groupSet>")
	for _, id := range sgIds {
		name := id
		if sg, ok := ec2SecurityGroups.Get(id); ok {
			name = sg.GroupName
		}
		fmt.Fprintf(&b, "<item><groupId>%s</groupId><groupName>%s</groupName></item>", id, name)
	}
	b.WriteString("</groupSet>")
	return b.String()
}

func vpceDnsEntrySetXML(entries []EC2DnsEntry) string {
	var b strings.Builder
	b.WriteString("<dnsEntrySet>")
	for _, e := range entries {
		fmt.Fprintf(&b, "<item><dnsName>%s</dnsName><hostedZoneId>%s</hostedZoneId></item>", e.DnsName, e.HostedZoneId)
	}
	b.WriteString("</dnsEntrySet>")
	return b.String()
}

// ec2EndpointWireState spells a state as the service sends it. The AWS CLI's
// examples and the vpc-endpoint-state filter's values show gateway, interface
// and Gateway Load Balancer endpoints in lower camel case (available,
// pendingAcceptance), resource and service network endpoints as the model's
// State enum spells it (Pending).
func ec2EndpointWireState(endpointType, state string) string {
	if state == "" || endpointType == "Resource" || endpointType == "ServiceNetwork" {
		return state
	}
	return strings.ToLower(state[:1]) + state[1:]
}

func ec2VpcEndpointMatchesFilters(ep EC2VpcEndpoint, filters map[string][]string) bool {
	return ec2MatchFieldFilters(filters, map[string]string{
		"vpc-endpoint-id":    ep.VpcEndpointId,
		"vpc-id":             ep.VpcId,
		"service-name":       ep.ServiceName,
		"vpc-endpoint-state": ec2EndpointWireState(ep.VpcEndpointType, ep.State),
		"vpc-endpoint-type":  ep.VpcEndpointType,
	}, ep.Tags)
}

// The policy document is the only field that can carry XML-special
// characters.
func vpceXMLEscape(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func ec2RemoveEndpointInterfaces(ep EC2VpcEndpoint) {
	for _, id := range ep.NetworkInterfaceIds {
		ec2NetworkInterfaces.Delete(id)
	}
}

// ec2EndpointDNSEntries lists an interface endpoint's DNS names as
// DescribeVpcEndpoints reports them: the Regional name, a zonal name in each
// of its subnets' Availability Zones, both in the endpoint's public hosted
// zone, and, with private DNS, the service's own name from the hidden private
// hosted zone.
func ec2EndpointDNSEntries(ep EC2VpcEndpoint) []EC2DnsEntry {
	serviceID, publicName := ec2EndpointServiceDNS(ep.ServiceName)
	domain := "." + serviceID + "." + awsRegion() + ".vpce.amazonaws.com"
	entries := []EC2DnsEntry{{DnsName: ep.DnsLabel + domain, HostedZoneId: ep.DnsHostedZoneId}}
	var zones []string
	for _, subnetID := range ep.SubnetIds {
		if subnet, ok := ec2Subnets.Get(subnetID); ok && !slices.Contains(zones, subnet.AvailabilityZone) {
			zones = append(zones, subnet.AvailabilityZone)
		}
	}
	for _, zone := range zones {
		entries = append(entries, EC2DnsEntry{DnsName: ep.DnsLabel + "-" + zone + domain, HostedZoneId: ep.DnsHostedZoneId})
	}
	if ep.PrivateDnsEnabled && publicName != "" {
		entries = append(entries, EC2DnsEntry{DnsName: publicName, HostedZoneId: ep.PrivateDnsHostedZoneId})
		// An API's default name sits under the service's: execute-api has a
		// second private DNS name, its wildcard.
		if serviceID == "execute-api" {
			entries = append(entries, EC2DnsEntry{DnsName: "*." + publicName, HostedZoneId: ep.PrivateDnsHostedZoneId})
		}
	}
	return entries
}

// ec2EndpointServiceDNS splits an endpoint's service name into the service
// ID its endpoint DNS names carry and the public name private DNS answers
// for: com.amazonaws.<region>.<service-code> names an AWS service, whose
// public endpoint is <service-code>.<region>.amazonaws.com;
// com.amazonaws.vpce.<region>.<vpce-svc-id> names an endpoint service, whose
// private DNS name is the one its provider configured.
func ec2EndpointServiceDNS(serviceName string) (serviceID, publicName string) {
	if rest, ok := strings.CutPrefix(serviceName, "com.amazonaws.vpce."+awsRegion()+"."); ok {
		for _, cfg := range ec2VpcEndpointServices.List() {
			if cfg.ServiceName == serviceName {
				return rest, cfg.PrivateDnsName
			}
		}
		return rest, ""
	}
	if code, ok := strings.CutPrefix(serviceName, "com.amazonaws."+awsRegion()+"."); ok {
		// A service named in several labels is addressed with them reversed:
		// com.amazonaws.<region>.ecr.api answers at api.ecr.<region>.
		labels := strings.Split(code, ".")
		slices.Reverse(labels)
		id := strings.Join(labels, ".")
		return id, id + "." + awsRegion() + ".amazonaws.com"
	}
	return serviceName, ""
}

var ec2EndpointsByDNSLabel sim.GenerationIndex[EC2VpcEndpoint]

// ec2EndpointByDNSLabel returns the interface endpoint one of whose Regional
// or zonal DNS names has label as its first label.
func ec2EndpointByDNSLabel(label string) (EC2VpcEndpoint, bool) {
	return ec2EndpointsByDNSLabel.Lookup(ec2VpcEndpoints, label, func(ep EC2VpcEndpoint) []string {
		var labels []string
		for _, entry := range ep.DnsEntries {
			if first, rest, ok := strings.Cut(entry.DnsName, "."); ok && strings.HasSuffix(rest, ".vpce.amazonaws.com") {
				labels = append(labels, first)
			}
		}
		return labels
	})
}
