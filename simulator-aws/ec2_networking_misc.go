package main

import (
	"encoding/binary"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"

	"github.com/e6qu/sockerless-cloud/sim"
)

type EC2AddressTransfer struct {
	AllocationId                     string
	PublicIp                         string
	TransferAccountId                string
	AddressTransferStatus            string
	TransferOfferExpirationTimestamp string
	TransferOfferAcceptedTimestamp   string
}

type EC2ByoipCidr struct {
	Cidr               string
	Description        string
	State              string
	StatusMessage      string
	NetworkBorderGroup string
	AdvertisementType  string
	PublicIpv4PoolId   string
	Ipv6PoolId         string
}

type EC2PublicIpv4Pool struct {
	PoolId             string
	Description        string
	NetworkBorderGroup string
	Ranges             []EC2PublicIpv4PoolRange
	Tags               []EC2Tag
}

type EC2PublicIpv4PoolRange struct {
	Cidr                 string
	IpamPoolId           string
	IpamPoolAllocationId string
	FirstAddress         string
	LastAddress          string
	AddressCount         int
}

type EC2TrunkInterfaceAssociation struct {
	AssociationId     string
	BranchInterfaceId string
	TrunkInterfaceId  string
	InterfaceProtocol string
	VlanId            int
	GreKey            int
	HasVlanId         bool
	HasGreKey         bool
	Tags              []EC2Tag
}

type EC2CarrierGateway struct {
	CarrierGatewayId string
	VpcId            string
	State            string
	OwnerId          string
	Tags             []EC2Tag
}

type EC2CoipPool struct {
	PoolId                   string
	PoolArn                  string
	LocalGatewayRouteTableId string
	PoolCidrs                []string
	Tags                     []EC2Tag
}

type EC2NetworkInterfacePermission struct {
	NetworkInterfacePermissionId string
	NetworkInterfaceId           string
	AwsAccountId                 string
	AwsService                   string
	Permission                   string
	State                        string
	StatusMessage                string
}

type EC2VpnConcentrator struct {
	VpnConcentratorId          string
	State                      string
	TransitGatewayId           string
	TransitGatewayAttachmentId string
	Type                       string
	Tags                       []EC2Tag
}

var (
	ec2AddressTransfers  sim.Store[EC2AddressTransfer]
	ec2ByoipCidrs        sim.Store[EC2ByoipCidr]
	ec2PublicIpv4Pools   sim.Store[EC2PublicIpv4Pool]
	ec2TrunkAssociations sim.Store[EC2TrunkInterfaceAssociation]
	ec2CarrierGateways   sim.Store[EC2CarrierGateway]
	ec2CoipPools         sim.Store[EC2CoipPool]
	ec2EniPermissions    sim.Store[EC2NetworkInterfacePermission]
	ec2VpnConcentrators  sim.Store[EC2VpnConcentrator]
)

func registerEC2NetworkingMisc(r *AWSQueryRouter, srv *sim.Server) {
	ec2AddressTransfers = sim.MakeStore[EC2AddressTransfer](srv.DB(), "ec2_address_transfers")
	ec2ByoipCidrs = sim.MakeStore[EC2ByoipCidr](srv.DB(), "ec2_byoip_cidrs")
	ec2PublicIpv4Pools = sim.MakeStore[EC2PublicIpv4Pool](srv.DB(), "ec2_public_ipv4_pools")
	ec2Ipv6Pools = sim.MakeStore[EC2Ipv6Pool](srv.DB(), "ec2_ipv6_pools")
	ec2TrunkAssociations = sim.MakeStore[EC2TrunkInterfaceAssociation](srv.DB(), "ec2_trunk_associations")
	ec2CarrierGateways = sim.MakeStore[EC2CarrierGateway](srv.DB(), "ec2_carrier_gateways")
	ec2CoipPools = sim.MakeStore[EC2CoipPool](srv.DB(), "ec2_coip_pools")
	ec2EniPermissions = sim.MakeStore[EC2NetworkInterfacePermission](srv.DB(), "ec2_eni_permissions")
	ec2VpnConcentrators = sim.MakeStore[EC2VpnConcentrator](srv.DB(), "ec2_vpn_concentrators")

	r.Register("EnableAddressTransfer", handleEnableAddressTransfer)
	r.Register("DisableAddressTransfer", handleDisableAddressTransfer)
	r.Register("AcceptAddressTransfer", handleAcceptAddressTransfer)
	r.Register("DescribeAddressTransfers", handleDescribeAddressTransfers)

	r.Register("ProvisionByoipCidr", handleProvisionByoipCidr)
	r.Register("DeprovisionByoipCidr", handleDeprovisionByoipCidr)
	r.Register("AdvertiseByoipCidr", handleAdvertiseByoipCidr)
	r.Register("WithdrawByoipCidr", handleWithdrawByoipCidr)
	r.Register("DescribeByoipCidrs", handleDescribeByoipCidrs)

	r.Register("CreatePublicIpv4Pool", handleCreatePublicIpv4Pool)
	r.Register("DeletePublicIpv4Pool", handleDeletePublicIpv4Pool)
	r.Register("DescribePublicIpv4Pools", handleDescribePublicIpv4Pools)
	r.Register("ProvisionPublicIpv4PoolCidr", handleProvisionPublicIpv4PoolCidr)
	r.Register("DeprovisionPublicIpv4PoolCidr", handleDeprovisionPublicIpv4PoolCidr)

	r.Register("AssignPrivateNatGatewayAddress", handleAssignPrivateNatGatewayAddress)
	r.Register("UnassignPrivateNatGatewayAddress", handleUnassignPrivateNatGatewayAddress)
	r.Register("AssociateNatGatewayAddress", handleAssociateNatGatewayAddress)
	r.Register("DisassociateNatGatewayAddress", handleDisassociateNatGatewayAddress)

	r.Register("AssociateTrunkInterface", handleAssociateTrunkInterface)
	r.Register("DisassociateTrunkInterface", handleDisassociateTrunkInterface)
	r.Register("DescribeTrunkInterfaceAssociations", handleDescribeTrunkInterfaceAssociations)

	r.Register("CreateCarrierGateway", handleCreateCarrierGateway)
	r.Register("DeleteCarrierGateway", handleDeleteCarrierGateway)
	r.Register("DescribeCarrierGateways", handleDescribeCarrierGateways)

	r.Register("CreateCoipPool", handleCreateCoipPool)
	r.Register("DeleteCoipPool", handleDeleteCoipPool)
	r.Register("DescribeCoipPools", handleDescribeCoipPools)
	r.Register("GetCoipPoolUsage", handleGetCoipPoolUsage)

	r.Register("CreateNetworkInterfacePermission", handleCreateNetworkInterfacePermission)
	r.Register("DeleteNetworkInterfacePermission", handleDeleteNetworkInterfacePermission)
	r.Register("DescribeNetworkInterfacePermissions", handleDescribeNetworkInterfacePermissions)

	r.Register("EnableVgwRoutePropagation", handleEnableVgwRoutePropagation)
	r.Register("DisableVgwRoutePropagation", handleDisableVgwRoutePropagation)

	r.Register("CreateVpnConcentrator", handleCreateVpnConcentrator)
	r.Register("DeleteVpnConcentrator", handleDeleteVpnConcentrator)
	r.Register("DescribeVpnConcentrators", handleDescribeVpnConcentrators)

	r.Register("ModifyManagedPrefixList", handleModifyManagedPrefixList)
}

