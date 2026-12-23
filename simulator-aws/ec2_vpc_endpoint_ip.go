package main

import (
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
)

// The vendored PrivateLink pages (privatelink-access-aws-services,
// privatelink-create-interface-endpoint) set the rules here: an endpoint's
// IP address type must suit every one of its subnets and the service, and its
// DNS record IP type must suit the IP address type, defaulting to it.

type EC2VpcEndpointDnsOptions struct {
	DnsRecordIpType                          string
	PrivateDnsOnlyForInboundResolverEndpoint bool
}

// EC2VpcEndpointSubnetConfiguration designates the addresses of the
// endpoint's network interface in a subnet.
type EC2VpcEndpointSubnetConfiguration struct {
	SubnetId string
	Ipv4     string
	Ipv6     string
}

var (
	ec2EndpointIPAddressTypes = []string{"ipv4", "dualstack", "ipv6"}
	ec2EndpointDNSRecordTypes = map[string][]string{
		"ipv4":      {"ipv4"},
		"ipv6":      {"ipv6"},
		"dualstack": {"dualstack", "ipv4", "ipv6", "service-defined"},
	}
)

// ec2EndpointIPRequest is what a CreateVpcEndpoint or ModifyVpcEndpoint
// request asks of the endpoint's addressing.
type ec2EndpointIPRequest struct {
	IpAddressType        string
	DnsRecordIpType      string
	PrivateDnsOnly       *bool
	SubnetConfigurations []EC2VpcEndpointSubnetConfiguration
}

func ec2ReadEndpointIPRequest(r *http.Request) ec2EndpointIPRequest {
	req := ec2EndpointIPRequest{
		IpAddressType:   r.FormValue("IpAddressType"),
		DnsRecordIpType: r.FormValue("DnsOptions.DnsRecordIpType"),
	}
	if v := r.FormValue("DnsOptions.PrivateDnsOnlyForInboundResolverEndpoint"); v != "" {
		only := v == "true"
		req.PrivateDnsOnly = &only
	}
	for i := 1; ; i++ {
		base := fmt.Sprintf("SubnetConfiguration.%d.", i)
		cfg := EC2VpcEndpointSubnetConfiguration{SubnetId: r.FormValue(base + "SubnetId"), Ipv4: r.FormValue(base + "Ipv4"), Ipv6: r.FormValue(base + "Ipv6")}
		if cfg.SubnetId == "" && cfg.Ipv4 == "" && cfg.Ipv6 == "" {
			break
		}
		req.SubnetConfigurations = append(req.SubnetConfigurations, cfg)
	}
	return req
}

// ec2EndpointServiceIPTypes are the IP address types the endpoint's service
// accepts: an endpoint service's SupportedIpAddressTypes, else both
// families, as the vendored AWS services that support IPv6 page lists for
// Amazon API Gateway's private endpoints. The page's other rows are not
// mapped to service names, so every AWS service takes both.
func ec2EndpointServiceIPTypes(serviceName string) []string {
	for _, cfg := range ec2VpcEndpointServices.List() {
		if cfg.ServiceName == serviceName {
			if len(cfg.SupportedIpAddressTypes) == 0 {
				return []string{"ipv4"}
			}
			return cfg.SupportedIpAddressTypes
		}
	}
	return []string{"ipv4", "ipv6"}
}

