package main

import (
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/ipam"
)

func handleCreateInternetGateway(w http.ResponseWriter, r *http.Request) {
	tags := parseTags(r)
	id := ec2ID("igw")

	igw := EC2InternetGateway{
		InternetGatewayId: id,
		Tags:              tags,
		OwnerId:           ec2Owner(),
	}
	ec2InternetGateways.Put(id, igw)

	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<CreateInternetGatewayResponse %s>
  <requestId>%s</requestId>
  <internetGateway>
    <internetGatewayId>%s</internetGatewayId>
    <attachmentSet/>
    <ownerId>%s</ownerId>
    %s
  </internetGateway>
</CreateInternetGatewayResponse>`, ec2Xmlns(), sim.NewUUID(), id, ec2Owner(), writeTagSetXML(tags))
}

func handleAttachInternetGateway(w http.ResponseWriter, r *http.Request) {
	igwId := r.FormValue("InternetGatewayId")
	vpcId := r.FormValue("VpcId")

	ec2InternetGateways.Update(igwId, func(igw *EC2InternetGateway) {
		igw.Attachments = append(igw.Attachments, EC2IGWAttachment{VpcId: vpcId, State: "available"})
	})

	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<AttachInternetGatewayResponse %s>
  <requestId>%s</requestId><return>true</return>
</AttachInternetGatewayResponse>`, ec2Xmlns(), sim.NewUUID())
}

func handleDetachInternetGateway(w http.ResponseWriter, r *http.Request) {
	igwId := r.FormValue("InternetGatewayId")
	vpcId := r.FormValue("VpcId")

	ec2InternetGateways.Update(igwId, func(igw *EC2InternetGateway) {
		var filtered []EC2IGWAttachment
		for _, a := range igw.Attachments {
			if a.VpcId != vpcId {
				filtered = append(filtered, a)
			}
		}
		igw.Attachments = filtered
	})

	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<DetachInternetGatewayResponse %s>
  <requestId>%s</requestId><return>true</return>
</DetachInternetGatewayResponse>`, ec2Xmlns(), sim.NewUUID())
}

func igwFieldsXML(igw EC2InternetGateway) string {
	var attachments strings.Builder
	if len(igw.Attachments) == 0 {
		attachments.WriteString("<attachmentSet/>")
	} else {
		attachments.WriteString("<attachmentSet>")
		for _, a := range igw.Attachments {
			fmt.Fprintf(&attachments, "<item><vpcId>%s</vpcId><state>%s</state></item>", a.VpcId, a.State)
		}
		attachments.WriteString("</attachmentSet>")
	}
	return fmt.Sprintf(`<internetGatewayId>%s</internetGatewayId>%s<ownerId>%s</ownerId>%s`, igw.InternetGatewayId, attachments.String(), igw.OwnerId, writeTagSetXML(igw.Tags))
}

// Every named gateway must exist; the model's filters narrow the rest.
func handleDescribeInternetGateways(w http.ResponseWriter, r *http.Request) {
	ec2DescribeMatching(w, r, ec2InternetGateways, "InternetGatewayId", "InvalidInternetGatewayID.NotFound", "The internetGateway ID '%s' does not exist",
		func(g EC2InternetGateway) string { return g.InternetGatewayId }, ec2InternetGatewayMatchesFilters, igwFieldsXML, "DescribeInternetGateways", "internetGatewaySet")
}

func ec2InternetGatewayMatchesFilters(igw EC2InternetGateway, filters map[string][]string) bool {
	for name, vals := range filters {
		switch name {
		case "internet-gateway-id":
			if !ec2StrInValues(igw.InternetGatewayId, vals) {
				return false
			}
		case "owner-id":
			if !ec2StrInValues(igw.OwnerId, vals) {
				return false
			}
		case "attachment.vpc-id", "attachment.state":
			matched := false
			for _, a := range igw.Attachments {
				field := a.VpcId
				if name == "attachment.state" {
					field = a.State
				}
				if ec2StrInValues(field, vals) {
					matched = true
				}
			}
			if !matched {
				return false
			}
		default:
			if handled, match := ec2TagFilterMatch(name, vals, igw.Tags); handled && !match {
				return false
			}
		}
	}
	return true
}

func handleDeleteInternetGateway(w http.ResponseWriter, r *http.Request) {
	id := r.FormValue("InternetGatewayId")
	ec2InternetGateways.Delete(id)

	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<DeleteInternetGatewayResponse %s>
  <requestId>%s</requestId><return>true</return>
</DeleteInternetGatewayResponse>`, ec2Xmlns(), sim.NewUUID())
}

