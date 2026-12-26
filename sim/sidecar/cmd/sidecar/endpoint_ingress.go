//go:build linux

package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/nftables"
	"github.com/google/nftables/binaryutil"
	"github.com/google/nftables/expr"
	"golang.org/x/sys/unix"

	"github.com/e6qu/sockerless-cloud/sim/netrules"
	"github.com/e6qu/sockerless-cloud/sim/sidecar/vpce"
)

const endpointIngressTable = "sockerless_vpce_ingress"

// endpointStatePollWait outlasts the simulator's hold on an unchanged state.
const endpointStatePollWait = (vpce.StateWaitSeconds + 10) * time.Second

// endpointIngress follows the node's state from the simulator, holds the
// security groups of the node's network interface in force in its namespace,
// and keeps the certificates the node serves.
type endpointIngress struct {
	upstream *url.URL
	token    string
	client   *http.Client
	program  func(stages [][]netrules.PacketRule, ipv6 bool) error
	// ipv6 marks a node at an IPv6 address, whose IPv6 traffic the groups
	// filter too.
	ipv6    bool
	version string
	certs   atomic.Pointer[[]endpointCertificate]
}

type endpointCertificate struct {
	names  []string
	config *tls.Config
}

func newEndpointIngress(upstream *url.URL, token string, program func(stages [][]netrules.PacketRule, ipv6 bool) error) *endpointIngress {
	return &endpointIngress{upstream: upstream, token: token, client: &http.Client{Timeout: endpointStatePollWait}, program: program}
}

// apply fetches the state once and programs it, so the node admits only what
// its groups admit before it listens.
func (e *endpointIngress) apply(ctx context.Context) error {
	state, err := e.fetch(ctx)
	if err != nil {
		return err
	}
	certs := make([]endpointCertificate, 0, len(state.Certificates))
	for _, c := range state.Certificates {
		pair, err := tls.X509KeyPair([]byte(c.ChainPEM), []byte(c.KeyPEM))
		if err != nil {
			return fmt.Errorf("certificate for %v: %w", c.Names, err)
		}
		certs = append(certs, endpointCertificate{names: c.Names, config: &tls.Config{
			Certificates: []tls.Certificate{pair},
			MinVersion:   c.TLS.MinVersion,
			MaxVersion:   c.TLS.MaxVersion,
			CipherSuites: c.TLS.CipherSuites,
			NextProtos:   c.TLS.NextProtos,
		}})
	}
	if len(certs) == 0 {
		return errors.New("the state carries no certificate to serve")
	}
	e.certs.Store(&certs)
	if err := e.program(state.Ingress, e.ipv6); err != nil {
		return fmt.Errorf("program the network interface's security groups: %w", err)
	}
	e.version = state.Version
	return nil
}

// configFor is the handshake of the certificate that names the client's
// server name exactly, else of one whose wildcard covers it, else of the
// first.
func (e *endpointIngress) configFor(hello *tls.ClientHelloInfo) (*tls.Config, error) {
	held := e.certs.Load()
	if held == nil || len(*held) == 0 {
		return nil, errors.New("no certificate")
	}
	name := strings.ToLower(strings.TrimSuffix(hello.ServerName, "."))
	for _, wildcard := range []bool{false, true} {
		for _, c := range *held {
			for _, n := range c.names {
				n = strings.ToLower(n)
				if strings.HasPrefix(n, "*.") == wildcard && certificateNameCovers(n, name) {
					return c.config, nil
				}
			}
		}
	}
	return (*held)[0].config, nil
}

// certificateNameCovers matches name as RFC 6125 does: exactly, or under a
// wildcard that stands for its whole first label.
func certificateNameCovers(pattern, name string) bool {
	if pattern == name {
		return true
	}
	suffix, ok := strings.CutPrefix(pattern, "*.")
	if !ok {
		return false
	}
	first, rest, ok := strings.Cut(name, ".")
	return ok && first != "" && rest == suffix
}