// ec2CheckEndpointIPAddressType refuses an IP address type the service or a
// subnet cannot hold.
func ec2CheckEndpointIPAddressType(serviceName, ipType string, subnetIDs []string) error {
	if !slices.Contains(ec2EndpointIPAddressTypes, ipType) {
		return fmt.Errorf("invalid value '%s' for IpAddressType; valid values are ipv4, dualstack and ipv6", ipType)
	}
	supported := ec2EndpointServiceIPTypes(serviceName)
	needs := map[string][]string{"ipv4": {"ipv4"}, "ipv6": {"ipv6"}, "dualstack": {"ipv4", "ipv6"}}[ipType]
	for _, family := range needs {
		if !slices.Contains(supported, family) {
			return fmt.Errorf("the VPC endpoint service %s does not support the IP address type %s", serviceName, ipType)
		}
	}
	for _, subnetID := range subnetIDs {
		subnet, ok := ec2Subnets.Get(subnetID)
		if !ok {
			continue
		}
		hasV4 := !subnet.Ipv6Native && subnet.CidrBlock != ""
		hasV6 := subnet.Ipv6CidrBlock != ""
		switch {
		case ipType == "ipv4" && !hasV4:
			return fmt.Errorf("the subnet %s has no IPv4 address range, which the IP address type ipv4 requires", subnetID)
		case ipType == "ipv6" && (hasV4 || !hasV6):
			return fmt.Errorf("the subnet %s is not an IPv6-only subnet, which the IP address type ipv6 requires", subnetID)
		case ipType == "dualstack" && (!hasV4 || !hasV6):
			return fmt.Errorf("the subnet %s does not have both IPv4 and IPv6 address ranges, which the IP address type dualstack requires", subnetID)
		}
	}
	return nil
}

func ec2CheckEndpointDNSRecordType(ipType, recordType string) error {
	allowed, ok := ec2EndpointDNSRecordTypes[ipType]
	if !ok || !slices.Contains([]string{"ipv4", "dualstack", "ipv6", "service-defined"}, recordType) {
		return fmt.Errorf("invalid value '%s' for DnsRecordIpType; valid values are ipv4, dualstack, ipv6 and service-defined", recordType)
	}
	if !slices.Contains(allowed, recordType) {
		return fmt.Errorf("the DNS record IP type %s is not supported for an endpoint of IP address type %s", recordType, ipType)
	}
	return nil
}

// ec2CheckPrivateDNSOnly refuses private DNS for inbound Resolver endpoints
// alone where the API reference does not offer it: anywhere but an Amazon S3
// interface endpoint with private DNS, the one service with both gateway and
// interface endpoints.
func ec2CheckPrivateDNSOnly(ep EC2VpcEndpoint) error {
	if !ep.DnsOptions.PrivateDnsOnlyForInboundResolverEndpoint {
		return nil
	}
	if ep.VpcEndpointType != "Interface" || ep.ServiceName != "com.amazonaws."+awsRegion()+".s3" {
		return fmt.Errorf("PrivateDnsOnlyForInboundResolverEndpoint is available only for services that support both gateway and interface endpoints")
	}
	if !ep.PrivateDnsEnabled {
		return fmt.Errorf("PrivateDnsOnlyForInboundResolverEndpoint requires private DNS to be enabled")
	}
	return nil
}

// ec2EndpointUsesIPv4 and ec2EndpointUsesIPv6 say which families the
// endpoint's network interfaces hold addresses in.
func ec2EndpointUsesIPv4(ipType string) bool { return ipType != "ipv6" }
func ec2EndpointUsesIPv6(ipType string) bool { return ipType == "ipv6" || ipType == "dualstack" }

func ec2EndpointSubnetConfiguration(configs []EC2VpcEndpointSubnetConfiguration, subnetID string) (EC2VpcEndpointSubnetConfiguration, bool) {
	for _, cfg := range configs {
		if cfg.SubnetId == subnetID {
			return cfg, true
		}
	}
	return EC2VpcEndpointSubnetConfiguration{}, false
}

// ec2EndpointInterfaceAddresses picks the addresses of the endpoint's
// interface in subnetID: the ones a subnet configuration designates, or
// ones Amazon VPC selects from the subnet's ranges.
func ec2EndpointInterfaceAddresses(subnetID, ipType string, cfg EC2VpcEndpointSubnetConfiguration, except string) (ipv4 string, ipv6 []string, err error) {
	if ec2EndpointUsesIPv4(ipType) {
		if cfg.Ipv4 != "" {
			if err := ec2ClaimSubnetIPv4(subnetID, cfg.Ipv4, except); err != nil {
				return "", nil, err
			}
			ipv4 = cfg.Ipv4
		} else if ipv4, err = AllocateSubnetIP(subnetID); err != nil {
			return "", nil, err
		}
	} else if cfg.Ipv4 != "" {
		return "", nil, fmt.Errorf("an endpoint of IP address type ipv6 takes no IPv4 address")
	}
	if ec2EndpointUsesIPv6(ipType) {
		if cfg.Ipv6 != "" {
			if ipv6, err = ec2ClaimSubnetIPv6(subnetID, []string{cfg.Ipv6}, except); err != nil {
				return "", nil, err
			}
		} else if ipv6, err = AllocateSubnetIPv6(subnetID, 1); err != nil {
			return "", nil, err
		}
	} else if cfg.Ipv6 != "" {
		return "", nil, fmt.Errorf("an endpoint of IP address type ipv4 takes no IPv6 address")
	}
	return ipv4, ipv6, nil
}

