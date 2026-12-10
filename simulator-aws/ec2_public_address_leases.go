package main

import (
	"encoding/binary"
	"net"

	"github.com/e6qu/sockerless-cloud/sim/ipam"
)

// Lease again every public address the stored Elastic IP addresses, NAT
// gateways and Amazon-owned IPAM pool CIDRs hold, under the allocation that
// reserved it, before the simulator allocates another.
func ec2RestorePublicAddressLeases() {
	if ec2IpamPools != nil {
		for _, pool := range ec2IpamPools.List() {
			for _, c := range pool.Cidrs {
				ec2RestoreIpamBlock(c)
			}
		}
	}
	if ec2ElasticIPs != nil {
		for _, eip := range ec2ElasticIPs.List() {
			ipam.RestoreAWSPublicIPv4(eip.AllocationId, eip.PublicIp)
		}
	}
	if ec2NatGateways != nil {
		for _, natgw := range ec2NatGateways.List() {
			for _, address := range natgw.NatGatewayAddresses {
				ipam.RestoreAWSPublicIPv4(address.AllocationId, address.PublicIp)
			}
		}
	}
}

func ec2RestoreIpamBlock(c EC2IpamPoolCidr) {
	if !c.AmazonOwned || c.State != "provisioned" {
		return
	}
	for _, ip := range ec2IPv4CidrAddresses(c.Cidr) {
		ipam.RestoreAWSPublicIPv4(c.IpamPoolCidrId, ip.String())
	}
}

func ec2IPv4CidrAddresses(cidr string) []net.IP {
	_, n, err := net.ParseCIDR(cidr)
	if err != nil || n.IP.To4() == nil {
		return nil
	}
	ones, _ := n.Mask.Size()
	start := binary.BigEndian.Uint32(n.IP.To4())
	ips := make([]net.IP, 0, 1<<(32-ones))
	for k := uint32(0); k < uint32(1)<<(32-ones); k++ {
		ip := make(net.IP, 4)
		binary.BigEndian.PutUint32(ip, start+k)
		ips = append(ips, ip)
	}
	return ips
}