// For operations whose modelled output is a single Return member.
func ec2ReturnResponse(w http.ResponseWriter, action string) {
	ec2WriteResponse(w, action, "<return>true</return>")
}

func handleEnableAddressTransfer(w http.ResponseWriter, r *http.Request) {
	allocID := r.FormValue("AllocationId")
	transferAccount := r.FormValue("TransferAccountId")
	if allocID == "" {
		ec2ErrorXML(w, "MissingParameter", "The request must contain the parameter allocationId", http.StatusBadRequest)
		return
	}
	eip, ok := ec2ElasticIPs.Get(allocID)
	if !ok {
		ec2ErrorXML(w, "InvalidAllocationID.NotFound", fmt.Sprintf("Address with allocation ID '%s' not found", allocID), http.StatusBadRequest)
		return
	}
	now := ec2NowRFC3339Milli()
	at := EC2AddressTransfer{
		AllocationId:                     allocID,
		PublicIp:                         eip.PublicIp,
		TransferAccountId:                transferAccount,
		AddressTransferStatus:            "pending",
		TransferOfferExpirationTimestamp: now,
	}
	ec2AddressTransfers.Put(allocID, at)
	ec2WriteResponse(w, "EnableAddressTransfer", "<addressTransfer>"+addressTransferBodyXML(at)+"</addressTransfer>")
}

func handleDisableAddressTransfer(w http.ResponseWriter, r *http.Request) {
	allocID := r.FormValue("AllocationId")
	at, ok := ec2AddressTransfers.Get(allocID)
	if !ok {
		ec2ErrorXML(w, "InvalidAddressTransfer.NotFound", fmt.Sprintf("No address transfer found for allocation ID '%s'", allocID), http.StatusBadRequest)
		return
	}
	at.AddressTransferStatus = "disabled"
	ec2AddressTransfers.Delete(allocID)
	ec2WriteResponse(w, "DisableAddressTransfer", "<addressTransfer>"+addressTransferBodyXML(at)+"</addressTransfer>")
}

func handleAcceptAddressTransfer(w http.ResponseWriter, r *http.Request) {
	address := r.FormValue("Address")
	if address == "" {
		ec2ErrorXML(w, "MissingParameter", "The request must contain the parameter address", http.StatusBadRequest)
		return
	}
	var found *EC2AddressTransfer
	for _, at := range ec2AddressTransfers.List() {
		if at.PublicIp == address {
			cp := at
			found = &cp
			break
		}
	}
	if found == nil {
		ec2ErrorXML(w, "InvalidAddressTransfer.NotFound", fmt.Sprintf("No pending address transfer found for address '%s'", address), http.StatusBadRequest)
		return
	}
	now := ec2NowRFC3339Milli()
	ec2AddressTransfers.Update(found.AllocationId, func(at *EC2AddressTransfer) {
		at.AddressTransferStatus = "accepted"
		at.TransferOfferAcceptedTimestamp = now
	})
	found.AddressTransferStatus = "accepted"
	found.TransferOfferAcceptedTimestamp = now
	ec2WriteResponse(w, "AcceptAddressTransfer", "<addressTransfer>"+addressTransferBodyXML(*found)+"</addressTransfer>")
}

func handleDescribeAddressTransfers(w http.ResponseWriter, r *http.Request) {
	ids := ec2ParamList(r, "AllocationId")
	var items strings.Builder
	for _, at := range ec2AddressTransfers.List() {
		if len(ids) > 0 && !ec2StrInValues(at.AllocationId, ids) {
			continue
		}
		items.WriteString("<item>" + addressTransferBodyXML(at) + "</item>")
	}
	ec2WriteResponse(w, "DescribeAddressTransfers", "<addressTransferSet>"+items.String()+"</addressTransferSet>")
}

func addressTransferBodyXML(at EC2AddressTransfer) string {
	var b strings.Builder
	fmt.Fprintf(&b, "<publicIp>%s</publicIp><allocationId>%s</allocationId><transferAccountId>%s</transferAccountId>",
		at.PublicIp, at.AllocationId, at.TransferAccountId)
	if at.TransferOfferExpirationTimestamp != "" {
		fmt.Fprintf(&b, "<transferOfferExpirationTimestamp>%s</transferOfferExpirationTimestamp>", at.TransferOfferExpirationTimestamp)
	}
	if at.TransferOfferAcceptedTimestamp != "" {
		fmt.Fprintf(&b, "<transferOfferAcceptedTimestamp>%s</transferOfferAcceptedTimestamp>", at.TransferOfferAcceptedTimestamp)
	}
	fmt.Fprintf(&b, "<addressTransferStatus>%s</addressTransferStatus>", at.AddressTransferStatus)
	return b.String()
}

// ec2Ipv4CidrRange is the address range a public IPv4 pool holds for an IPv4
// CIDR: every address in it, the first and the last included.
func ec2Ipv4CidrRange(cidr string) (EC2PublicIpv4PoolRange, bool) {
	_, n, err := net.ParseCIDR(cidr)
	if err != nil || n.IP.To4() == nil {
		return EC2PublicIpv4PoolRange{}, false
	}
	ones, _ := n.Mask.Size()
	count := 1 << uint(32-ones)
	last := make(net.IP, 4)
	binary.BigEndian.PutUint32(last, binary.BigEndian.Uint32(n.IP.To4())+uint32(count-1))
	return EC2PublicIpv4PoolRange{
		Cidr:         n.String(),
		FirstAddress: n.IP.String(),
		LastAddress:  last.String(),
		AddressCount: count,
	}, true
}

