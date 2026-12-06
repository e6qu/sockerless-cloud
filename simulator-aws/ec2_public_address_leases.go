package main

import "github.com/e6qu/sockerless-cloud/sim/ipam"

// Lease again every public address the stored Elastic IP addresses and NAT
// gateways hold, under the allocation that reserved it, before the simulator
// allocates another.
func ec2RestorePublicAddressLeases() {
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