func handleAllocateAddress(w http.ResponseWriter, r *http.Request) {
	domain := r.FormValue("Domain")
	if domain == "" {
		domain = "vpc"
	}
	tags := parseTags(r)
	id := ec2ID("eipalloc")
	src, refusal := ec2AllocateAddressSource(r, id)
	if refusal != nil {
		ec2ErrorXML(w, refusal.code, refusal.message, refusal.status)
		return
	}
	nbg := r.FormValue("NetworkBorderGroup")
	if nbg == "" {
		nbg = awsRegion()
	}
	eip := EC2ElasticIP{
		AllocationId:         id,
		PublicIp:             src.ip,
		Domain:               domain,
		NetworkBorderGroup:   nbg,
		PublicIpv4Pool:       src.pool,
		IpamPoolAllocationId: src.ipamPoolAllocationID,
		Tags:                 tags,
	}
	ec2ElasticIPs.Put(id, eip)

	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<AllocateAddressResponse %s>
  <requestId>%s</requestId>
  <allocationId>%s</allocationId><publicIp>%s</publicIp><domain>%s</domain>
  <networkBorderGroup>%s</networkBorderGroup><publicIpv4Pool>%s</publicIpv4Pool>
</AllocateAddressResponse>`, ec2Xmlns(), sim.NewUUID(), id, src.ip, domain, nbg, src.pool)
}

func handleAssociateAddress(w http.ResponseWriter, r *http.Request) {
	allocId := r.FormValue("AllocationId")
	instanceId := r.FormValue("InstanceId")
	eniId := r.FormValue("NetworkInterfaceId")
	privateIp := r.FormValue("PrivateIpAddress")
	eip, ok := ec2ElasticIPs.Get(allocId)
	if !ok {
		ec2ErrorXML(w, "InvalidAllocationID.NotFound", fmt.Sprintf("The allocation ID '%s' does not exist", allocId), http.StatusBadRequest)
		return
	}
	if _, held := ec2NatGatewayHolding(allocId); held || (eip.AssociationId != "" && r.FormValue("AllowReassociation") == "false") {
		ec2ErrorXML(w, "Resource.AlreadyAssociated", fmt.Sprintf("resource %s is already associated with associate-id %s", allocId, ec2ElasticIPView(eip).AssociationId), http.StatusBadRequest)
		return
	}
	// Without a private IP, use the instance's primary private address. An
	// unknown instance is InvalidInstanceID.NotFound.
	if instanceId != "" {
		inst, ok := ec2Instances.Get(instanceId)
		if !ok {
			ec2ErrorXML(w, "InvalidInstanceID.NotFound", fmt.Sprintf("The instance ID '%s' does not exist", instanceId), http.StatusBadRequest)
			return
		}
		if privateIp == "" {
			privateIp = inst.PrivateIpAddress
		}
	}
	// An instance or private address holds one Elastic IP address: the one it
	// held before is disassociated.
	for _, other := range ec2ElasticIPs.List() {
		if other.AllocationId == allocId || other.AssociationId == "" {
			continue
		}
		if (instanceId != "" && other.InstanceId == instanceId && other.PrivateIpAddress == privateIp) ||
			(eniId != "" && other.NetworkInterfaceId == eniId && other.PrivateIpAddress == privateIp) {
			ec2ElasticIPs.Update(other.AllocationId, func(e *EC2ElasticIP) {
				e.AssociationId, e.InstanceId, e.NetworkInterfaceId, e.PrivateIpAddress = "", "", "", ""
			})
		}
	}
	assocId := ec2ID("eipassoc")
	ec2ElasticIPs.Update(allocId, func(e *EC2ElasticIP) {
		e.AssociationId = assocId
		e.InstanceId = instanceId
		e.NetworkInterfaceId = eniId
		e.PrivateIpAddress = privateIp
	})

	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<AssociateAddressResponse %s>
  <requestId>%s</requestId><return>true</return><associationId>%s</associationId>
</AssociateAddressResponse>`, ec2Xmlns(), sim.NewUUID(), assocId)
}

