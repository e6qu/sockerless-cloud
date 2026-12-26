package main

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/miekg/dns"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/dnsserver"
	"github.com/e6qu/sockerless-cloud/sim/sidecar"
	"github.com/e6qu/sockerless-cloud/sim/workloadhost"
)

// An interface endpoint of a service whose data plane the simulator serves
// stands a node at each of its network interfaces: a sidecar on the VPC's
// network at the interface's address, which terminates the caller's TLS and
// carries the request to the simulator with a token naming the interface. A request a node
// carries is a request through the endpoint, from the caller's address, so
// the endpoint's names, private DNS and the Host a caller sends all reach
// the service as they do in a VPC.

const (
	ec2EndpointNodeStopGrace  = 5 * time.Second
	ec2EndpointNodeStartLimit = 3 * time.Minute
	// ec2EndpointDNSTTL is the TTL an endpoint's DNS names answer with.
	ec2EndpointDNSTTL = 60
)

// ec2EndpointServicePorts are the ports a node of an endpoint of the service
// serves TLS on: Amazon API Gateway's execute-api serves HTTPS alone.
func ec2EndpointServicePorts(serviceName string) []int {
	if serviceName == "com.amazonaws."+awsRegion()+".execute-api" {
		return []int{443}
	}
	return nil
}

// ec2EndpointServed reports whether the simulator serves the data plane of
// an interface endpoint: its nodes, and the DNS names that lead to them. A
// node stands on the VPC's engine network, where the engine gives every
// endpoint an IPv4 address, so an endpoint whose interfaces hold IPv6
// addresses alone has none.
func ec2EndpointServed(ep EC2VpcEndpoint) bool {
	return ep.VpcEndpointType == "Interface" && ep.IpAddressType != "ipv6" && len(ec2EndpointServicePorts(ep.ServiceName)) > 0
}

// ec2EndpointReadyState is the state an accepted endpoint enters: a Gateway
// Load Balancer endpoint, and an interface endpoint whose data plane the
// simulator serves, are Pending until their nodes serve them; every other
// endpoint is Available at once. An API-only simulator runs no node, so its
// endpoints have no data plane to wait for.
func ec2EndpointReadyState(ep EC2VpcEndpoint) string {
	if (ep.VpcEndpointType == "GatewayLoadBalancer" || ec2EndpointServed(ep)) && sim.DockerClient() != nil {
		return "Pending"
	}
	return "Available"
}

// ec2EndpointLive reports whether an endpoint's interfaces carry traffic: an
// endpoint a modification made Pending serves on through the interfaces it
// had.
func ec2EndpointLive(ep EC2VpcEndpoint) bool {
	return ep.State == "Available" || ep.State == "Pending"
}

// ec2EndpointNodeNetwork is the name a node's token stands for, which
// ec2EndpointArrivedThrough reads back.
func ec2EndpointNodeNetwork(endpointID, interfaceID string) string {
	return "interface-endpoint/" + endpointID + "/" + interfaceID
}

// ec2EndpointArrivedThrough is the interface endpoint, and its network
// interface, a request came through, when a node carried it.
func ec2EndpointArrivedThrough(r *http.Request) (EC2VpcEndpoint, EC2NetworkInterface, bool) {
	rest, ok := strings.CutPrefix(sim.SidecarNetwork(r.Context()), "interface-endpoint/")
	if !ok {
		return EC2VpcEndpoint{}, EC2NetworkInterface{}, false
	}
	endpointID, interfaceID, _ := strings.Cut(rest, "/")
	ep, ok := ec2VpcEndpoints.Get(endpointID)
	if !ok || !ec2EndpointLive(ep) || !slices.Contains(ep.NetworkInterfaceIds, interfaceID) {
		return EC2VpcEndpoint{}, EC2NetworkInterface{}, false
	}
	eni, ok := ec2NetworkInterfaces.Get(interfaceID)
	return ep, eni, ok
}