// Provisioning a BYOIP CIDR creates the address pool that holds it: a public
// IPv4 pool, as DescribePublicIpv4Pools lists and AllocateAddress draws from,
// or an IPv6 pool, as DescribeIpv6Pools lists and CreateVpc and
// AssociateVpcCidrBlock take VPC blocks from. "The most specific IPv4 prefix
// that you can specify is /24. The most specific IPv6 address range that you
// can bring is /48 for CIDRs that are publicly advertisable and /56 for CIDRs
// that are not publicly advertisable."
func handleProvisionByoipCidr(w http.ResponseWriter, r *http.Request) {
	cidr := r.FormValue("Cidr")
	if cidr == "" {
		ec2ErrorXML(w, "MissingParameter", "The request must contain the parameter cidr", http.StatusBadRequest)
		return
	}
	prefix, err := netip.ParsePrefix(cidr)
	if err != nil {
		ec2ErrorXML(w, "InvalidParameterValue", fmt.Sprintf("Invalid CIDR: %s", cidr), http.StatusBadRequest)
		return
	}
	mostSpecific := 24
	if prefix.Addr().Is6() {
		mostSpecific = 48
		if r.FormValue("PubliclyAdvertisable") == "false" {
			mostSpecific = 56
		}
	}
	if prefix.Bits() > mostSpecific {
		ec2ErrorXML(w, "InvalidParameterValue", fmt.Sprintf("The CIDR %s is more specific than /%d, the most specific range you can bring.", cidr, mostSpecific), http.StatusBadRequest)
		return
	}
	byoip := EC2ByoipCidr{
		Cidr:               cidr,
		Description:        r.FormValue("Description"),
		State:              "provisioned",
		NetworkBorderGroup: r.FormValue("NetworkBorderGroup"),
		AdvertisementType:  "bgp",
	}
	poolTags := ec2TagSpecificationTags(r, "PoolTagSpecification")
	if rng, ok := ec2Ipv4CidrRange(cidr); ok {
		byoip.PublicIpv4PoolId = ec2ID("ipv4pool-ec2")
		nbg := byoip.NetworkBorderGroup
		if nbg == "" {
			nbg = awsRegion()
		}
		ec2PublicIpv4Pools.Put(byoip.PublicIpv4PoolId, EC2PublicIpv4Pool{
			PoolId:             byoip.PublicIpv4PoolId,
			Description:        byoip.Description,
			NetworkBorderGroup: nbg,
			Ranges:             []EC2PublicIpv4PoolRange{rng},
			Tags:               poolTags,
		})
	} else {
		byoip.Ipv6PoolId = ec2ID("ipv6pool-ec2")
		ec2Ipv6Pools.Put(byoip.Ipv6PoolId, EC2Ipv6Pool{
			PoolId:         byoip.Ipv6PoolId,
			Description:    byoip.Description,
			PoolCidrBlocks: []string{prefix.Masked().String()},
			Tags:           poolTags,
		})
	}
	byoip.StatusMessage = byoip.PublicIpv4PoolId + byoip.Ipv6PoolId
	ec2ByoipCidrs.Put(cidr, byoip)
	ec2WriteResponse(w, "ProvisionByoipCidr", "<byoipCidr>"+byoipCidrBodyXML(byoip)+"</byoipCidr>")
}

func handleDeprovisionByoipCidr(w http.ResponseWriter, r *http.Request) {
	cidr := r.FormValue("Cidr")
	byoip, ok := ec2ByoipCidrs.Get(cidr)
	if !ok {
		ec2ErrorXML(w, "InvalidByoipCidr.NotFound", fmt.Sprintf("The CIDR '%s' is not provisioned", cidr), http.StatusBadRequest)
		return
	}
	byoip.State = "pending-deprovision"
	ec2ByoipCidrs.Delete(cidr)
	if byoip.PublicIpv4PoolId != "" {
		ec2PublicIpv4Pools.Delete(byoip.PublicIpv4PoolId)
	}
	if byoip.Ipv6PoolId != "" {
		ec2Ipv6Pools.Delete(byoip.Ipv6PoolId)
	}
	ec2ByoipIpamTransfers.Delete(cidr)
	ec2WriteResponse(w, "DeprovisionByoipCidr", "<byoipCidr>"+byoipCidrBodyXML(byoip)+"</byoipCidr>")
}

func handleAdvertiseByoipCidr(w http.ResponseWriter, r *http.Request) {
	cidr := r.FormValue("Cidr")
	byoip, ok := ec2ByoipCidrs.Get(cidr)
	if !ok {
		ec2ErrorXML(w, "InvalidByoipCidr.NotFound", fmt.Sprintf("The CIDR '%s' is not provisioned", cidr), http.StatusBadRequest)
		return
	}
	ec2ByoipCidrs.Update(cidr, func(b *EC2ByoipCidr) { b.State = "advertised" })
	byoip.State = "advertised"
	ec2WriteResponse(w, "AdvertiseByoipCidr", "<byoipCidr>"+byoipCidrBodyXML(byoip)+"</byoipCidr>")
}

func handleWithdrawByoipCidr(w http.ResponseWriter, r *http.Request) {
	cidr := r.FormValue("Cidr")
	byoip, ok := ec2ByoipCidrs.Get(cidr)
	if !ok {
		ec2ErrorXML(w, "InvalidByoipCidr.NotFound", fmt.Sprintf("The CIDR '%s' is not provisioned", cidr), http.StatusBadRequest)
		return
	}
	ec2ByoipCidrs.Update(cidr, func(b *EC2ByoipCidr) { b.State = "provisioned" })
	byoip.State = "provisioned"
	ec2WriteResponse(w, "WithdrawByoipCidr", "<byoipCidr>"+byoipCidrBodyXML(byoip)+"</byoipCidr>")
}

func handleDescribeByoipCidrs(w http.ResponseWriter, r *http.Request) {
	var items strings.Builder
	for _, byoip := range ec2ByoipCidrs.List() {
		items.WriteString("<item>" + byoipCidrBodyXML(byoip) + "</item>")
	}
	ec2WriteResponse(w, "DescribeByoipCidrs", "<byoipCidrSet>"+items.String()+"</byoipCidrSet>")
}

func byoipCidrBodyXML(b EC2ByoipCidr) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "<cidr>%s</cidr>", b.Cidr)
	if b.Description != "" {
		fmt.Fprintf(&sb, "<description>%s</description>", b.Description)
	}
	if b.StatusMessage != "" {
		fmt.Fprintf(&sb, "<statusMessage>%s</statusMessage>", b.StatusMessage)
	}
	fmt.Fprintf(&sb, "<state>%s</state>", b.State)
	if b.NetworkBorderGroup != "" {
		fmt.Fprintf(&sb, "<networkBorderGroup>%s</networkBorderGroup>", b.NetworkBorderGroup)
	}
	if b.AdvertisementType != "" {
		fmt.Fprintf(&sb, "<advertisementType>%s</advertisementType>", b.AdvertisementType)
	}
	return sb.String()
}

func handleCreatePublicIpv4Pool(w http.ResponseWriter, r *http.Request) {
	id := ec2ID("ipv4pool-ec2")
	pool := EC2PublicIpv4Pool{
		PoolId:             id,
		NetworkBorderGroup: r.FormValue("NetworkBorderGroup"),
		Tags:               parseTags(r),
	}
	ec2PublicIpv4Pools.Put(id, pool)
	ec2WriteResponse(w, "CreatePublicIpv4Pool", fmt.Sprintf("<poolId>%s</poolId>", id))
}