// ec2ClaimSubnetIPv4 checks an IPv4 address a caller designates: inside the
// subnet, past its first four addresses and before its last, and free.
func ec2ClaimSubnetIPv4(subnetID, address, except string) error {
	subnet, ok := ec2Subnets.Get(subnetID)
	if !ok {
		return fmt.Errorf("subnet %q not found", subnetID)
	}
	block, err := netip.ParsePrefix(subnet.CidrBlock)
	if err != nil {
		return fmt.Errorf("subnet %s has no IPv4 CIDR block", subnetID)
	}
	block = block.Masked()
	addr, err := netip.ParseAddr(address)
	if err != nil || !addr.Is4() {
		return fmt.Errorf("%q is not a valid IPv4 address", address)
	}
	if !block.Contains(addr) {
		return fmt.Errorf("address %s is not in subnet %s's range %s", addr, subnetID, block)
	}
	if ec2AddressReserved(block, addr) {
		return fmt.Errorf("address %s is reserved in subnet %s", addr, subnetID)
	}
	allocated := ec2AllocatedSubnetIPv4(subnetID)
	if eni, ok := ec2NetworkInterfaces.Get(except); ok && eni.PrivateIpAddress == address {
		return nil
	}
	if _, inUse := allocated[address]; inUse {
		return fmt.Errorf("address %s is already in use in subnet %s", addr, subnetID)
	}
	return nil
}

// ec2CreateEndpointInterface creates the endpoint's network interface in a
// subnet at the addresses its IP address type calls for. An interface with
// IPv6 addresses denies traffic from internet gateways, as the vendored
// IP address types section says of endpoint network interfaces.
func ec2CreateEndpointInterface(endpointID, subnetID, interfaceType, ipType string, cfg EC2VpcEndpointSubnetConfiguration, groups []string) (EC2NetworkInterface, error) {
	subnet, ok := ec2Subnets.Get(subnetID)
	if !ok {
		return EC2NetworkInterface{}, fmt.Errorf("subnet %s not found", subnetID)
	}
	ipv4, ipv6, err := ec2EndpointInterfaceAddresses(subnetID, ipType, cfg, "")
	if err != nil {
		return EC2NetworkInterface{}, err
	}
	eni := EC2NetworkInterface{
		NetworkInterfaceId: ec2ID("eni"),
		SubnetId:           subnetID,
		VpcId:              subnet.VpcId,
		PrivateIpAddress:   ipv4,
		Ipv6Addresses:      ipv6,
		DenyAllIgwTraffic:  len(ipv6) > 0,
		Status:             "in-use",
		Description:        "VPC Endpoint Interface " + endpointID,
		InterfaceType:      interfaceType,
		SecurityGroupIds:   groups,
		OwnerId:            ec2Owner(),
	}
	ec2NetworkInterfaces.Put(eni.NetworkInterfaceId, eni)
	return eni, nil
}

