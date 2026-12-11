package main

import (
	"encoding/binary"
	"fmt"
	"net"
	"net/http"
	"sync"

	"github.com/e6qu/sockerless-cloud/sim/ipam"
)

// ec2AddressSource is where an Elastic IP address came from: the pool
// AllocateAddress reports and, for an IPAM pool, the allocation that holds the
// address there.
type ec2AddressSource struct {
	ip                   string
	pool                 string
	ipamPoolAllocationID string
}

type ec2AddressRefusal struct {
	code, message string
	status        int
}

// ec2PoolAddressMu keeps two allocations from choosing the same address of a
// public IPv4 pool or an IPAM pool.
var ec2PoolAddressMu sync.Mutex

// ec2AllocateAddressSource picks the address AllocateAddress hands out: from
// the IPAM pool IpamPoolId names, from the public IPv4 pool PublicIpv4Pool
// names, or from Amazon's pool, and Address chooses one address of the pool.
func ec2AllocateAddressSource(r *http.Request, allocID string) (ec2AddressSource, *ec2AddressRefusal) {
	var requested net.IP
	if address := r.FormValue("Address"); address != "" {
		requested = net.ParseIP(address).To4()
		if requested == nil {
			return ec2AddressSource{}, &ec2AddressRefusal{"InvalidAddress.Malformed",
				fmt.Sprintf("The specified IP address '%s' is not valid.", address), http.StatusBadRequest}
		}
	}
	ec2PoolAddressMu.Lock()
	defer ec2PoolAddressMu.Unlock()
	if poolID := r.FormValue("IpamPoolId"); poolID != "" {
		return ec2AddressFromIpamPool(poolID, requested, allocID)
	}
	poolID := r.FormValue("PublicIpv4Pool")
	if poolID == "" && requested != nil {
		poolID = ec2PublicIpv4PoolHolding(requested)
	}
	if poolID != "" && poolID != "amazon" {
		return ec2AddressFromPublicIpv4Pool(poolID, requested)
	}
	ip, err := ipam.ReserveAWSPublicIPv4(allocID, requested)
	if err != nil {
		if requested != nil {
			return ec2AddressSource{}, &ec2AddressRefusal{"InvalidAddress.NotFound",
				fmt.Sprintf("Address '%s' not found.", requested), http.StatusBadRequest}
		}
		return ec2AddressSource{}, &ec2AddressRefusal{"AddressLimitExceeded",
			fmt.Sprintf("failed to reserve real public IPv4 lease: %v", err), http.StatusServiceUnavailable}
	}
	return ec2AddressSource{ip: ip.String(), pool: "amazon"}, nil
}

func ec2InsufficientAddresses() *ec2AddressRefusal {
	return &ec2AddressRefusal{"InsufficientAddressCapacity",
		"Not enough available addresses to satisfy your minimum request.", http.StatusInternalServerError}
}

func ec2AddressFromIpamPool(poolID string, requested net.IP, allocID string) (ec2AddressSource, *ec2AddressRefusal) {
	pool, ok := ec2IpamPools.Get(poolID)
	if !ok {
		return ec2AddressSource{}, &ec2AddressRefusal{"InvalidIpamPoolId.NotFound",
			fmt.Sprintf("The ipam pool ID '%s' does not exist", poolID), http.StatusBadRequest}
	}
	if pool.IpamScopeType != "public" || pool.AddressFamily != "ipv4" {
		return ec2AddressSource{}, &ec2AddressRefusal{"InvalidParameterValue",
			fmt.Sprintf("The IPAM pool '%s' is not a public IPv4 pool.", poolID), http.StatusBadRequest}
	}
	var cidr string
	if requested != nil {
		cidr = requested.String() + "/32"
		if !ec2IpamPoolProvisions(pool, requested) || ipamCidrTaken(pool, cidr) {
			return ec2AddressSource{}, &ec2AddressRefusal{"InvalidAddress.NotFound",
				fmt.Sprintf("Address '%s' not found.", requested), http.StatusBadRequest}
		}
	} else if cidr = ipamCarveCidr(pool, 32); cidr == "" {
		return ec2AddressSource{}, ec2InsufficientAddresses()
	}
	ip, _, _ := net.ParseCIDR(cidr)
	return ec2AddressSource{
		ip:                   ip.String(),
		pool:                 poolID,
		ipamPoolAllocationID: ec2IpamAllocateTo(poolID, cidr, "eip", allocID),
	}, nil
}

func ec2IpamPoolProvisions(pool EC2IpamPool, ip net.IP) bool {
	for _, c := range pool.Cidrs {
		if _, n, err := net.ParseCIDR(c.Cidr); err == nil && n.Contains(ip) {
			return true
		}
	}
	return false
}