func handleDisassociateAddress(w http.ResponseWriter, r *http.Request) {
	assocId := r.FormValue("AssociationId")
	allocId := r.FormValue("AllocationId")
	for _, e := range ec2ElasticIPs.List() {
		if (assocId != "" && e.AssociationId == assocId) || (allocId != "" && e.AllocationId == allocId) {
			ec2ElasticIPs.Update(e.AllocationId, func(e *EC2ElasticIP) {
				e.AssociationId = ""
				e.InstanceId = ""
				e.NetworkInterfaceId = ""
				e.PrivateIpAddress = ""
			})
		}
	}

	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<DisassociateAddressResponse %s>
  <requestId>%s</requestId><return>true</return>
</DisassociateAddressResponse>`, ec2Xmlns(), sim.NewUUID())
}

func eipItemXML(e EC2ElasticIP) string {
	var b strings.Builder
	b.WriteString("<item>")
	fmt.Fprintf(&b, "<allocationId>%s</allocationId><publicIp>%s</publicIp><domain>%s</domain>",
		e.AllocationId, e.PublicIp, e.Domain)
	if e.AssociationId != "" {
		fmt.Fprintf(&b, "<associationId>%s</associationId>", e.AssociationId)
	}
	if e.InstanceId != "" {
		fmt.Fprintf(&b, "<instanceId>%s</instanceId>", e.InstanceId)
	}
	if e.NetworkInterfaceId != "" {
		fmt.Fprintf(&b, "<networkInterfaceId>%s</networkInterfaceId><networkInterfaceOwnerId>%s</networkInterfaceOwnerId>", e.NetworkInterfaceId, ec2Owner())
	}
	if e.PrivateIpAddress != "" {
		fmt.Fprintf(&b, "<privateIpAddress>%s</privateIpAddress>", e.PrivateIpAddress)
	}
	if e.NetworkBorderGroup != "" {
		fmt.Fprintf(&b, "<networkBorderGroup>%s</networkBorderGroup>", e.NetworkBorderGroup)
	}
	if e.PublicIpv4Pool != "" {
		fmt.Fprintf(&b, "<publicIpv4Pool>%s</publicIpv4Pool>", e.PublicIpv4Pool)
	}
	b.WriteString(writeTagSetXML(e.Tags))
	b.WriteString("</item>")
	return b.String()
}

func ec2ElasticIPMatchesFilters(e EC2ElasticIP, filters map[string][]string) bool {
	return ec2MatchFieldFilters(filters, map[string]string{
		"allocation-id":        e.AllocationId,
		"public-ip":            e.PublicIp,
		"instance-id":          e.InstanceId,
		"network-interface-id": e.NetworkInterfaceId,
		"association-id":       e.AssociationId,
		"domain":               e.Domain,
	}, e.Tags)
}

func handleDescribeAddresses(w http.ResponseWriter, r *http.Request) {
	ec2DescribeSelected(w, r, ec2ElasticIPViews(), []ec2ParamKey[EC2ElasticIP]{
		{"AllocationId", func(e EC2ElasticIP) string { return e.AllocationId }, "InvalidAllocationID.NotFound", "The allocation ID '%s' does not exist"},
		{"PublicIp", func(e EC2ElasticIP) string { return e.PublicIp }, "InvalidAddress.NotFound", "Address '%s' not found."},
	}, ec2ElasticIPMatchesFilters, eipItemXML, "DescribeAddresses", "addressesSet")
}

func handleReleaseAddress(w http.ResponseWriter, r *http.Request) {
	id := r.FormValue("AllocationId")
	eip, ok := ec2ElasticIPs.Get(id)
	if !ok {
		ec2ErrorXML(w, "InvalidAllocationID.NotFound", fmt.Sprintf("The allocation ID '%s' does not exist", id), http.StatusBadRequest)
		return
	}
	if eip = ec2ElasticIPView(eip); eip.AssociationId != "" {
		ec2ErrorXML(w, "InvalidIPAddress.InUse", fmt.Sprintf("Address %s is in use.", eip.PublicIp), http.StatusBadRequest)
		return
	}
	if a, _ := ec2AddrAttr(id); a.PtrRecord != "" {
		ec2ErrorXML(w, "InvalidAddress.Locked", fmt.Sprintf("The address %s cannot be released because it is locked to your account.", eip.PublicIp), http.StatusBadRequest)
		return
	}
	if eip.PublicIpv4Pool == "amazon" {
		ipam.ReleasePublicIPv4(net.ParseIP(eip.PublicIp))
	}
	if eip.IpamPoolAllocationId != "" {
		ec2IpamReleaseAllocation(eip.PublicIpv4Pool, eip.IpamPoolAllocationId)
	}
	ec2ElasticIPs.Delete(id)
	ec2AddressAttributes.Delete(id)

	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<ReleaseAddressResponse %s>
  <requestId>%s</requestId><return>true</return>
</ReleaseAddressResponse>`, ec2Xmlns(), sim.NewUUID())
}

