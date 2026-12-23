package main

import (
	"slices"
	"testing"

	"github.com/miekg/dns"
)

// An available execute-api interface endpoint's Regional name answers with
// every interface's address and each zonal name with its zone's, wherever
// the query comes from. With private DNS on, its VPC, and only its VPC,
// resolves the service's public name and every name under it to the
// endpoint, and a private zone's alias to the endpoint's name follows it.
func TestRoute53AnswersInterfaceEndpointNames(t *testing.T) {
	t.Setenv(route53UpstreamOverride, "127.0.0.1:1")
	srv := withRoute53Resolver(t)
	ec2Subnets.Put("subnet-a", EC2Subnet{SubnetId: "subnet-a", VpcId: "vpc-1", AvailabilityZone: "us-east-1a"})
	ec2Subnets.Put("subnet-b", EC2Subnet{SubnetId: "subnet-b", VpcId: "vpc-1", AvailabilityZone: "us-east-1b"})
	ec2NetworkInterfaces.Put("eni-a", EC2NetworkInterface{NetworkInterfaceId: "eni-a", SubnetId: "subnet-a", VpcId: "vpc-1", PrivateIpAddress: "10.0.1.4"})
	ec2NetworkInterfaces.Put("eni-b", EC2NetworkInterface{NetworkInterfaceId: "eni-b", SubnetId: "subnet-b", VpcId: "vpc-1", PrivateIpAddress: "10.0.2.4"})
	ec2VpcEndpoints.Put("vpce-1", EC2VpcEndpoint{
		VpcEndpointId: "vpce-1", VpcEndpointType: "Interface", VpcId: "vpc-1", State: "Available",
		ServiceName: "com.amazonaws." + awsRegion() + ".execute-api", PrivateDnsEnabled: true,
		DnsLabel: "vpce-1-abcd1234", NetworkInterfaceIds: []string{"eni-a", "eni-b"}, SubnetIds: []string{"subnet-a", "subnet-b"},
	})
	sorted := func(ips []string) []string { slices.Sort(ips); return ips }
	both := []string{"10.0.1.4", "10.0.2.4"}

	regional := "vpce-1-abcd1234.execute-api." + awsRegion() + ".vpce.amazonaws.com"
	if got := sorted(onlyA(t, askRoute53(t, srv, regional, dns.TypeA))); !slices.Equal(got, both) {
		t.Fatalf("the Regional name outside every VPC: %v", got)
	}
	zonal := "vpce-1-abcd1234-us-east-1b.execute-api." + awsRegion() + ".vpce.amazonaws.com"
	if got := onlyA(t, askRoute53(t, srv, zonal, dns.TypeA)); !slices.Equal(got, []string{"10.0.2.4"}) {
		t.Fatalf("the zonal name answers its zone's interface: %v", got)
	}

	apiName := "a1b2c3d4e5.execute-api." + awsRegion() + ".amazonaws.com"
	for _, name := range []string{apiName, "execute-api." + awsRegion() + ".amazonaws.com"} {
		if got := sorted(onlyA(t, askRoute53Network(t, srv, "vpc-1-net", name, dns.TypeA))); !slices.Equal(got, both) {
			t.Fatalf("private DNS inside the endpoint's VPC answers %s with the endpoint: %v", name, got)
		}
	}
	if resp := askRoute53Network(t, srv, "vpc-2-net", apiName, dns.TypeA); resp.Rcode != dns.RcodeServerFailure {
		t.Fatalf("another VPC recurses for the API's name: %v", resp)
	}
	if resp := askRoute53(t, srv, apiName, dns.TypeA); resp.Rcode != dns.RcodeServerFailure {
		t.Fatalf("outside every VPC the API's name is recursed for: %v", resp)
	}

	putRoute53Zone(t, "ZORDERS", "orders.example.test.", true, []string{"vpc-1"},
		R53ResourceRecordSet{Name: "orders.example.test.", Type: "A", AliasTarget: &R53AliasTarget{DNSName: regional + "."}})
	if got := sorted(onlyA(t, askRoute53Network(t, srv, "vpc-1-net", "orders.example.test", dns.TypeA))); !slices.Equal(got, both) {
		t.Fatalf("an alias to the endpoint's name answers with its addresses: %v", got)
	}

	ec2VpcEndpoints.Update("vpce-1", func(ep *EC2VpcEndpoint) { ep.PrivateDnsEnabled = false })
	if resp := askRoute53Network(t, srv, "vpc-1-net", apiName, dns.TypeA); resp.Rcode != dns.RcodeServerFailure {
		t.Fatalf("without private DNS the VPC recurses for the API's name: %v", resp)
	}
}

// A dual-stack endpoint's names answer A, AAAA or both as its DNS record IP
// type says, the endpoint's own names and its private DNS names alike.
func TestEndpointNamesAnswerByDNSRecordIPType(t *testing.T) {
	t.Setenv(route53UpstreamOverride, "127.0.0.1:1")
	srv := withRoute53Resolver(t)
	ec2Subnets.Put("subnet-a", EC2Subnet{SubnetId: "subnet-a", VpcId: "vpc-1", AvailabilityZone: "us-east-1a"})
	ec2NetworkInterfaces.Put("eni-a", EC2NetworkInterface{NetworkInterfaceId: "eni-a", SubnetId: "subnet-a", VpcId: "vpc-1",
		PrivateIpAddress: "10.0.1.4", Ipv6Addresses: []string{"2600:1f00:1:100::4"}})
	ec2VpcEndpoints.Put("vpce-1", EC2VpcEndpoint{
		VpcEndpointId: "vpce-1", VpcEndpointType: "Interface", VpcId: "vpc-1", State: "Available",
		ServiceName: "com.amazonaws." + awsRegion() + ".execute-api", PrivateDnsEnabled: true,
		DnsLabel: "vpce-1-abcd1234", NetworkInterfaceIds: []string{"eni-a"}, SubnetIds: []string{"subnet-a"},
		IpAddressType: "dualstack",
	})
	aaaa := func(resp *dns.Msg) []string {
		var out []string
		for _, rr := range resp.Answer {
			if r, ok := rr.(*dns.AAAA); ok {
				out = append(out, r.AAAA.String())
			}
		}
		return out
	}
	regional := "vpce-1-abcd1234.execute-api." + awsRegion() + ".vpce.amazonaws.com"
	private := "execute-api." + awsRegion() + ".amazonaws.com"
	v4, v6 := []string{"10.0.1.4"}, []string{"2600:1f00:1:100::4"}
	for _, tc := range []struct {
		recordType  string
		a, aaaaWant []string
	}{
		{"dualstack", v4, v6},
		{"ipv4", v4, nil},
		{"ipv6", nil, v6},
		{"service-defined", v4, nil},
	} {
		ec2VpcEndpoints.Update("vpce-1", func(ep *EC2VpcEndpoint) { ep.DnsOptions.DnsRecordIpType = tc.recordType })
		for _, ask := range []func(uint16) *dns.Msg{
			func(q uint16) *dns.Msg { return askRoute53(t, srv, regional, q) },
			func(q uint16) *dns.Msg { return askRoute53Network(t, srv, "vpc-1-net", private, q) },
		} {
			if got := onlyA(t, ask(dns.TypeA)); !slices.Equal(got, tc.a) {
				t.Fatalf("%s: A answers %v, want %v", tc.recordType, got, tc.a)
			}
			if got := aaaa(ask(dns.TypeAAAA)); !slices.Equal(got, tc.aaaaWant) {
				t.Fatalf("%s: AAAA answers %v, want %v", tc.recordType, got, tc.aaaaWant)
			}
		}
	}
}