func handleDeletePublicIpv4Pool(w http.ResponseWriter, r *http.Request) {
	id := r.FormValue("PoolId")
	if !ec2PublicIpv4Pools.Delete(id) {
		ec2ErrorXML(w, "InvalidPublicIpv4PoolID.NotFound", fmt.Sprintf("The pool ID '%s' does not exist", id), http.StatusBadRequest)
		return
	}
	ec2WriteResponse(w, "DeletePublicIpv4Pool", "<returnValue>true</returnValue>")
}

func handleDescribePublicIpv4Pools(w http.ResponseWriter, r *http.Request) {
	ids := ec2ParamList(r, "PoolId")
	var items strings.Builder
	for _, pool := range ec2PublicIpv4Pools.List() {
		if len(ids) > 0 && !ec2StrInValues(pool.PoolId, ids) {
			continue
		}
		items.WriteString("<item>" + publicIpv4PoolBodyXML(pool) + "</item>")
	}
	ec2WriteResponse(w, "DescribePublicIpv4Pools", "<publicIpv4PoolSet>"+items.String()+"</publicIpv4PoolSet>")
}

// The CIDR comes from the named IPAM pool, which records it as an allocation
// to the public IPv4 pool.
func handleProvisionPublicIpv4PoolCidr(w http.ResponseWriter, r *http.Request) {
	id := r.FormValue("PoolId")
	pool, ok := ec2PublicIpv4Pools.Get(id)
	if !ok {
		ec2ErrorXML(w, "InvalidPublicIpv4PoolID.NotFound", fmt.Sprintf("The pool ID '%s' does not exist", id), http.StatusBadRequest)
		return
	}
	ipamPoolID := r.FormValue("IpamPoolId")
	ipamPool, ok := ec2IpamPools.Get(ipamPoolID)
	if !ok {
		ec2ErrorXML(w, "InvalidIpamPoolId.NotFound", fmt.Sprintf("The ipam pool ID '%s' does not exist", ipamPoolID), http.StatusBadRequest)
		return
	}
	netmask, err := strconv.Atoi(r.FormValue("NetmaskLength"))
	if err != nil || netmask < 0 || netmask > 32 {
		ec2ErrorXML(w, "InvalidParameterValue", fmt.Sprintf("Invalid netmask length: %s", r.FormValue("NetmaskLength")), http.StatusBadRequest)
		return
	}
	cidr := ipamCarveCidr(ipamPool, netmask)
	if cidr == "" {
		ec2ErrorXML(w, "IpamAllocationNotFound", "No available CIDR of the requested size in the pool.", http.StatusBadRequest)
		return
	}
	rng, _ := ec2Ipv4CidrRange(cidr)
	rng.IpamPoolId = ipamPoolID
	rng.IpamPoolAllocationId = ec2IpamAllocateTo(ipamPoolID, cidr, "ec2-public-ipv4-pool", id)
	ec2PublicIpv4Pools.Update(id, func(p *EC2PublicIpv4Pool) {
		p.Ranges = append(append([]EC2PublicIpv4PoolRange{}, p.Ranges...), rng)
	})
	ec2WriteResponse(w, "ProvisionPublicIpv4PoolCidr",
		fmt.Sprintf("<poolId>%s</poolId><poolAddressRange>%s</poolAddressRange>", pool.PoolId, publicIpv4PoolRangeXML(rng, rng.AddressCount)))
}

// The CIDR's addresses leave the pool and its IPAM allocation is released.
func handleDeprovisionPublicIpv4PoolCidr(w http.ResponseWriter, r *http.Request) {
	id := r.FormValue("PoolId")
	cidr := r.FormValue("Cidr")
	pool, ok := ec2PublicIpv4Pools.Get(id)
	if !ok {
		ec2ErrorXML(w, "InvalidPublicIpv4PoolID.NotFound", fmt.Sprintf("The pool ID '%s' does not exist", id), http.StatusBadRequest)
		return
	}
	var gone *EC2PublicIpv4PoolRange
	kept := make([]EC2PublicIpv4PoolRange, 0, len(pool.Ranges))
	for _, rng := range pool.Ranges {
		if rng.Cidr == cidr && gone == nil {
			gone = &rng
			continue
		}
		kept = append(kept, rng)
	}
	if gone == nil {
		ec2ErrorXML(w, "InvalidParameterValue", fmt.Sprintf("CIDR %s is not provisioned in pool %s", cidr, id), http.StatusBadRequest)
		return
	}
	ec2PublicIpv4Pools.Update(id, func(p *EC2PublicIpv4Pool) { p.Ranges = kept })
	if gone.IpamPoolAllocationId != "" {
		ec2IpamReleaseAllocation(gone.IpamPoolId, gone.IpamPoolAllocationId)
	}
	ec2WriteResponse(w, "DeprovisionPublicIpv4PoolCidr",
		fmt.Sprintf("<poolId>%s</poolId><deprovisionedAddressSet><item>%s</item></deprovisionedAddressSet>", pool.PoolId, cidr))
}

func publicIpv4PoolBodyXML(p EC2PublicIpv4Pool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "<poolId>%s</poolId>", p.PoolId)
	if p.Description != "" {
		fmt.Fprintf(&b, "<description>%s</description>", p.Description)
	}
	b.WriteString("<poolAddressRangeSet>")
	total := 0
	avail := 0
	held := ec2PublicIpv4PoolHeld(p.PoolId)
	for _, rng := range p.Ranges {
		free := ec2PoolRangeAvailable(rng, held)
		b.WriteString("<item>" + publicIpv4PoolRangeXML(rng, free) + "</item>")
		total += rng.AddressCount
		avail += free
	}
	b.WriteString("</poolAddressRangeSet>")
	fmt.Fprintf(&b, "<totalAddressCount>%d</totalAddressCount><totalAvailableAddressCount>%d</totalAvailableAddressCount>", total, avail)
	if p.NetworkBorderGroup != "" {
		fmt.Fprintf(&b, "<networkBorderGroup>%s</networkBorderGroup>", p.NetworkBorderGroup)
	}
	b.WriteString(writeTagSetXML(p.Tags))
	return b.String()
}

func publicIpv4PoolRangeXML(rng EC2PublicIpv4PoolRange, available int) string {
	return fmt.Sprintf("<firstAddress>%s</firstAddress><lastAddress>%s</lastAddress><addressCount>%d</addressCount><availableAddressCount>%d</availableAddressCount>",
		rng.FirstAddress, rng.LastAddress, rng.AddressCount, available)
}

