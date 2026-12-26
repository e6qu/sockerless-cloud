package main

import (
	"testing"
)

func TestIMDSAnswersAnInterfacesIPv6Addresses(t *testing.T) {
	swapInFreshStore(t, &ec2Vpcs)
	swapInFreshStore(t, &ec2Subnets)
	swapInFreshStore(t, &ec2NetworkInterfaces)
	swapInFreshStore(t, &ec2VpcCidrAssocs)
	swapInFreshStore(t, &ec2ElasticIPs)
	ec2Vpcs.Put("vpc-1", EC2Vpc{VpcId: "vpc-1", CidrBlock: "10.9.0.0/16"})
	ec2VpcCidrAssocs.Put("vpc-cidr-assoc-1", EC2VpcCidrAssoc{AssociationId: "vpc-cidr-assoc-1", VpcId: "vpc-1", Ipv6CidrBlock: "2600:1f18:4:500::/56"})
	ec2Subnets.Put("subnet-1", EC2Subnet{SubnetId: "subnet-1", VpcId: "vpc-1", CidrBlock: "10.9.1.0/24", Ipv6CidrBlock: "2600:1f18:4:501::/64"})
	eni := EC2NetworkInterface{NetworkInterfaceId: "eni-1", SubnetId: "subnet-1", VpcId: "vpc-1", PrivateIpAddress: "10.9.1.10",
		Ipv6Addresses: []string{"2600:1f18:4:501::10", "2600:1f18:4:501::11"}, InstanceId: "i-1"}
	ec2NetworkInterfaces.Put(eni.NetworkInterfaceId, eni)
	inst := EC2Instance{InstanceId: "i-1", NetworkInterfaceId: "eni-1", SubnetId: "subnet-1", VpcId: "vpc-1", PrivateIpAddress: "10.9.1.10"}

	keys := imdsInterfaceKeys(inst, eni)
	for key, want := range map[string]string{
		"ipv6s":                   "2600:1f18:4:501::10\n2600:1f18:4:501::11",
		"subnet-ipv6-cidr-blocks": "2600:1f18:4:501::/64",
		"vpc-ipv6-cidr-blocks":    "2600:1f18:4:500::/56",
	} {
		if keys[key] != want {
			t.Errorf("%s = %q, want %q", key, keys[key], want)
		}
	}
	if got, ok := imdsIPv6(inst); !ok || got != "2600:1f18:4:501::10" {
		t.Errorf("ipv6 = %q, %v; want the first address", got, ok)
	}

	eni.Ipv6Addresses = nil
	ec2NetworkInterfaces.Put(eni.NetworkInterfaceId, eni)
	if _, ok := imdsIPv6(inst); ok {
		t.Error("an instance without an IPv6 address answers ipv6")
	}
	if _, ok := imdsInterfaceKeys(inst, eni)["ipv6s"]; ok {
		t.Error("an interface without IPv6 addresses lists ipv6s")
	}
}