func handleDescribeAddressesAttribute(w http.ResponseWriter, r *http.Request) {
	if attr := r.FormValue("Attribute"); attr != "" && attr != "domain-name" {
		ec2ErrorXML(w, "InvalidParameterValue", fmt.Sprintf("Value (%s) for parameter attribute is invalid.", attr), http.StatusBadRequest)
		return
	}
	maxResults := atoiOr(r.FormValue("MaxResults"), 1000)
	if maxResults < 1 || maxResults > 1000 {
		ec2ErrorXML(w, "InvalidParameterValue", "Value for parameter maxResults is invalid. Must be between 1 and 1000.", http.StatusBadRequest)
		return
	}
	// The domain-name attribute lists the addresses that carry a reverse DNS
	// record of their own.
	ids := ec2ParamList(r, "AllocationId")
	if len(ids) == 0 {
		for _, eip := range ec2ElasticIPs.List() {
			ids = append(ids, eip.AllocationId)
		}
	}
	var attrs []EC2AddressAttribute
	for _, id := range ids {
		a, ok := ec2AddrAttr(id)
		if !ok {
			ec2ErrorXML(w, "InvalidAllocationID.NotFound", fmt.Sprintf("The allocation ID '%s' does not exist", id), http.StatusBadRequest)
			return
		}
		if a.PtrRecord != "" {
			attrs = append(attrs, a)
		}
	}
	page, next, ok := awsKeyPage(w, ec2BadToken, attrs, func(a EC2AddressAttribute) string { return a.AllocationId }, r.FormValue("NextToken"), maxResults, 1000)
	if !ok {
		return
	}
	var b strings.Builder
	b.WriteString("<addressSet>")
	for _, a := range page {
		b.WriteString("<item>" + addressAttributeBodyXML(a, nil) + "</item>")
	}
	b.WriteString("</addressSet>")
	if next != "" {
		fmt.Fprintf(&b, "<nextToken>%s</nextToken>", next)
	}
	ec2WriteResponse(w, "DescribeAddressesAttribute", b.String())
}