func handleAssignPrivateNatGatewayAddress(w http.ResponseWriter, r *http.Request) {
	natgw, ok := natGatewayAddressTarget(w, r)
	if !ok || ec2RefuseRegionalPrivateAddresses(w, natgw) {
		return
	}
	ips := ec2ParamList(r, "PrivateIpAddress")
	if len(ips) == 0 {
		count, _ := strconv.Atoi(r.FormValue("PrivateIpAddressCount"))
		if count == 0 {
			count = 1
		}
		for i := 0; i < count; i++ {
			ip, err := AllocateSubnetIP(natgw.SubnetId)
			if err != nil {
				ec2ErrorXML(w, "InsufficientFreeAddressesInSubnet", err.Error(), http.StatusBadRequest)
				return
			}
			ips = append(ips, ip)
		}
	}
	networkInterfaceID := natgw.NatGatewayAddresses[0].NetworkInterfaceId
	natGatewayAddressMutation(w, r, "AssignPrivateNatGatewayAddress", func(natgw *EC2NatGateway) {
		for _, ip := range ips {
			next := make([]EC2NatGatewayAddress, 0, len(natgw.NatGatewayAddresses)+1)
			next = append(next, natgw.NatGatewayAddresses...)
			next = append(next, EC2NatGatewayAddress{
				PrivateIp:          ip,
				NetworkInterfaceId: networkInterfaceID,
				IsPrimary:          false,
				Status:             "succeeded",
			})
			natgw.NatGatewayAddresses = next
		}
	})
}

func handleUnassignPrivateNatGatewayAddress(w http.ResponseWriter, r *http.Request) {
	if natgw, ok := natGatewayAddressTarget(w, r); !ok || ec2RefuseRegionalPrivateAddresses(w, natgw) {
		return
	}
	natGatewayAddressMutation(w, r, "UnassignPrivateNatGatewayAddress", func(natgw *EC2NatGateway) {
		drop := ec2ParamList(r, "PrivateIpAddress")
		next := make([]EC2NatGatewayAddress, 0, len(natgw.NatGatewayAddresses))
		for _, a := range natgw.NatGatewayAddresses {
			if a.IsPrimary || !ec2StrInValues(a.PrivateIp, drop) {
				next = append(next, a)
			}
		}
		natgw.NatGatewayAddresses = next
	})
}

func handleAssociateNatGatewayAddress(w http.ResponseWriter, r *http.Request) {
	natgw, ok := natGatewayAddressTarget(w, r)
	if !ok {
		return
	}
	if ec2NatAvailabilityMode(natgw) == "regional" {
		ec2AssociateRegionalNatGatewayAddress(w, r, natgw)
		return
	}
	allocs := ec2ParamList(r, "AllocationId")
	ips := ec2ParamList(r, "PrivateIpAddress")
	addresses := make([]EC2NatGatewayAddress, 0, len(allocs))
	for i, alloc := range allocs {
		publicIP := ""
		if elasticIP, found := ec2ElasticIPs.Get(alloc); found {
			publicIP = elasticIP.PublicIp
		}
		var privateIP string
		if i < len(ips) {
			privateIP = ips[i]
		} else {
			var err error
			privateIP, err = AllocateSubnetIP(natgw.SubnetId)
			if err != nil {
				ec2ErrorXML(w, "InsufficientFreeAddressesInSubnet", err.Error(), http.StatusBadRequest)
				return
			}
		}
		addresses = append(addresses, EC2NatGatewayAddress{
			AllocationId:       alloc,
			PublicIp:           publicIP,
			PrivateIp:          privateIP,
			NetworkInterfaceId: natgw.NatGatewayAddresses[0].NetworkInterfaceId,
			AssociationId:      ec2ID("eipassoc"),
			IsPrimary:          false,
			Status:             "succeeded",
		})
	}
	natGatewayAddressMutation(w, r, "AssociateNatGatewayAddress", func(natgw *EC2NatGateway) {
		for _, address := range addresses {
			next := make([]EC2NatGatewayAddress, 0, len(natgw.NatGatewayAddresses)+1)
			next = append(next, natgw.NatGatewayAddresses...)
			next = append(next, address)
			natgw.NatGatewayAddresses = next
		}
	})
}

func handleDisassociateNatGatewayAddress(w http.ResponseWriter, r *http.Request) {
	natgw, ok := natGatewayAddressTarget(w, r)
	if !ok {
		return
	}
	if ec2NatAvailabilityMode(natgw) == "regional" {
		ec2DisassociateRegionalNatGatewayAddress(w, r, natgw)
		return
	}
	natGatewayAddressMutation(w, r, "DisassociateNatGatewayAddress", func(natgw *EC2NatGateway) {
		assoc := ec2ParamList(r, "AssociationId")
		next := make([]EC2NatGatewayAddress, 0, len(natgw.NatGatewayAddresses))
		for _, a := range natgw.NatGatewayAddresses {
			if a.IsPrimary || !ec2StrInValues(a.AssociationId, assoc) {
				next = append(next, a)
			}
		}
		natgw.NatGatewayAddresses = next
	})
}

// Writes the error when the NAT gateway does not resolve.
func natGatewayAddressTarget(w http.ResponseWriter, r *http.Request) (EC2NatGateway, bool) {
	id := r.FormValue("NatGatewayId")
	natgw, ok := ec2NatGateways.Get(id)
	if !ok {
		ec2ErrorXML(w, "NatGatewayNotFound", fmt.Sprintf("The NAT gateway '%s' does not exist", id), http.StatusBadRequest)
		return EC2NatGateway{}, false
	}
	if len(natgw.NatGatewayAddresses) == 0 && ec2NatAvailabilityMode(natgw) != "regional" {
		ec2ErrorXML(w, "InvalidParameterValue", fmt.Sprintf("NAT gateway '%s' has no primary address", id), http.StatusBadRequest)
		return EC2NatGateway{}, false
	}
	return natgw, true
}

func natGatewayAddressMutation(w http.ResponseWriter, r *http.Request, action string, mutate func(*EC2NatGateway)) {
	natgw, ok := natGatewayAddressTarget(w, r)
	if !ok {
		return
	}
	id := natgw.NatGatewayId
	ec2NatGateways.Update(id, mutate)
	natgw, _ = ec2NatGateways.Get(id)
	ec2SyncNatGatewayInterface(natgw)
	writeNatGatewayAddressResponse(w, action, natgw)
}

func writeNatGatewayAddressResponse(w http.ResponseWriter, action string, natgw EC2NatGateway) {
	ec2WriteResponse(w, action, fmt.Sprintf("<natGatewayId>%s</natGatewayId>%s", natgw.NatGatewayId, natgwAddrSetXML(natgw)))
}

