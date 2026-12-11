package main

import "strings"

// niaAnalyze traces a path forward and, once the packet reaches its
// destination, traces the reply back to the source. Security groups are
// stateful and admit the reply without a rule; network ACLs are stateless and
// must admit it in each subnet it crosses, on any port, since the reply goes
// to the request's source port. A path that does not traverse every resource
// in filterIn, or traverses one in filterOut, is not a path the analysis
// finds.
func niaAnalyze(path EC2NetworkInsightsPath, filterIn, filterOut []string) niaResult {
	var t niaTrace
	res := t.forward(path)
	if !res.found {
		return res
	}
	ret, blocked := t.returnPath()
	if blocked != nil {
		return *blocked
	}
	res.ret = ret
	if !niaFiltersAdmit(append(append([]EC2PathComponent(nil), res.forward...), ret...), filterIn, filterOut) {
		return niaResult{}
	}
	return res
}

func niaFiltersAdmit(components []EC2PathComponent, filterIn, filterOut []string) bool {
	traversed := map[string]bool{}
	for _, c := range components {
		traversed[c.Component.Arn] = true
	}
	for _, arn := range filterIn {
		if !traversed[arn] {
			return false
		}
	}
	for _, arn := range filterOut {
		if traversed[arn] {
			return false
		}
	}
	return true
}

// returnPath retraces the forward hops from the destination to the source.
func (t *niaTrace) returnPath() ([]EC2PathComponent, *niaResult) {
	var r niaTrace
	reply := niaPacket{protocol: t.pkt.protocol, src: t.pkt.dst, dst: t.pkt.src}
	srcENI := *t.src.eni
	endpoint := func(named EC2AnalysisComponent, eni EC2NetworkInterface) EC2PathComponent {
		return EC2PathComponent{Component: named, Subnet: niaComponent("subnet", eni.SubnetId), Vpc: niaComponent("vpc", eni.VpcId)}
	}
	if t.dst.eni != nil {
		dstENI := *t.dst.eni
		r.add(endpoint(t.dst.named, dstENI))
		if !t.sameSubnet {
			if b := r.crossAcl(dstENI.SubnetId, true, reply, reply.dst); b != nil {
				return nil, b
			}
		}
		route, rtComp, blocked := r.route(dstENI.SubnetId, dstENI.VpcId, reply.dst, "")
		if blocked != nil {
			return nil, blocked
		}
		switch {
		case t.pcxID != "" && route.VpcPeeringConnectionId == t.pcxID:
			r.add(EC2PathComponent{Component: *niaComponent("vpc-peering-connection", t.pcxID)})
		case t.pcxID == "" && route.GatewayId == "local":
		default:
			b := niaBlocked(EC2Explanation{ExplanationCode: "NO_ROUTE_TO_DESTINATION", RouteTable: rtComp, Vpc: niaComponent("vpc", dstENI.VpcId)})
			return nil, &b
		}
		if !t.sameSubnet {
			if b := r.crossAcl(srcENI.SubnetId, false, reply, reply.src); b != nil {
				return nil, b
			}
		}
	} else {
		r.add(EC2PathComponent{Component: *niaComponent("internet-gateway", t.igwID), Vpc: niaComponent("vpc", srcENI.VpcId)})
		if nat := t.natgw; nat != nil {
			if b := r.crossAcl(nat.SubnetId, false, reply, reply.src); b != nil {
				return nil, b
			}
			natComp := niaComponent("natgateway", nat.NatGatewayId)
			r.add(EC2PathComponent{Component: *natComp, Subnet: niaComponent("subnet", nat.SubnetId), Vpc: niaComponent("vpc", nat.VpcId)})
			if nat.SubnetId != srcENI.SubnetId {
				if b := r.crossAcl(nat.SubnetId, true, reply, reply.dst); b != nil {
					return nil, b
				}
				route, rtComp, blocked := r.route(nat.SubnetId, nat.VpcId, reply.dst, "")
				if blocked != nil {
					return nil, blocked
				}
				if route.GatewayId != "local" {
					b := niaBlocked(EC2Explanation{ExplanationCode: "NO_ROUTE_TO_DESTINATION", RouteTable: rtComp, NatGateway: natComp, Vpc: niaComponent("vpc", nat.VpcId)})
					return nil, &b
				}
				if b := r.crossAcl(srcENI.SubnetId, false, reply, reply.src); b != nil {
					return nil, b
				}
			}
		} else if b := r.crossAcl(srcENI.SubnetId, false, reply, reply.src); b != nil {
			return nil, b
		}
	}
	r.add(endpoint(t.src.named, srcENI))
	return r.components, nil
}

func niaArnSetXML(name string, values []string) string {
	if len(values) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("<" + name + ">")
	for _, v := range values {
		b.WriteString("<item>" + xmlEscape(v) + "</item>")
	}
	b.WriteString("</" + name + ">")
	return b.String()
}