// ec2EndpointNodeDesign is what places a node: change it and the node is
// replaced.
type ec2EndpointNodeDesign struct {
	endpointID string
	vpcID      string
	address    string
	address6   string
	ports      []int
}

func (d ec2EndpointNodeDesign) signature() string {
	return fmt.Sprintf("%s,%s,%s,%s,%v", d.endpointID, d.vpcID, d.address, d.address6, d.ports)
}

type ec2EndpointNode struct {
	design ec2EndpointNodeDesign
	handle *sim.ContainerHandle
	token  string
}

var (
	ec2EndpointNodesMu sync.Mutex
	// Keyed by network interface.
	ec2EndpointNodes = map[string]*ec2EndpointNode{}
	// A reconcile asked for while one runs runs once more after it.
	ec2EndpointReconcileWanted = make(chan struct{}, 1)
)

func ec2RequestEndpointNodeReconcile() {
	select {
	case ec2EndpointReconcileWanted <- struct{}{}:
	default:
	}
}

// startEC2EndpointNodes reconciles the nodes at once, reading the Amazon EC2
// stores, so it starts once every slice is registered and only where
// workloads run.
func startEC2EndpointNodes(srv *sim.Server) {
	registerEC2EndpointNodeState(srv)
	srv.StartBackground("interface endpoint nodes", func(ctx context.Context) {
		defer ec2StopEndpointNodes()
		ec2RequestEndpointNodeReconcile()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ec2EndpointReconcileWanted:
				ec2ReconcileEndpointNodes(ctx)
			}
		}
	})
}

// ec2DesiredEndpointNodes is one node per network interface of each pending
// or available interface endpoint whose data plane the simulator serves.
func ec2DesiredEndpointNodes() map[string]ec2EndpointNodeDesign {
	desired := map[string]ec2EndpointNodeDesign{}
	for _, ep := range ec2VpcEndpoints.List() {
		if !ec2EndpointServed(ep) || !ec2EndpointLive(ep) {
			continue
		}
		for _, id := range ep.NetworkInterfaceIds {
			eni, ok := ec2NetworkInterfaces.Get(id)
			if !ok || eni.PrivateIpAddress == "" {
				continue
			}
			design := ec2EndpointNodeDesign{endpointID: ep.VpcEndpointId, vpcID: ep.VpcId, address: eni.PrivateIpAddress, ports: ec2EndpointServicePorts(ep.ServiceName)}
			if len(eni.Ipv6Addresses) > 0 {
				design.address6 = eni.Ipv6Addresses[0]
			}
			desired[id] = design
		}
	}
	return desired
}

// ec2ReconcileEndpointNodes starts the nodes the endpoints call for, replaces
// the ones whose placement changed, stops the rest, and makes an endpoint
// whose every node serves Available.
func ec2ReconcileEndpointNodes(ctx context.Context) {
	if ec2VpcEndpoints == nil {
		return
	}
	desired := ec2DesiredEndpointNodes()
	ec2EndpointNodesMu.Lock()
	var stale []string
	for id, node := range ec2EndpointNodes {
		if design, ok := desired[id]; !ok || design.signature() != node.design.signature() {
			stale = append(stale, id)
		}
	}
	ec2EndpointNodesMu.Unlock()
	for _, id := range stale {
		ec2StopEndpointNode(id)
	}
	failed := map[string]bool{}
	for id, design := range desired {
		ec2EndpointNodesMu.Lock()
		_, running := ec2EndpointNodes[id]
		ec2EndpointNodesMu.Unlock()
		if running {
			continue
		}
		startCtx, cancel := context.WithTimeout(ctx, ec2EndpointNodeStartLimit)
		err := ec2StartEndpointNode(startCtx, id, design)
		cancel()
		if err != nil {
			failed[design.endpointID] = true
			fmt.Fprintf(os.Stderr, "[sim-ec2] interface endpoint %s node at %s: %v\n", design.endpointID, id, err)
		}
	}
	for _, ep := range ec2VpcEndpoints.List() {
		if ep.State == "Pending" && ec2EndpointServed(ep) && !failed[ep.VpcEndpointId] {
			ec2VpcEndpoints.Update(ep.VpcEndpointId, func(e *EC2VpcEndpoint) {
				if e.State == "Pending" {
					e.State = "Available"
				}
			})
		}
	}
}