func handleAssociateTrunkInterface(w http.ResponseWriter, r *http.Request) {
	branch := r.FormValue("BranchInterfaceId")
	trunk := r.FormValue("TrunkInterfaceId")
	if branch == "" || trunk == "" {
		ec2ErrorXML(w, "MissingParameter", "The request must contain branchInterfaceId and trunkInterfaceId", http.StatusBadRequest)
		return
	}
	if _, ok := ec2NetworkInterfaces.Get(trunk); !ok {
		ec2ErrorXML(w, "InvalidNetworkInterfaceID.NotFound", fmt.Sprintf("The network interface ID '%s' does not exist", trunk), http.StatusBadRequest)
		return
	}
	if _, ok := ec2NetworkInterfaces.Get(branch); !ok {
		ec2ErrorXML(w, "InvalidNetworkInterfaceID.NotFound", fmt.Sprintf("The network interface ID '%s' does not exist", branch), http.StatusBadRequest)
		return
	}
	id := ec2ID("trunk-assoc")
	assoc := EC2TrunkInterfaceAssociation{
		AssociationId:     id,
		BranchInterfaceId: branch,
		TrunkInterfaceId:  trunk,
		InterfaceProtocol: "VLAN",
	}
	if v := r.FormValue("VlanId"); v != "" {
		assoc.VlanId, _ = strconv.Atoi(v)
		assoc.HasVlanId = true
		assoc.InterfaceProtocol = "VLAN"
	}
	if v := r.FormValue("GreKey"); v != "" {
		assoc.GreKey, _ = strconv.Atoi(v)
		assoc.HasGreKey = true
		assoc.InterfaceProtocol = "GRE"
	}
	ec2TrunkAssociations.Put(id, assoc)
	clientToken := r.FormValue("ClientToken")
	ec2WriteResponse(w, "AssociateTrunkInterface",
		fmt.Sprintf("<interfaceAssociation>%s</interfaceAssociation><clientToken>%s</clientToken>", trunkAssociationBodyXML(assoc), clientToken))
}

func handleDisassociateTrunkInterface(w http.ResponseWriter, r *http.Request) {
	id := r.FormValue("AssociationId")
	if !ec2TrunkAssociations.Delete(id) {
		ec2ErrorXML(w, "InvalidTrunkInterfaceAssociationID.NotFound", fmt.Sprintf("The trunk interface association ID '%s' does not exist", id), http.StatusBadRequest)
		return
	}
	ec2WriteResponse(w, "DisassociateTrunkInterface",
		fmt.Sprintf("<return>true</return><clientToken>%s</clientToken>", r.FormValue("ClientToken")))
}

func handleDescribeTrunkInterfaceAssociations(w http.ResponseWriter, r *http.Request) {
	ids := ec2ParamList(r, "AssociationId")
	var items strings.Builder
	for _, assoc := range ec2TrunkAssociations.List() {
		if len(ids) > 0 && !ec2StrInValues(assoc.AssociationId, ids) {
			continue
		}
		items.WriteString("<item>" + trunkAssociationBodyXML(assoc) + "</item>")
	}
	ec2WriteResponse(w, "DescribeTrunkInterfaceAssociations", "<interfaceAssociationSet>"+items.String()+"</interfaceAssociationSet>")
}

func trunkAssociationBodyXML(a EC2TrunkInterfaceAssociation) string {
	var b strings.Builder
	fmt.Fprintf(&b, "<associationId>%s</associationId><branchInterfaceId>%s</branchInterfaceId><trunkInterfaceId>%s</trunkInterfaceId><interfaceProtocol>%s</interfaceProtocol>",
		a.AssociationId, a.BranchInterfaceId, a.TrunkInterfaceId, a.InterfaceProtocol)
	if a.HasVlanId {
		fmt.Fprintf(&b, "<vlanId>%d</vlanId>", a.VlanId)
	}
	if a.HasGreKey {
		fmt.Fprintf(&b, "<greKey>%d</greKey>", a.GreKey)
	}
	b.WriteString(writeTagSetXML(a.Tags))
	return b.String()
}

func handleCreateCarrierGateway(w http.ResponseWriter, r *http.Request) {
	vpcID := r.FormValue("VpcId")
	if vpcID == "" {
		ec2ErrorXML(w, "MissingParameter", "The request must contain the parameter vpcId", http.StatusBadRequest)
		return
	}
	if _, ok := ec2Vpcs.Get(vpcID); !ok {
		ec2ErrorXML(w, "InvalidVpcID.NotFound", fmt.Sprintf("The vpc ID '%s' does not exist", vpcID), http.StatusBadRequest)
		return
	}
	id := ec2ID("cagw")
	cagw := EC2CarrierGateway{
		CarrierGatewayId: id,
		VpcId:            vpcID,
		State:            "available",
		OwnerId:          ec2Owner(),
		Tags:             parseTags(r),
	}
	ec2CarrierGateways.Put(id, cagw)
	ec2WriteResponse(w, "CreateCarrierGateway", "<carrierGateway>"+carrierGatewayBodyXML(cagw)+"</carrierGateway>")
}

func handleDeleteCarrierGateway(w http.ResponseWriter, r *http.Request) {
	id := r.FormValue("CarrierGatewayId")
	cagw, ok := ec2CarrierGateways.Get(id)
	if !ok {
		ec2ErrorXML(w, "InvalidCarrierGatewayID.NotFound", fmt.Sprintf("The carrier gateway ID '%s' does not exist", id), http.StatusBadRequest)
		return
	}
	cagw.State = "deleted"
	ec2CarrierGateways.Delete(id)
	ec2WriteResponse(w, "DeleteCarrierGateway", "<carrierGateway>"+carrierGatewayBodyXML(cagw)+"</carrierGateway>")
}

func handleDescribeCarrierGateways(w http.ResponseWriter, r *http.Request) {
	ids := ec2ParamList(r, "CarrierGatewayId")
	filters := ec2Filters(r)
	var items strings.Builder
	for _, cagw := range ec2CarrierGateways.List() {
		if len(ids) > 0 && !ec2StrInValues(cagw.CarrierGatewayId, ids) {
			continue
		}
		if !carrierGatewayMatchesFilters(cagw, filters) {
			continue
		}
		items.WriteString("<item>" + carrierGatewayBodyXML(cagw) + "</item>")
	}
	ec2WriteResponse(w, "DescribeCarrierGateways", "<carrierGatewaySet>"+items.String()+"</carrierGatewaySet>")
}

func carrierGatewayMatchesFilters(cagw EC2CarrierGateway, filters map[string][]string) bool {
	return ec2MatchFieldFilters(filters, map[string]string{
		"carrier-gateway-id": cagw.CarrierGatewayId,
		"vpc-id":             cagw.VpcId,
		"state":              cagw.State,
	}, cagw.Tags)
}

func carrierGatewayBodyXML(c EC2CarrierGateway) string {
	return fmt.Sprintf("<carrierGatewayId>%s</carrierGatewayId><vpcId>%s</vpcId><state>%s</state><ownerId>%s</ownerId>%s",
		c.CarrierGatewayId, c.VpcId, c.State, c.OwnerId, writeTagSetXML(c.Tags))
}