func ec2AddressFromPublicIpv4Pool(poolID string, requested net.IP) (ec2AddressSource, *ec2AddressRefusal) {
	pool, ok := ec2PublicIpv4Pools.Get(poolID)
	if !ok {
		return ec2AddressSource{}, &ec2AddressRefusal{"InvalidPublicIpv4PoolID.NotFound",
			fmt.Sprintf("The pool ID '%s' does not exist", poolID), http.StatusBadRequest}
	}
	held := ec2PublicIpv4PoolHeld(poolID)
	if requested != nil {
		if !ec2PoolRangesContain(pool.Ranges, requested) || held[requested.String()] {
			return ec2AddressSource{}, &ec2AddressRefusal{"InvalidAddress.NotFound",
				fmt.Sprintf("Address '%s' not found.", requested), http.StatusBadRequest}
		}
		return ec2AddressSource{ip: requested.String(), pool: poolID}, nil
	}
	for _, rng := range pool.Ranges {
		first := net.ParseIP(rng.FirstAddress).To4()
		if first == nil {
			continue
		}
		base := binary.BigEndian.Uint32(first)
		for i := 0; i < rng.AddressCount; i++ {
			ip := make(net.IP, 4)
			binary.BigEndian.PutUint32(ip, base+uint32(i))
			if !held[ip.String()] {
				return ec2AddressSource{ip: ip.String(), pool: poolID}, nil
			}
		}
	}
	return ec2AddressSource{}, ec2InsufficientAddresses()
}

// ec2PublicIpv4PoolHeld is the set of the pool's addresses Elastic IP
// addresses hold.
func ec2PublicIpv4PoolHeld(poolID string) map[string]bool {
	held := map[string]bool{}
	for _, eip := range ec2ElasticIPs.List() {
		if eip.PublicIpv4Pool == poolID {
			held[eip.PublicIp] = true
		}
	}
	return held
}

func ec2PoolRangesContain(ranges []EC2PublicIpv4PoolRange, ip net.IP) bool {
	for _, rng := range ranges {
		if ec2PoolRangeContains(rng, ip) {
			return true
		}
	}
	return false
}

func ec2PoolRangeContains(rng EC2PublicIpv4PoolRange, ip net.IP) bool {
	first, last := net.ParseIP(rng.FirstAddress).To4(), net.ParseIP(rng.LastAddress).To4()
	ip = ip.To4()
	if first == nil || last == nil || ip == nil {
		return false
	}
	n := binary.BigEndian.Uint32(ip)
	return n >= binary.BigEndian.Uint32(first) && n <= binary.BigEndian.Uint32(last)
}

func ec2PublicIpv4PoolHolding(ip net.IP) string {
	for _, pool := range ec2PublicIpv4Pools.List() {
		if ec2PoolRangesContain(pool.Ranges, ip) {
			return pool.PoolId
		}
	}
	return ""
}

// ec2PoolRangeAvailable counts the range's addresses no Elastic IP address
// holds.
func ec2PoolRangeAvailable(rng EC2PublicIpv4PoolRange, held map[string]bool) int {
	used := 0
	for address := range held {
		if ec2PoolRangeContains(rng, net.ParseIP(address)) {
			used++
		}
	}
	return rng.AddressCount - used
}

// ec2NatGatewayHolding is the NAT gateway address that holds the Elastic IP
// allocation; DescribeAddresses shows its association as the address's own.
func ec2NatGatewayHolding(allocID string) (EC2NatGatewayAddress, bool) {
	for _, natgw := range ec2NatGateways.List() {
		if natgw.State == "deleted" || natgw.State == "failed" {
			continue
		}
		for _, a := range natgw.NatGatewayAddresses {
			if a.AllocationId == allocID && a.Status != "failed" {
				return a, true
			}
		}
	}
	return EC2NatGatewayAddress{}, false
}

func ec2ElasticIPView(e EC2ElasticIP) EC2ElasticIP {
	if e.AssociationId != "" {
		return e
	}
	if a, ok := ec2NatGatewayHolding(e.AllocationId); ok {
		e.AssociationId, e.NetworkInterfaceId, e.PrivateIpAddress = a.AssociationId, a.NetworkInterfaceId, a.PrivateIp
	}
	return e
}

func ec2ElasticIPViews() []EC2ElasticIP {
	eips := ec2ElasticIPs.List()
	for i := range eips {
		eips[i] = ec2ElasticIPView(eips[i])
	}
	return eips
}
