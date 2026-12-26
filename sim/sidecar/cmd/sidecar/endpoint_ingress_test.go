package main

import (
	"testing"

	"github.com/google/nftables/expr"

	"github.com/e6qu/sockerless-cloud/sim/netrules"
)

// A rule's source prefix lands in the table of its own family alone, matched
// at the source address of that family's header.
func TestEndpointRuleExprsMatchTheSourceFamily(t *testing.T) {
	v4 := netrules.PacketRule{Protocol: "tcp", SourceCIDR: "10.0.0.0/16", FromPort: 443, ToPort: 443, Action: "accept"}
	v6 := netrules.PacketRule{Protocol: "tcp", SourceCIDR: "2600:1f00:1::/56", FromPort: 443, ToPort: 443, Action: "accept"}
	source := func(exprs []expr.Any) *expr.Payload {
		for _, e := range exprs {
			if p, ok := e.(*expr.Payload); ok && p.Base == expr.PayloadBaseNetworkHeader {
				return p
			}
		}
		return nil
	}
	for _, tc := range []struct {
		rule           netrules.PacketRule
		ipv6           bool
		match          bool
		offset, length uint32
	}{
		{v4, false, true, 12, 4},
		{v4, true, false, 0, 0},
		{v6, false, false, 0, 0},
		{v6, true, true, 8, 16},
	} {
		exprs, ok, err := endpointRuleExprs(tc.rule, tc.ipv6)
		if err != nil {
			t.Fatal(err)
		}
		if ok != tc.match {
			t.Fatalf("%s in the IPv6 table %t: matches %t, want %t", tc.rule.SourceCIDR, tc.ipv6, ok, tc.match)
		}
		if !ok {
			continue
		}
		p := source(exprs)
		if p == nil || p.Offset != tc.offset || p.Len != tc.length {
			t.Fatalf("%s: source match %+v, want offset %d length %d", tc.rule.SourceCIDR, p, tc.offset, tc.length)
		}
	}
}