func handleCreateCoipPool(w http.ResponseWriter, r *http.Request) {
	lgwRouteTable := r.FormValue("LocalGatewayRouteTableId")
	if lgwRouteTable == "" {
		ec2ErrorXML(w, "MissingParameter", "The request must contain the parameter localGatewayRouteTableId", http.StatusBadRequest)
		return
	}
	id := ec2ID("coip-pool")
	pool := EC2CoipPool{
		PoolId:                   id,
		PoolArn:                  awsARNOf("ec2", awsRegion(), ec2Owner(), fmt.Sprintf("coip-pool/%s", id)),
		LocalGatewayRouteTableId: lgwRouteTable,
		Tags:                     parseTags(r),
	}
	ec2CoipPools.Put(id, pool)
	ec2WriteResponse(w, "CreateCoipPool", "<coipPool>"+coipPoolBodyXML(pool)+"</coipPool>")
}

func handleDeleteCoipPool(w http.ResponseWriter, r *http.Request) {
	id := r.FormValue("CoipPoolId")
	pool, ok := ec2CoipPools.Get(id)
	if !ok {
		ec2ErrorXML(w, "InvalidCoipPoolID.NotFound", fmt.Sprintf("The COIP pool ID '%s' does not exist", id), http.StatusBadRequest)
		return
	}
	ec2CoipPools.Delete(id)
	ec2WriteResponse(w, "DeleteCoipPool", "<coipPool>"+coipPoolBodyXML(pool)+"</coipPool>")
}

func handleDescribeCoipPools(w http.ResponseWriter, r *http.Request) {
	ids := ec2ParamList(r, "PoolId")
	var items strings.Builder
	for _, pool := range ec2CoipPools.List() {
		if len(ids) > 0 && !ec2StrInValues(pool.PoolId, ids) {
			continue
		}
		items.WriteString("<item>" + coipPoolBodyXML(pool) + "</item>")
	}
	ec2WriteResponse(w, "DescribeCoipPools", "<coipPoolSet>"+items.String()+"</coipPoolSet>")
}

func handleGetCoipPoolUsage(w http.ResponseWriter, r *http.Request) {
	id := r.FormValue("PoolId")
	pool, ok := ec2CoipPools.Get(id)
	if !ok {
		ec2ErrorXML(w, "InvalidCoipPoolID.NotFound", fmt.Sprintf("The COIP pool ID '%s' does not exist", id), http.StatusBadRequest)
		return
	}
	ec2WriteResponse(w, "GetCoipPoolUsage",
		fmt.Sprintf("<coipPoolId>%s</coipPoolId><coipAddressUsageSet/><localGatewayRouteTableId>%s</localGatewayRouteTableId>",
			pool.PoolId, pool.LocalGatewayRouteTableId))
}

func coipPoolBodyXML(p EC2CoipPool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "<poolId>%s</poolId>", p.PoolId)
	b.WriteString("<poolCidrSet>")
	for _, c := range p.PoolCidrs {
		fmt.Fprintf(&b, "<item>%s</item>", c)
	}
	b.WriteString("</poolCidrSet>")
	fmt.Fprintf(&b, "<localGatewayRouteTableId>%s</localGatewayRouteTableId>", p.LocalGatewayRouteTableId)
	b.WriteString(writeTagSetXML(p.Tags))
	fmt.Fprintf(&b, "<poolArn>%s</poolArn>", p.PoolArn)
	return b.String()
}

func handleCreateNetworkInterfacePermission(w http.ResponseWriter, r *http.Request) {
	eniID := r.FormValue("NetworkInterfaceId")
	if eniID == "" {
		ec2ErrorXML(w, "MissingParameter", "The request must contain the parameter networkInterfaceId", http.StatusBadRequest)
		return
	}
	if _, ok := ec2NetworkInterfaces.Get(eniID); !ok {
		ec2ErrorXML(w, "InvalidNetworkInterfaceID.NotFound", fmt.Sprintf("The network interface ID '%s' does not exist", eniID), http.StatusBadRequest)
		return
	}
	id := ec2ID("eni-perm")
	perm := EC2NetworkInterfacePermission{
		NetworkInterfacePermissionId: id,
		NetworkInterfaceId:           eniID,
		AwsAccountId:                 r.FormValue("AwsAccountId"),
		AwsService:                   r.FormValue("AwsService"),
		Permission:                   r.FormValue("Permission"),
		State:                        "granted",
	}
	ec2EniPermissions.Put(id, perm)
	ec2WriteResponse(w, "CreateNetworkInterfacePermission", "<interfacePermission>"+eniPermissionBodyXML(perm)+"</interfacePermission>")
}

func handleDeleteNetworkInterfacePermission(w http.ResponseWriter, r *http.Request) {
	id := r.FormValue("NetworkInterfacePermissionId")
	if !ec2EniPermissions.Delete(id) {
		ec2ErrorXML(w, "InvalidNetworkInterfacePermissionId.NotFound", fmt.Sprintf("The network interface permission ID '%s' does not exist", id), http.StatusBadRequest)
		return
	}
	ec2ReturnResponse(w, "DeleteNetworkInterfacePermission")
}

func handleDescribeNetworkInterfacePermissions(w http.ResponseWriter, r *http.Request) {
	ids := ec2ParamList(r, "NetworkInterfacePermissionId")
	var items strings.Builder
	for _, perm := range ec2EniPermissions.List() {
		if len(ids) > 0 && !ec2StrInValues(perm.NetworkInterfacePermissionId, ids) {
			continue
		}
		items.WriteString("<item>" + eniPermissionBodyXML(perm) + "</item>")
	}
	ec2WriteResponse(w, "DescribeNetworkInterfacePermissions", "<networkInterfacePermissions>"+items.String()+"</networkInterfacePermissions>")
}

func eniPermissionBodyXML(p EC2NetworkInterfacePermission) string {
	var b strings.Builder
	fmt.Fprintf(&b, "<networkInterfacePermissionId>%s</networkInterfacePermissionId><networkInterfaceId>%s</networkInterfaceId>",
		p.NetworkInterfacePermissionId, p.NetworkInterfaceId)
	if p.AwsAccountId != "" {
		fmt.Fprintf(&b, "<awsAccountId>%s</awsAccountId>", p.AwsAccountId)
	}
	if p.AwsService != "" {
		fmt.Fprintf(&b, "<awsService>%s</awsService>", p.AwsService)
	}
	fmt.Fprintf(&b, "<permission>%s</permission>", p.Permission)
	b.WriteString("<permissionState>")
	fmt.Fprintf(&b, "<state>%s</state>", p.State)
	if p.StatusMessage != "" {
		fmt.Fprintf(&b, "<statusMessage>%s</statusMessage>", p.StatusMessage)
	}
	b.WriteString("</permissionState>")
	return b.String()
}

func handleEnableVgwRoutePropagation(w http.ResponseWriter, r *http.Request) {
	setVgwRoutePropagation(w, r, "EnableVgwRoutePropagation", true)
}

