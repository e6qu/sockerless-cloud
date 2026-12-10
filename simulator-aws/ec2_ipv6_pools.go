package main

import (
	"fmt"
	"math/big"
	"net/http"
	"net/netip"
	"strings"

	"github.com/e6qu/sockerless-cloud/sim"
)

// EC2Ipv6Pool is the address pool ProvisionByoipCidr creates for an IPv6
// range, from which CreateVpc and AssociateVpcCidrBlock take a VPC's IPv6
// CIDR block when the request names the pool.
type EC2Ipv6Pool struct {
	PoolId         string
	Description    string
	PoolCidrBlocks []string
	Tags           []EC2Tag
}

var ec2Ipv6Pools sim.Store[EC2Ipv6Pool]

// ec2VpcIpv6BlockSize is the prefix length of the block Amazon chooses from
// a pool, the size of the block it provides a VPC from its own range.
const ec2VpcIpv6BlockSize = 56

func ec2Ipv6PoolBodyXML(p EC2Ipv6Pool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "<poolId>%s</poolId>", p.PoolId)
	if p.Description != "" {
		fmt.Fprintf(&b, "<description>%s</description>", xmlEscape(p.Description))
	}
	b.WriteString("<poolCidrBlockSet>")
	for _, cidr := range p.PoolCidrBlocks {
		fmt.Fprintf(&b, "<item><poolCidrBlock>%s</poolCidrBlock></item>", cidr)
	}
	b.WriteString("</poolCidrBlockSet>")
	b.WriteString(writeTagSetXML(p.Tags))
	return b.String()
}

func handleDescribeIpv6Pools(w http.ResponseWriter, r *http.Request) {
	ids := ec2ParamList(r, "PoolId")
	filters := ec2Filters(r)
	var pools []EC2Ipv6Pool
	for _, pool := range ec2Ipv6Pools.List() {
		if len(ids) > 0 && !ec2StrInValues(pool.PoolId, ids) {
			continue
		}
		matched := true
		for name, values := range filters {
			if _, match := ec2TagFilterMatch(name, values, pool.Tags); !match {
				matched = false
			}
		}
		if matched {
			pools = append(pools, pool)
		}
	}
	page, next, ok := awsKeyPage(w, ec2BadToken, pools, func(p EC2Ipv6Pool) string { return p.PoolId },
		r.FormValue("NextToken"), ec2AtoiOr(r.FormValue("MaxResults"), 0), 0)
	if !ok {
		return
	}
	ec2WriteResponse(w, "DescribeIpv6Pools", "<ipv6PoolSet>"+ec2ItemsXML(page, ec2Ipv6PoolBodyXML)+"</ipv6PoolSet>"+ec2NextTokenXML(next))
}

// handleGetAssociatedIpv6PoolCidrs lists the VPC IPv6 CIDR blocks taken from
// the pool.
func handleGetAssociatedIpv6PoolCidrs(w http.ResponseWriter, r *http.Request) {
	poolID := r.FormValue("PoolId")
	if poolID == "" {
		ec2ErrorXML(w, "MissingParameter", "The request must contain the parameter PoolId", http.StatusBadRequest)
		return
	}
	held := ec2VpcCidrAssocs.Filter(func(a EC2VpcCidrAssoc) bool { return a.Ipv6Pool == poolID && a.Ipv6CidrBlock != "" })
	page, next, ok := awsKeyPage(w, ec2BadToken, held, func(a EC2VpcCidrAssoc) string { return a.Ipv6CidrBlock },
		r.FormValue("NextToken"), ec2AtoiOr(r.FormValue("MaxResults"), 0), 0)
	if !ok {
		return
	}
	ec2WriteResponse(w, "GetAssociatedIpv6PoolCidrs", "<ipv6CidrAssociationSet>"+ec2ItemsXML(page, func(a EC2VpcCidrAssoc) string {
		return fmt.Sprintf("<ipv6Cidr>%s</ipv6Cidr><associatedResource>%s</associatedResource>", a.Ipv6CidrBlock, a.VpcId)
	})+"</ipv6CidrAssociationSet>"+ec2NextTokenXML(next))
}

// ec2Ipv6PoolBlock is the VPC block a request takes from a BYOIP IPv6 pool:
// the block it names, which must lie in the pool and overlap no block already
// taken, or the first free /56 when it names none.
func ec2Ipv6PoolBlock(poolID, requested string) (string, *ec2Problem) {
	pool, ok := ec2Ipv6Pools.Get(poolID)
	if !ok {
		return "", &ec2Problem{"InvalidParameterValue", fmt.Sprintf("The IPv6 pool ID '%s' does not exist", poolID)}
	}
	var taken []netip.Prefix
	for _, a := range ec2VpcCidrAssocs.List() {
		if p, err := netip.ParsePrefix(a.Ipv6CidrBlock); err == nil {
			taken = append(taken, p)
		}
	}
	free := func(p netip.Prefix) bool {
		for _, t := range taken {
			if t.Overlaps(p) {
				return false
			}
		}
		return true
	}
	if requested != "" {
		want, err := netip.ParsePrefix(requested)
		if err != nil || !want.Addr().Is6() || want.Masked() != want {
			return "", &ec2Problem{"InvalidParameterValue", fmt.Sprintf("Value (%s) for parameter ipv6CidrBlock is invalid. This is not a valid IPv6 CIDR block.", requested)}
		}
		for _, cidr := range pool.PoolCidrBlocks {
			block := netip.MustParsePrefix(cidr)
			if block.Bits() <= want.Bits() && block.Contains(want.Addr()) {
				if !free(want) {
					return "", &ec2Problem{"InvalidParameterValue", fmt.Sprintf("The CIDR '%s' overlaps an IPv6 CIDR block already taken from pool %s.", requested, poolID)}
				}
				return want.String(), nil
			}
		}
		return "", &ec2Problem{"InvalidParameterValue", fmt.Sprintf("The CIDR '%s' is not within pool %s.", requested, poolID)}
	}
	for _, cidr := range pool.PoolCidrBlocks {
		block := netip.MustParsePrefix(cidr)
		if block.Bits() > ec2VpcIpv6BlockSize {
			continue
		}
		step := new(big.Int).Lsh(big.NewInt(1), 128-ec2VpcIpv6BlockSize)
		count := new(big.Int).Lsh(big.NewInt(1), uint(ec2VpcIpv6BlockSize-block.Bits()))
		base := new(big.Int).SetBytes(block.Addr().AsSlice())
		for i := new(big.Int); i.Cmp(count) < 0; i.Add(i, big.NewInt(1)) {
			addr := new(big.Int).Add(base, new(big.Int).Mul(i, step))
			var raw [16]byte
			addr.FillBytes(raw[:])
			candidate := netip.PrefixFrom(netip.AddrFrom16(raw), ec2VpcIpv6BlockSize)
			if free(candidate) {
				return candidate.String(), nil
			}
		}
	}
	return "", &ec2Problem{"InvalidParameterValue", fmt.Sprintf("The pool %s has no free IPv6 CIDR block.", poolID)}
}