func handleCreateNatGateway(w http.ResponseWriter, r *http.Request) {
	subnetId := r.FormValue("SubnetId")
	allocId := r.FormValue("AllocationId")
	// connectivity_type is ForceNew in the provider; it defaults to "public" and
	// must round-trip through Describe.
	connectivityType := r.FormValue("ConnectivityType")
	if connectivityType == "" {
		connectivityType = "public"
	}
	availabilityMode := r.FormValue("AvailabilityMode")
	switch availabilityMode {
	case "", "zonal":
		availabilityMode = "zonal"
	case "regional":
		handleCreateRegionalNatGateway(w, r, connectivityType)
		return
	default:
		ec2ErrorXML(w, "InvalidParameterValue", fmt.Sprintf("Value (%s) for parameter availabilityMode is invalid.", availabilityMode), http.StatusBadRequest)
		return
	}
	if r.FormValue("AvailabilityZoneAddress.1.AvailabilityZone") != "" || r.FormValue("AvailabilityZoneAddress.1.AvailabilityZoneId") != "" {
		ec2ErrorXML(w, "InvalidParameterCombination", "AvailabilityZoneAddress is supported only for a regional NAT gateway", http.StatusBadRequest)
		return
	}
	tags := parseTags(r)
	id := ec2ID("nat")

	// A missing subnet is InvalidSubnetID.NotFound, not the
	// InsufficientFreeAddressesInSubnet AllocateSubnetIP would raise.
	s, ok := ec2Subnets.Get(subnetId)
	if !ok {
		ec2ErrorXML(w, "InvalidSubnetID.NotFound", fmt.Sprintf("The subnet ID '%s' does not exist", subnetId), http.StatusBadRequest)
		return
	}
	vpcId := s.VpcId
	publicIp := ""
	if e, ok := ec2ElasticIPs.Get(allocId); ok {
		publicIp = e.PublicIp
	}
	privateIP, err := AllocateSubnetIP(subnetId)
	if err != nil {
		ec2ErrorXML(w, "InsufficientFreeAddressesInSubnet", fmt.Sprintf("failed to allocate NAT gateway private IP: %v", err), http.StatusBadRequest)
		return
	}
	eniID := ec2ID("eni")

	natgw := EC2NatGateway{
		NatGatewayId:     id,
		SubnetId:         subnetId,
		AllocationId:     allocId,
		VpcId:            vpcId,
		State:            "available",
		ConnectivityType: connectivityType,
		AvailabilityMode: availabilityMode,
		Tags:             tags,
		NatGatewayAddresses: []EC2NatGatewayAddress{{
			AllocationId:       allocId,
			PublicIp:           publicIp,
			PrivateIp:          privateIP,
			NetworkInterfaceId: eniID,
			AssociationId:      ec2ID("eipassoc"),
			IsPrimary:          true,
			Status:             "succeeded",
		}},
		CreateTime: time.Now().UTC().Format(time.RFC3339),
	}
	ec2NatGateways.Put(id, natgw)
	ec2SyncNatGatewayInterface(natgw)
	// Start the data plane now when the VPC network is up, otherwise with the
	// network; a subnet already routed to the gateway's id leaves through it.
	if network, ok := ec2VPCNetworkUp(vpcId); ok {
		if err := ec2EnsureNatGatewayEgress(r.Context(), natgw, network); err != nil {
			ec2NatGateways.Delete(id)
			ec2DeleteNatGatewayInterfaces(natgw)
			ec2ErrorXML(w, "InternalError", fmt.Sprintf("failed to start the NAT gateway: %v", err), http.StatusInternalServerError)
			return
		}
	}
	ec2ReapplyRoutes(vpcId)
	writeCreateNatGatewayResponse(w, natgw)
}