func ec2StartEndpointNode(ctx context.Context, interfaceID string, design ec2EndpointNodeDesign) error {
	network, err := ec2EnsureVPCNetwork(ctx, design.vpcID)
	if err != nil {
		return err
	}
	address, err := netip.ParseAddr(design.address)
	if err != nil {
		return err
	}
	var address6 netip.Addr
	if design.address6 != "" {
		if address6, err = netip.ParseAddr(design.address6); err != nil {
			return err
		}
	}
	origin, err := workloadhost.CallbackAddr(simCallbackListenAddr)
	if err != nil {
		return fmt.Errorf("workload callback: %w", err)
	}
	labels := map[string]string{"sockerless-sim-vpce": design.endpointID, "sockerless-sim-vpce-eni": interfaceID}
	if stale, err := sim.FindExistingContainers(map[string]string{"sockerless-sim-vpce-eni": interfaceID}); err == nil {
		for _, c := range stale {
			sim.StopAndRemoveContainer(c.ID, 0)
		}
	}
	token := sim.NewSidecarToken()
	sim.RegisterSidecarToken(token, ec2EndpointNodeNetwork(design.endpointID, interfaceID))
	ec2EndpointNodesMu.Lock()
	ec2EndpointNodes[interfaceID] = &ec2EndpointNode{design: design, token: token}
	ec2EndpointNodesMu.Unlock()
	handle, err := sidecar.StartInterfaceEndpointNode(ctx, sidecar.InterfaceEndpointNodeSpec{
		Name:         "sockerless-sim-vpce-" + interfaceID,
		Network:      network.Name,
		Address:      address,
		Address6:     address6,
		Ports:        design.ports,
		HTTPUpstream: "http://" + origin,
		Token:        token,
		ExtraHosts:   workloadhost.ExtraHosts(),
		Labels:       labels,
	}, sim.FuncSink(func(line sim.LogLine) {
		fmt.Fprintf(os.Stderr, "[sim-ec2] interface endpoint %s node at %s: %s\n", design.endpointID, interfaceID, line.Text)
	}))
	if err != nil {
		ec2EndpointNodesMu.Lock()
		delete(ec2EndpointNodes, interfaceID)
		ec2EndpointNodesMu.Unlock()
		sim.UnregisterSidecarToken(token)
		return err
	}
	ec2EndpointNodesMu.Lock()
	if node := ec2EndpointNodes[interfaceID]; node != nil && node.token == token {
		node.handle = handle
	}
	ec2EndpointNodesMu.Unlock()
	return nil
}

func ec2StopEndpointNode(interfaceID string) {
	ec2EndpointNodesMu.Lock()
	node := ec2EndpointNodes[interfaceID]
	delete(ec2EndpointNodes, interfaceID)
	ec2EndpointNodesMu.Unlock()
	if node == nil {
		return
	}
	// Cut the node off before it stops, so nothing it carries while it winds
	// down reaches the service as the endpoint.
	sim.UnregisterSidecarToken(node.token)
	ec2EndpointIngressForget(interfaceID)
	if node.handle != nil {
		sim.StopContainer(node.handle.ContainerID, ec2EndpointNodeStopGrace)
		node.handle.Cancel()
	}
}

func ec2StopEndpointNodes() {
	ec2EndpointNodesMu.Lock()
	ids := make([]string, 0, len(ec2EndpointNodes))
	for id := range ec2EndpointNodes {
		ids = append(ids, id)
	}
	ec2EndpointNodesMu.Unlock()
	for _, id := range ids {
		ec2StopEndpointNode(id)
	}
}

