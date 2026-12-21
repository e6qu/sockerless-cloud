package main

import (
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/fnv"
	"math/rand/v2"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/lbplane"
	"github.com/e6qu/sockerless-cloud/sim/revisions"
)

// A Network Load Balancer TCP / TCP_UDP listener forwards the raw byte stream,
// a TLS listener does so after terminating TLS, and an Application Load
// Balancer HTTPS listener terminates TLS and forwards HTTP. Each binds a real
// listener on the load balancer's stable host, and injected hosts entries
// (elbv2NLBHostEntries) resolve the DNS name there, so
// "<dnsname>:<listenerPort>" works as on AWS. Plain HTTP listeners are served
// by the simulator's front end (elbv2_dataplane.go).
var (
	elbv2ListenerProxyMu sync.Mutex
	elbv2ListenerProxies = map[string]*elbv2ListenerProxy{}
	// Every listener of one load balancer shares a bind host.
	elbv2LoadBalancerHosts = lbplane.NewHostLeases()
)

type elbv2ListenerProxy struct {
	lbArn   string
	address string
	server  interface {
		Close() error
		DialFrom(context.Context, netip.AddrPort) (net.Conn, error)
	}
}

// UDP is not a stream.
func elbv2ListenerIsStream(listener ELBv2Listener) bool {
	switch strings.ToUpper(listener.Protocol) {
	case "TCP", "TCP_UDP":
		return true
	default:
		return false
	}
}

// HTTPS for an Application Load Balancer, TLS for a Network Load Balancer.
func elbv2ListenerIsTLS(listener ELBv2Listener) bool {
	switch strings.ToUpper(listener.Protocol) {
	case "HTTPS", "TLS":
		return true
	default:
		return false
	}
}

// Chooses the target per connection or request, so registration and health
// changes apply. Idempotent per listener ARN; a no-op for HTTP front-end
// listeners.
func elbv2StartListenerProxy(listener ELBv2Listener) error {
	if !elbv2ListenerIsStream(listener) && !elbv2ListenerIsTLS(listener) {
		return nil
	}
	var tlsConfig *tls.Config
	if elbv2ListenerIsTLS(listener) {
		if _, err := elbv2ListenerTLSConfig(listener); err != nil {
			return err
		}
		// Each handshake reads the current certificates, so ModifyListener and
		// AddListenerCertificates reach a running listener.
		arn := listener.Arn
		tlsConfig = &tls.Config{MinVersion: tls.VersionTLS12, GetConfigForClient: func(*tls.ClientHelloInfo) (*tls.Config, error) {
			current, ok := elbv2Listeners.Get(arn)
			if !ok {
				return nil, fmt.Errorf("listener %s no longer exists", arn)
			}
			return elbv2ListenerTLSConfig(current)
		}}
	}
	elbv2ListenerProxyMu.Lock()
	defer elbv2ListenerProxyMu.Unlock()
	if _, ok := elbv2ListenerProxies[listener.Arn]; ok {
		return nil
	}
	host, err := elbv2LoadBalancerHosts.Acquire(listener.LoadBalancerArn, listener.Port)
	if err != nil {
		return err
	}
	bindAddr := net.JoinHostPort(host, strconv.Itoa(listener.Port))
	listenerArn := listener.Arn
	// What each chosen target's security groups admit, per target address.
	var admissions sync.Map
	resolver := func(_ context.Context, flow lbplane.Flow) (string, error) {
		current, ok := elbv2Listeners.Get(listenerArn)
		if !ok {
			return "", fmt.Errorf("listener %s no longer exists", listenerArn)
		}
		tg, target, ok := elbv2FlowTargetForListener(current, flow)
		if !ok {
			return "", fmt.Errorf("no healthy targets for listener %s", listenerArn)
		}
		address, err := elbv2TargetAddress(tg, target)
		if err != nil {
			return "", err
		}
		if admit := elbv2AdmitForwardedFlow(current, tg, target); admit != nil {
			admissions.Store(address, admit)
		} else {
			admissions.Delete(address)
		}
		return address, nil
	}
	admit := func(client netip.Addr, target string) error {
		if v, ok := admissions.Load(target); ok {
			if rules, ok := v.(func(netip.Addr) error); ok {
				return rules(client)
			}
		}
		return nil
	}
	proxy := &elbv2ListenerProxy{lbArn: listener.LoadBalancerArn}
	switch {
	case strings.EqualFold(listener.Protocol, "HTTPS"):
		srv, err := lbplane.StartHTTPSServer(bindAddr, tlsConfig, elbv2HTTPSListenerHandler(listenerArn), elbv2IdleTimeout(listener.LoadBalancerArn))
		if err != nil {
			elbv2LoadBalancerHosts.Release(listener.LoadBalancerArn)
			return fmt.Errorf("bind HTTPS listener %s on %s: %w", listenerArn, bindAddr, err)
		}
		proxy.address, proxy.server = srv.Address, srv
	case tlsConfig != nil:
		tcp, err := lbplane.StartTLSProxy(bindAddr, tlsConfig, resolver)
		if err != nil {
			elbv2LoadBalancerHosts.Release(listener.LoadBalancerArn)
			return fmt.Errorf("bind TLS listener %s on %s: %w", listenerArn, bindAddr, err)
		}
		tcp.SetAdmit(admit)
		proxy.address, proxy.server = tcp.Address, tcp
	default:
		tcp, err := lbplane.StartTCPProxy(bindAddr, resolver)
		if err != nil {
			elbv2LoadBalancerHosts.Release(listener.LoadBalancerArn)
			return fmt.Errorf("start NLB TCP proxy for listener %s on %s: %w", listenerArn, bindAddr, err)
		}
		tcp.SetAdmit(admit)
		proxy.address, proxy.server = tcp.Address, tcp
	}
	elbv2ListenerProxies[listenerArn] = proxy
	return nil
}