func writeCreateNatGatewayResponse(w http.ResponseWriter, natgw EC2NatGateway) {
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<CreateNatGatewayResponse %s>
  <requestId>%s</requestId>
  <natGateway>%s</natGateway>
</CreateNatGatewayResponse>`, ec2Xmlns(), sim.NewUUID(), natgwBodyXML(natgw))
}

// A regional gateway's address carries its zone, plus the zone's network
// interface and private address once the zone has a subnet.
func natgwAddrSetXML(natgw EC2NatGateway) string {
	var b strings.Builder
	b.WriteString("<natGatewayAddressSet>")
	for _, a := range natgw.NatGatewayAddresses {
		b.WriteString("<item>")
		fmt.Fprintf(&b, "<allocationId>%s</allocationId><publicIp>%s</publicIp>", a.AllocationId, a.PublicIp)
		privateIP, networkInterfaceID := a.PrivateIp, a.NetworkInterfaceId
		if a.AvailabilityZone != "" {
			if zone, ok := ec2NatGatewayZoneOf(natgw, a.AvailabilityZone); ok {
				privateIP, networkInterfaceID = zone.PrivateIp, zone.NetworkInterfaceId
			}
		}
		if privateIP != "" {
			fmt.Fprintf(&b, "<privateIp>%s</privateIp>", privateIP)
		}
		if networkInterfaceID != "" {
			fmt.Fprintf(&b, "<networkInterfaceId>%s</networkInterfaceId>", networkInterfaceID)
		}
		if a.AssociationId != "" {
			fmt.Fprintf(&b, "<associationId>%s</associationId>", a.AssociationId)
		}
		status := a.Status
		if status == "" {
			status = "succeeded"
		}
		fmt.Fprintf(&b, "<isPrimary>%t</isPrimary><status>%s</status>", a.IsPrimary, status)
		if a.AvailabilityZone != "" {
			fmt.Fprintf(&b, "<availabilityZone>%s</availabilityZone><availabilityZoneId>%s</availabilityZoneId>", a.AvailabilityZone, a.AvailabilityZoneId)
		}
		b.WriteString("</item>")
	}
	b.WriteString("</natGatewayAddressSet>")
	return b.String()
}

// Rows stored before the field existed default to "public", as AWS does.
func ec2NatConnectivityType(n EC2NatGateway) string {
	if n.ConnectivityType == "" {
		return "public"
	}
	return n.ConnectivityType
}

// Rows stored before the field existed are zonal, as every gateway placed in
// a subnet is.
func ec2NatAvailabilityMode(n EC2NatGateway) string {
	if n.AvailabilityMode == "" {
		return "zonal"
	}
	return n.AvailabilityMode
}

// A regional gateway has no subnet and reports how it manages zones and
// addresses.
func natgwBodyXML(n EC2NatGateway) string {
	var b strings.Builder
	fmt.Fprintf(&b, "<natGatewayId>%s</natGatewayId>", n.NatGatewayId)
	if n.SubnetId != "" {
		fmt.Fprintf(&b, "<subnetId>%s</subnetId>", n.SubnetId)
	}
	fmt.Fprintf(&b, "<vpcId>%s</vpcId><state>%s</state><connectivityType>%s</connectivityType><availabilityMode>%s</availabilityMode>",
		n.VpcId, n.State, ec2NatConnectivityType(n), ec2NatAvailabilityMode(n))
	if n.FailureCode != "" {
		fmt.Fprintf(&b, "<failureCode>%s</failureCode><failureMessage>%s</failureMessage>", n.FailureCode, n.FailureMessage)
	}
	if ec2NatAvailabilityMode(n) == "regional" {
		// The model: routeTableId is "For regional NAT gateways only, this is the ID
		// of the NAT gateway."
		fmt.Fprintf(&b, "<autoProvisionZones>%s</autoProvisionZones><autoScalingIps>%s</autoScalingIps><routeTableId>%s</routeTableId>",
			n.AutoProvisionZones, n.AutoScalingIps, n.NatGatewayId)
	}
	b.WriteString(natgwAddrSetXML(n))
	fmt.Fprintf(&b, "<createTime>%s</createTime>", n.CreateTime)
	b.WriteString(writeTagSetXML(n.Tags))
	return b.String()
}

func natgwItemXML(n EC2NatGateway) string {
	return "<item>" + natgwBodyXML(n) + "</item>"
}

// The model's NatGatewayDeleted waiter takes NatGatewayNotFound for a
// gateway that is gone.
func handleDescribeNatGateways(w http.ResponseWriter, r *http.Request) {
	nats, ok := ec2NamedOrMatching(w, r, ec2NatGateways, "NatGatewayId", "NatGatewayNotFound",
		"NAT gateway %s was not found", ec2NatGatewayMatchesFilters)
	if !ok {
		return
	}

	var items strings.Builder
	for _, n := range nats {
		items.WriteString(natgwItemXML(n))
	}

	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<DescribeNatGatewaysResponse %s>
  <requestId>%s</requestId>
  <natGatewaySet>%s</natGatewaySet>
</DescribeNatGatewaysResponse>`, ec2Xmlns(), sim.NewUUID(), items.String())
}

func handleDeleteNatGateway(w http.ResponseWriter, r *http.Request) {
	id := r.FormValue("NatGatewayId")
	natgw, _ := ec2NatGateways.Get(id)
	ec2NatGateways.Delete(id)
	ec2DeleteNatGatewayInterfaces(natgw)
	ec2RemoveNatGatewayEgress(id)
	ec2ReleaseAmazonProvidedNatAddresses(natgw.NatGatewayAddresses)
	ec2ReapplyRoutes(natgw.VpcId)

	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<DeleteNatGatewayResponse %s>
  <requestId>%s</requestId>
  <natGatewayId>%s</natGatewayId>
</DeleteNatGatewayResponse>`, ec2Xmlns(), sim.NewUUID(), id)
}

func ec2NatGatewayMatchesFilters(n EC2NatGateway, filters map[string][]string) bool {
	return ec2MatchFieldFilters(filters, map[string]string{
		"nat-gateway-id": n.NatGatewayId,
		"vpc-id":         n.VpcId,
		"subnet-id":      n.SubnetId,
		"state":          n.State,
	}, n.Tags)
}