// follow applies each state the simulator answers with until ctx ends.
func (e *endpointIngress) follow(ctx context.Context, out io.Writer) {
	for ctx.Err() == nil {
		held := e.version
		if err := e.apply(ctx); err != nil {
			if ctx.Err() != nil {
				return
			}
			fmt.Fprintf(out, "sidecar: endpoint state: %v\n", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
			continue
		}
		if e.version != held {
			fmt.Fprintf(out, "sidecar: endpoint: security groups and certificates at state %s\n", e.version)
		}
	}
}

func (e *endpointIngress) fetch(ctx context.Context) (vpce.State, error) {
	u := *e.upstream
	u.Path = vpce.StatePath
	u.RawQuery = url.Values{"version": {e.version}}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return vpce.State{}, err
	}
	req.Header.Set(tokenHeader, e.token)
	resp, err := e.client.Do(req)
	if err != nil {
		return vpce.State{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return vpce.State{}, fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(body)))
	}
	var state vpce.State
	if err := json.NewDecoder(resp.Body).Decode(&state); err != nil {
		return vpce.State{}, err
	}
	return state, nil
}

// programEndpointIngress replaces the node's input filters: return traffic
// of connections the node opened and loopback always pass, and anything else
// goes through each stage's chain in turn, where an accept returns it to the
// next stage and nothing matched drops it. No stages admits everything. A
// node at an IPv6 address filters its IPv6 traffic in a table of its own; the
// inet family that would hold both needs an IPv6 kernel, which a node at an
// IPv4 address alone does not.
func programEndpointIngress(stages [][]netrules.PacketRule, ipv6 bool) error {
	if err := programEndpointIngressFamily(nftables.TableFamilyIPv4, stages); err != nil {
		return err
	}
	if !ipv6 {
		return nil
	}
	return programEndpointIngressFamily(nftables.TableFamilyIPv6, stages)
}

func programEndpointIngressFamily(family nftables.TableFamily, stages [][]netrules.PacketRule) error {
	c, err := nftables.New()
	if err != nil {
		return err
	}
	defer func() { _ = c.CloseLasting() }()
	table := &nftables.Table{Family: family, Name: endpointIngressTable}
	c.AddTable(table)
	c.DelTable(table)
	if len(stages) == 0 {
		return c.Flush()
	}
	table = c.AddTable(table)
	for i, rules := range stages {
		chain := c.AddChain(&nftables.Chain{Name: fmt.Sprintf("stage%d", i), Table: table})
		for _, rule := range rules {
			exprs, ok, err := endpointRuleExprs(rule, family == nftables.TableFamilyIPv6)
			if err != nil {
				return err
			}
			if ok {
				c.AddRule(&nftables.Rule{Table: table, Chain: chain, Exprs: exprs})
			}
		}
		c.AddRule(&nftables.Rule{Table: table, Chain: chain, Exprs: []expr.Any{&expr.Verdict{Kind: expr.VerdictDrop}}})
	}
	accept := nftables.ChainPolicyAccept
	input := c.AddChain(&nftables.Chain{
		Name:     "input",
		Table:    table,
		Type:     nftables.ChainTypeFilter,
		Hooknum:  nftables.ChainHookInput,
		Priority: nftables.ChainPriorityFilter,
		Policy:   &accept,
	})
	c.AddRule(&nftables.Rule{Table: table, Chain: input, Exprs: []expr.Any{
		&expr.Ct{Register: 1, Key: expr.CtKeySTATE},
		&expr.Bitwise{SourceRegister: 1, DestRegister: 1, Len: 4,
			Mask: binaryutil.NativeEndian.PutUint32(expr.CtStateBitESTABLISHED | expr.CtStateBitRELATED),
			Xor:  binaryutil.NativeEndian.PutUint32(0)},
		&expr.Cmp{Op: expr.CmpOpNeq, Register: 1, Data: []byte{0, 0, 0, 0}},
		&expr.Verdict{Kind: expr.VerdictAccept},
	}})
	c.AddRule(&nftables.Rule{Table: table, Chain: input, Exprs: []expr.Any{
		&expr.Meta{Key: expr.MetaKeyIIFNAME, Register: 1},
		&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: interfaceName("lo")},
		&expr.Verdict{Kind: expr.VerdictAccept},
	}})
	if family == nftables.TableFamilyIPv6 {
		// Neighbor discovery carries no connection the node opened, and
		// without it nothing reaches the node's IPv6 address at all.
		c.AddRule(&nftables.Rule{Table: table, Chain: input, Exprs: []expr.Any{
			&expr.Meta{Key: expr.MetaKeyL4PROTO, Register: 1},
			&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: []byte{unix.IPPROTO_ICMPV6}},
			&expr.Payload{DestRegister: 1, Base: expr.PayloadBaseTransportHeader, Offset: 0, Len: 1},
			&expr.Range{Op: expr.CmpOpEq, Register: 1, FromData: []byte{133}, ToData: []byte{137}},
			&expr.Verdict{Kind: expr.VerdictAccept},
		}})
	}
	for i := range stages {
		c.AddRule(&nftables.Rule{Table: table, Chain: input, Exprs: []expr.Any{
			&expr.Verdict{Kind: expr.VerdictJump, Chain: fmt.Sprintf("stage%d", i)},
		}})
	}
	return c.Flush()
}