// ec2EndpointDNSRecords answer every available served endpoint's Regional
// name with the addresses of its network interfaces and each zonal name with
// the addresses of its interface in that zone, in the families its DNS
// record IP type names. They are public names, which answer wherever the
// query comes from.
func ec2EndpointDNSRecords() []dns.RR {
	var out []dns.RR
	for _, ep := range ec2VpcEndpoints.List() {
		if !ec2EndpointServed(ep) || !ec2EndpointLive(ep) {
			continue
		}
		enis := ec2EndpointInterfaces(ep)
		byZone := map[string][]EC2NetworkInterface{}
		for _, eni := range enis {
			if subnet, ok := ec2Subnets.Get(eni.SubnetId); ok {
				byZone[subnet.AvailabilityZone] = append(byZone[subnet.AvailabilityZone], eni)
			}
		}
		serviceID, _ := ec2EndpointServiceDNS(ep.ServiceName)
		domain := "." + serviceID + "." + awsRegion() + ".vpce.amazonaws.com."
		out = append(out, ec2EndpointNameRecords(ep, ep.DnsLabel+domain, enis)...)
		for zone, zoneENIs := range byZone {
			out = append(out, ec2EndpointNameRecords(ep, ep.DnsLabel+"-"+zone+domain, zoneENIs)...)
		}
	}
	return out
}

// ec2EndpointNameRecords answer one of ep's names with the addresses of
// enis its DNS record IP type names.
func ec2EndpointNameRecords(ep EC2VpcEndpoint, owner string, enis []EC2NetworkInterface) []dns.RR {
	return ec2EndpointARecords(owner, ec2EndpointRecordIPs(ep, owner, enis))
}

// ec2EndpointARecords answers owner with an A record for each IPv4 address
// and an AAAA record for each IPv6 one.
func ec2EndpointARecords(owner string, ips []net.IP) []dns.RR {
	out := make([]dns.RR, 0, len(ips))
	for _, ip := range ips {
		if v4 := ip.To4(); v4 != nil {
			out = append(out, &dns.A{Hdr: dns.RR_Header{Name: dns.CanonicalName(owner), Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: ec2EndpointDNSTTL}, A: v4})
			continue
		}
		out = append(out, &dns.AAAA{Hdr: dns.RR_Header{Name: dns.CanonicalName(owner), Rrtype: dns.TypeAAAA, Class: dns.ClassINET, Ttl: ec2EndpointDNSTTL}, AAAA: ip})
	}
	return out
}

// ec2EndpointPrivateDNSZones are the private hosted zones AWS manages for the
// VPC's available served endpoints that have private DNS on: each answers
// the service's public name, and every name under it, with the endpoint's
// addresses, so a caller in the VPC reaches the service through the
// endpoint without naming it.
func ec2EndpointPrivateDNSZones(vpcID string) []dnsserver.Zone {
	if vpcID == "" {
		return nil
	}
	var zones []dnsserver.Zone
	for _, ep := range ec2VpcEndpoints.List() {
		if ep.VpcId != vpcID || !ep.PrivateDnsEnabled || !ec2EndpointServed(ep) || !ec2EndpointLive(ep) {
			continue
		}
		_, publicName := ec2EndpointServiceDNS(ep.ServiceName)
		if publicName == "" {
			continue
		}
		enis := ec2EndpointInterfaces(ep)
		apex := dns.CanonicalName(publicName)
		var records []dns.RR
		for _, set := range r53ApexRecords(apex) {
			records = append(records, route53SetRecords(apex, set)...)
		}
		records = append(records, ec2EndpointNameRecords(ep, apex, enis)...)
		records = append(records, ec2EndpointNameRecords(ep, "*."+apex, enis)...)
		zones = append(zones, dnsserver.Zone{Apex: apex, Records: records})
	}
	return zones
}