// ec2ReaddressEndpointInterface moves an endpoint interface to the
// addresses its endpoint's IP address type and subnet configuration call
// for, keeping the addresses it holds where they still serve.
func ec2ReaddressEndpointInterface(eni EC2NetworkInterface, ipType string, cfg EC2VpcEndpointSubnetConfiguration, designated bool) (EC2NetworkInterface, error) {
	keep := EC2VpcEndpointSubnetConfiguration{SubnetId: eni.SubnetId}
	if !designated {
		keep.Ipv4 = eni.PrivateIpAddress
		if len(eni.Ipv6Addresses) > 0 {
			keep.Ipv6 = eni.Ipv6Addresses[0]
		}
	} else {
		keep = cfg
		if keep.Ipv4 == "" && ec2EndpointUsesIPv4(ipType) {
			keep.Ipv4 = eni.PrivateIpAddress
		}
		if keep.Ipv6 == "" && ec2EndpointUsesIPv6(ipType) && len(eni.Ipv6Addresses) > 0 {
			keep.Ipv6 = eni.Ipv6Addresses[0]
		}
	}
	if !ec2EndpointUsesIPv4(ipType) {
		keep.Ipv4 = ""
	}
	if !ec2EndpointUsesIPv6(ipType) {
		keep.Ipv6 = ""
	}
	ipv4, ipv6, err := ec2EndpointInterfaceAddresses(eni.SubnetId, ipType, keep, eni.NetworkInterfaceId)
	if err != nil {
		return EC2NetworkInterface{}, err
	}
	eni.PrivateIpAddress, eni.Ipv6Addresses, eni.DenyAllIgwTraffic = ipv4, ipv6, len(ipv6) > 0
	return eni, nil
}

// ec2EndpointRecordFamilies are the address families a DNS name of the
// endpoint answers in: A for IPv4 and AAAA for IPv6 as its DNS record IP
// type says. A service-defined type answers as the service's own name does:
// a dual-stack name under api.aws in both families, any other in IPv4.
func ec2EndpointRecordFamilies(ep EC2VpcEndpoint, name string) (ipv4, ipv6 bool) {
	switch ep.DnsOptions.DnsRecordIpType {
	case "ipv6":
		return false, true
	case "dualstack":
		return true, true
	case "service-defined":
		if strings.HasSuffix(strings.TrimSuffix(name, "."), ".api.aws") {
			return true, true
		}
		return true, false
	}
	return true, false
}

// ec2EndpointRecordIPs are the addresses a name of ep answers with, from
// the given interfaces.
func ec2EndpointRecordIPs(ep EC2VpcEndpoint, name string, enis []EC2NetworkInterface) []net.IP {
	v4, v6 := ec2EndpointRecordFamilies(ep, name)
	var ips []net.IP
	for _, eni := range enis {
		if ip := net.ParseIP(eni.PrivateIpAddress).To4(); v4 && ip != nil {
			ips = append(ips, ip)
		}
		if v6 {
			for _, a := range eni.Ipv6Addresses {
				if ip := net.ParseIP(a); ip != nil && ip.To4() == nil {
					ips = append(ips, ip)
				}
			}
		}
	}
	return ips
}

func ec2EndpointInterfaces(ep EC2VpcEndpoint) []EC2NetworkInterface {
	var enis []EC2NetworkInterface
	for _, id := range ep.NetworkInterfaceIds {
		if eni, ok := ec2NetworkInterfaces.Get(id); ok {
			enis = append(enis, eni)
		}
	}
	return enis
}

func vpceDnsOptionsXML(ep EC2VpcEndpoint) string {
	if ep.DnsOptions.DnsRecordIpType == "" && !ep.DnsOptions.PrivateDnsOnlyForInboundResolverEndpoint {
		return ""
	}
	var b strings.Builder
	b.WriteString("<dnsOptions>")
	if ep.DnsOptions.DnsRecordIpType != "" {
		fmt.Fprintf(&b, "<dnsRecordIpType>%s</dnsRecordIpType>", ep.DnsOptions.DnsRecordIpType)
	}
	if ep.VpcEndpointType == "Interface" && ep.ServiceName == "com.amazonaws."+awsRegion()+".s3" {
		fmt.Fprintf(&b, "<privateDnsOnlyForInboundResolverEndpoint>%t</privateDnsOnlyForInboundResolverEndpoint>", ep.DnsOptions.PrivateDnsOnlyForInboundResolverEndpoint)
	}
	b.WriteString("</dnsOptions>")
	return b.String()
}