// endpointRuleExprs is one rule of a stage's chain in the IPv4 or the IPv6
// table, and false for a rule no packet of the table's family can match: one
// whose source is a prefix of the other family.
func endpointRuleExprs(rule netrules.PacketRule, ipv6 bool) ([]expr.Any, bool, error) {
	var exprs []expr.Any
	if rule.SourceCIDR != "" {
		prefix, err := netip.ParsePrefix(rule.SourceCIDR)
		if err != nil {
			return nil, false, fmt.Errorf("packet rule source %q: %w", rule.SourceCIDR, err)
		}
		if prefix.Addr().Is4() == ipv6 {
			return nil, false, nil
		}
		if ipv6 {
			exprs = append(exprs, matchPrefix6(8, prefix)...)
		} else {
			exprs = append(exprs, matchPrefix(12, prefix)...)
		}
	}
	number, named, err := netrules.ProtocolNumber(rule.Protocol)
	if err != nil {
		return nil, false, err
	}
	if named {
		exprs = append(exprs,
			&expr.Meta{Key: expr.MetaKeyL4PROTO, Register: 1},
			&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: []byte{number}})
		if from, to, ok := netrules.Ports(rule); netrules.HasPorts(number) && ok {
			exprs = append(exprs,
				&expr.Payload{DestRegister: 1, Base: expr.PayloadBaseTransportHeader, Offset: 2, Len: 2},
				&expr.Cmp{Op: expr.CmpOpGte, Register: 1, Data: binaryutil.BigEndian.PutUint16(uint16(from))},
				&expr.Cmp{Op: expr.CmpOpLte, Register: 1, Data: binaryutil.BigEndian.PutUint16(uint16(to))})
		}
	}
	switch strings.ToLower(rule.Action) {
	case "", "accept":
		exprs = append(exprs, &expr.Verdict{Kind: expr.VerdictReturn})
	case "drop":
		exprs = append(exprs, &expr.Verdict{Kind: expr.VerdictDrop})
	default:
		return nil, false, fmt.Errorf("packet rule action %q is not accept or drop", rule.Action)
	}
	return exprs, true, nil
}

// matchPrefix6 matches an IPv6 header's address at offset against prefix.
func matchPrefix6(offset uint32, prefix netip.Prefix) []expr.Any {
	addr := prefix.Masked().Addr().As16()
	return []expr.Any{
		&expr.Payload{DestRegister: 1, Base: expr.PayloadBaseNetworkHeader, Offset: offset, Len: 16},
		&expr.Bitwise{SourceRegister: 1, DestRegister: 1, Len: 16, Mask: net.CIDRMask(prefix.Bits(), 128), Xor: make([]byte, 16)},
		&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: addr[:]},
	}
}