func handleDisableVgwRoutePropagation(w http.ResponseWriter, r *http.Request) {
	setVgwRoutePropagation(w, r, "DisableVgwRoutePropagation", false)
}

// Enabling records a propagated route (origin EnableVgwRoutePropagation) on
// the table; disabling removes those routes.
func setVgwRoutePropagation(w http.ResponseWriter, r *http.Request, action string, enable bool) {
	gatewayID := r.FormValue("GatewayId")
	routeTableID := r.FormValue("RouteTableId")
	if gatewayID == "" || routeTableID == "" {
		ec2ErrorXML(w, "MissingParameter", "The request must contain gatewayId and routeTableId", http.StatusBadRequest)
		return
	}
	if _, ok := ec2RouteTables.Get(routeTableID); !ok {
		ec2ErrorXML(w, "InvalidRouteTableID.NotFound", fmt.Sprintf("The route table ID '%s' does not exist", routeTableID), http.StatusBadRequest)
		return
	}
	ec2RouteTables.Update(routeTableID, func(rt *EC2RouteTable) {
		next := make([]EC2Route, 0, len(rt.Routes))
		for _, route := range rt.Routes {
			if route.GatewayId == gatewayID && route.Origin == "EnableVgwRoutePropagation" {
				continue
			}
			next = append(next, route)
		}
		if enable {
			next = append(next, EC2Route{GatewayId: gatewayID, State: "active", Origin: "EnableVgwRoutePropagation"})
		}
		rt.Routes = next
	})
	// The output is smithy.api#Unit, but the EC2 wire still answers
	// <return>true</return>.
	ec2ReturnResponse(w, action)
}

func handleCreateVpnConcentrator(w http.ResponseWriter, r *http.Request) {
	concType := r.FormValue("Type")
	if concType == "" {
		ec2ErrorXML(w, "MissingParameter", "The request must contain the parameter type", http.StatusBadRequest)
		return
	}
	tgwID := r.FormValue("TransitGatewayId")
	id := ec2ID("vpncon")
	conc := EC2VpnConcentrator{
		VpnConcentratorId: id,
		State:             "available",
		TransitGatewayId:  tgwID,
		Type:              concType,
		Tags:              parseTags(r),
	}
	if tgwID != "" {
		conc.TransitGatewayAttachmentId = ec2ID("tgw-attach")
	}
	ec2VpnConcentrators.Put(id, conc)
	ec2WriteResponse(w, "CreateVpnConcentrator", "<vpnConcentrator>"+vpnConcentratorBodyXML(conc)+"</vpnConcentrator>")
}

func handleDeleteVpnConcentrator(w http.ResponseWriter, r *http.Request) {
	id := r.FormValue("VpnConcentratorId")
	if !ec2VpnConcentrators.Delete(id) {
		ec2ErrorXML(w, "InvalidVpnConcentratorID.NotFound", fmt.Sprintf("The VPN concentrator ID '%s' does not exist", id), http.StatusBadRequest)
		return
	}
	ec2ReturnResponse(w, "DeleteVpnConcentrator")
}

func handleDescribeVpnConcentrators(w http.ResponseWriter, r *http.Request) {
	ids := ec2ParamList(r, "VpnConcentratorId")
	var items strings.Builder
	for _, conc := range ec2VpnConcentrators.List() {
		if len(ids) > 0 && !ec2StrInValues(conc.VpnConcentratorId, ids) {
			continue
		}
		items.WriteString("<item>" + vpnConcentratorBodyXML(conc) + "</item>")
	}
	ec2WriteResponse(w, "DescribeVpnConcentrators", "<vpnConcentratorSet>"+items.String()+"</vpnConcentratorSet>")
}

func vpnConcentratorBodyXML(c EC2VpnConcentrator) string {
	var b strings.Builder
	fmt.Fprintf(&b, "<vpnConcentratorId>%s</vpnConcentratorId><state>%s</state>", c.VpnConcentratorId, c.State)
	if c.TransitGatewayId != "" {
		fmt.Fprintf(&b, "<transitGatewayId>%s</transitGatewayId>", c.TransitGatewayId)
	}
	if c.TransitGatewayAttachmentId != "" {
		fmt.Fprintf(&b, "<transitGatewayAttachmentId>%s</transitGatewayAttachmentId>", c.TransitGatewayAttachmentId)
	}
	fmt.Fprintf(&b, "<type>%s</type>", c.Type)
	b.WriteString(writeTagSetXML(c.Tags))
	return b.String()
}

func handleModifyManagedPrefixList(w http.ResponseWriter, r *http.Request) {
	id := r.FormValue("PrefixListId")
	if _, ok := ec2ManagedPrefixLists.Get(id); !ok {
		ec2ErrorXML(w, "InvalidPrefixListID.NotFound", fmt.Sprintf("The prefix list ID '%s' does not exist", id), http.StatusBadRequest)
		return
	}

	var addEntries []EC2PrefixListEntry
	for i := 1; ; i++ {
		cidr := r.FormValue(fmt.Sprintf("AddEntry.%d.Cidr", i))
		if cidr == "" {
			break
		}
		addEntries = append(addEntries, EC2PrefixListEntry{Cidr: cidr, Description: r.FormValue(fmt.Sprintf("AddEntry.%d.Description", i))})
	}
	var removeCidrs []string
	for i := 1; ; i++ {
		cidr := r.FormValue(fmt.Sprintf("RemoveEntry.%d.Cidr", i))
		if cidr == "" {
			break
		}
		removeCidrs = append(removeCidrs, cidr)
	}
	newName := r.FormValue("PrefixListName")
	newMax, hasMax := 0, false
	if v := r.FormValue("MaxEntries"); v != "" {
		newMax, _ = strconv.Atoi(v)
		hasMax = true
	}

	ec2ManagedPrefixLists.Update(id, func(p *EC2ManagedPrefixList) {
		if newName != "" {
			p.PrefixListName = newName
		}
		if hasMax {
			p.MaxEntries = newMax
		}
		if len(removeCidrs) > 0 {
			kept := make([]EC2PrefixListEntry, 0, len(p.Entries))
			for _, e := range p.Entries {
				if !ec2StrInValues(e.Cidr, removeCidrs) {
					kept = append(kept, e)
				}
			}
			p.Entries = kept
		}
		if len(addEntries) > 0 {
			p.Entries = append(append([]EC2PrefixListEntry{}, p.Entries...), addEntries...)
		}
		// A modification advances the version, which clients use for
		// CurrentVersion-based optimistic concurrency.
		p.Version++
		p.State = "modify-complete"
	})
	pl, _ := ec2ManagedPrefixLists.Get(id)
	ec2WriteResponse(w, "ModifyManagedPrefixList", "<prefixList>"+managedPrefixListBodyXML(pl)+"</prefixList>")
}