// A no-op when none is running.
func elbv2StopListenerProxy(listenerArn string) {
	elbv2ListenerProxyMu.Lock()
	entry := elbv2ListenerProxies[listenerArn]
	delete(elbv2ListenerProxies, listenerArn)
	elbv2ListenerProxyMu.Unlock()
	if entry == nil {
		return
	}
	_ = entry.server.Close()
	elbv2LoadBalancerHosts.Release(entry.lbArn)
}

// Read back from the bound socket so the advertised address cannot drift.
// Empty when no proxy runs.
func elbv2ListenerProxyAddress(listenerArn string) string {
	elbv2ListenerProxyMu.Lock()
	defer elbv2ListenerProxyMu.Unlock()
	entry := elbv2ListenerProxies[listenerArn]
	if entry == nil {
		return ""
	}
	return entry.address
}

// elbv2ListenerDialFrom connects to a running stream or TLS listener as a
// client at client: an address in the load balancer's VPC, such as a VPC
// link's network interface, that the simulator's host cannot bind.
func elbv2ListenerDialFrom(ctx context.Context, listenerArn string, client netip.AddrPort) (net.Conn, error) {
	elbv2ListenerProxyMu.Lock()
	entry := elbv2ListenerProxies[listenerArn]
	elbv2ListenerProxyMu.Unlock()
	if entry == nil {
		return nil, errors.New("the load balancer listener is not accepting connections")
	}
	return entry.server.DialFrom(ctx, client)
}

// Resolves each load balancer's DNS name, as DescribeLoadBalancers returns it,
// to its running stream or TLS proxy's host.
func elbv2NLBHostEntries() []sim.HostEntry {
	var entries []sim.HostEntry
	for _, lb := range elbv2LoadBalancers.List() {
		if lb.DNSName == "" {
			continue
		}
		host := elbv2NLBHostForReporting(lb.Arn)
		if host == "" {
			continue
		}
		entries = append(entries, sim.HostEntry{IP: host, Name: strings.TrimSuffix(lb.DNSName, ".")})
	}
	return entries
}

// Empty when no stream or TLS listener runs.
func elbv2NLBHostForReporting(lbArn string) string {
	for _, listener := range elbv2Listeners.Filter(func(l ELBv2Listener) bool {
		return l.LoadBalancerArn == lbArn && (elbv2ListenerIsStream(l) || elbv2ListenerIsTLS(l))
	}) {
		if addr := elbv2ListenerProxyAddress(listener.Arn); addr != "" {
			if host, _, err := net.SplitHostPort(addr); err == nil {
				return host
			}
		}
	}
	return ""
}

// As Docker `--add-host` name:ip entries for workload containers.
func elbv2WorkloadExtraHosts() []string {
	entries := elbv2NLBHostEntries()
	if len(entries) == 0 {
		return nil
	}
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.Name+":"+e.IP)
	}
	return out
}

// Picks the target group as a forward action does, then the target as a
// Network Load Balancer does (nlb-introduction): by a flow hash over the
// protocol, both ends' addresses and ports and the TCP sequence number. A
// group with source_ip stickiness routes "all traffic from the same source IP
// address" to one target (nlb-target-group-attributes), except behind a TLS
// listener, which does not support sticky sessions. Hashing over the ready
// targets moves a sticky client when they change, the reset that page allows.
func elbv2FlowTargetForListener(listener ELBv2Listener, flow lbplane.Flow) (ELBv2TargetGroup, ELBv2TargetDescription, bool) {
	for _, action := range listener.DefaultActions {
		var groups []revisions.Weighted[ELBv2TargetGroup]
		add := func(arn string, weight int) {
			if tg, ok := elbv2TargetGroups.Get(arn); ok && len(elbv2ReadyTargets(tg)) > 0 {
				groups = append(groups, revisions.Weighted[ELBv2TargetGroup]{Revision: tg, Weight: weight})
			}
		}
		switch {
		case action.Forward != nil && len(action.Forward.TargetGroups) > 0:
			for _, tuple := range action.Forward.TargetGroups {
				weight := 1
				if tuple.Weight != nil {
					weight = *tuple.Weight
				}
				add(tuple.TargetGroupArn, weight)
			}
		case action.TargetGroupArn != "":
			add(action.TargetGroupArn, 1)
		}
		tg, ok := revisions.Pick(groups)
		if !ok {
			continue
		}
		ready := elbv2ReadyTargets(tg)
		hash := fnv.New64a()
		// source_ip is a Network Load Balancer's only stickiness type, so a
		// group that enables stickiness without naming one has it.
		if kind := tg.Attributes["stickiness.type"]; tg.Attributes["stickiness.enabled"] == "true" && (kind == "" || kind == "source_ip") &&
			!strings.EqualFold(listener.Protocol, "TLS") {
			_, _ = hash.Write(flow.Client.Addr().AsSlice())
		} else {
			_, _ = fmt.Fprint(hash, strings.ToUpper(listener.Protocol), flow.Client, flow.Local)
			// The client's kernel draws its initial sequence number
			// unpredictably (RFC 6528) and no socket call reads it, so a fresh
			// random number enters the hash in its place.
			_ = binary.Write(hash, binary.BigEndian, rand.Uint32())
		}
		return tg, ready[hash.Sum64()%uint64(len(ready))], true
	}
	return ELBv2TargetGroup{}, ELBv2TargetDescription{}, false
}
