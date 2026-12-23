package main

import (
	"crypto/rand"
	"fmt"
	"net/netip"
	"slices"
	"strings"
)

// Amazon VPC draws an interface's IPv6 addresses from its subnet's /64 and
// reserves the first four and the last address of each range, IPv4 or IPv6.

func ec2SubnetIPv6Block(subnetID string) (netip.Prefix, error) {
	subnet, ok := ec2Subnets.Get(subnetID)
	if !ok {
		return netip.Prefix{}, fmt.Errorf("subnet %q not found", subnetID)
	}
	if subnet.Ipv6CidrBlock == "" {
		return netip.Prefix{}, fmt.Errorf("subnet %s has no IPv6 CIDR block", subnetID)
	}
	block, err := netip.ParsePrefix(subnet.Ipv6CidrBlock)
	if err != nil {
		return netip.Prefix{}, fmt.Errorf("subnet %s IPv6 CIDR block %q: %w", subnetID, subnet.Ipv6CidrBlock, err)
	}
	return block.Masked(), nil
}

func ec2AddressReserved(block netip.Prefix, addr netip.Addr) bool {
	first := block.Addr()
	for range 4 {
		if addr == first {
			return true
		}
		first = first.Next()
	}
	return addr == ec2LastAddress(block)
}

func ec2LastAddress(block netip.Prefix) netip.Addr {
	if block.Addr().Is4() {
		b := block.Addr().As4()
		for bit := block.Bits(); bit < 32; bit++ {
			b[bit/8] |= 0x80 >> (bit % 8)
		}
		return netip.AddrFrom4(b)
	}
	b := block.Addr().As16()
	for bit := block.Bits(); bit < 128; bit++ {
		b[bit/8] |= 0x80 >> (bit % 8)
	}
	return netip.AddrFrom16(b)
}

// ec2SubnetIPv6InUse is every IPv6 address and prefix an interface in the
// subnet holds.
func ec2SubnetIPv6InUse(subnetID string) ([]netip.Addr, []netip.Prefix) {
	var addrs []netip.Addr
	var prefixes []netip.Prefix
	for _, eni := range ec2NetworkInterfaces.Filter(func(e EC2NetworkInterface) bool { return e.SubnetId == subnetID }) {
		for _, a := range eni.Ipv6Addresses {
			if addr, err := netip.ParseAddr(a); err == nil {
				addrs = append(addrs, addr)
			}
		}
		for _, p := range eni.Ipv6Prefixes {
			if prefix, err := netip.ParsePrefix(p); err == nil {
				prefixes = append(prefixes, prefix)
			}
		}
	}
	return addrs, prefixes
}

func ec2IPv6Taken(addr netip.Addr, addrs []netip.Addr, prefixes []netip.Prefix) bool {
	return slices.Contains(addrs, addr) || slices.ContainsFunc(prefixes, func(p netip.Prefix) bool { return p.Contains(addr) })
}

// ec2IPv6InBlock fills the host bits of block with random ones.
func ec2IPv6InBlock(block netip.Prefix, bits int) netip.Prefix {
	var random [16]byte
	_, _ = rand.Read(random[:])
	b := block.Addr().As16()
	for bit := block.Bits(); bit < bits; bit++ {
		mask := byte(0x80 >> (bit % 8))
		b[bit/8] = b[bit/8]&^mask | random[bit/8]&mask
	}
	return netip.PrefixFrom(netip.AddrFrom16(b), bits).Masked()
}

// AllocateSubnetIPv6 picks count unused addresses at random in the subnet's
// IPv6 range, beside the ones the caller already holds.
func AllocateSubnetIPv6(subnetID string, count int, held ...string) ([]string, error) {
	block, err := ec2SubnetIPv6Block(subnetID)
	if err != nil {
		return nil, err
	}
	ec2SubnetIPAllocationMu.Lock()
	defer ec2SubnetIPAllocationMu.Unlock()
	addrs, prefixes := ec2SubnetIPv6InUse(subnetID)
	for _, h := range held {
		if addr, err := netip.ParseAddr(h); err == nil {
			addrs = append(addrs, addr)
		}
	}
	var out []string
	for attempts := 0; len(out) < count; attempts++ {
		if attempts > 64*count {
			return nil, fmt.Errorf("subnet %s exhausted: no IPv6 addresses left in %s", subnetID, block)
		}
		addr := ec2IPv6InBlock(block, 128).Addr()
		if ec2AddressReserved(block, addr) || ec2IPv6Taken(addr, addrs, prefixes) {
			continue
		}
		addrs = append(addrs, addr)
		out = append(out, addr.String())
	}
	return out, nil
}

// AllocateSubnetIPv6Prefixes picks count unused /80 prefixes in the subnet's
// IPv6 range, the length Amazon EC2 delegates.
func AllocateSubnetIPv6Prefixes(subnetID string, count int) ([]string, error) {
	block, err := ec2SubnetIPv6Block(subnetID)
	if err != nil {
		return nil, err
	}
	ec2SubnetIPAllocationMu.Lock()
	defer ec2SubnetIPAllocationMu.Unlock()
	addrs, prefixes := ec2SubnetIPv6InUse(subnetID)
	var out []string
	for attempts := 0; len(out) < count; attempts++ {
		if attempts > 64*count {
			return nil, fmt.Errorf("subnet %s exhausted: no IPv6 prefixes left in %s", subnetID, block)
		}
		prefix := ec2IPv6InBlock(block, 80)
		if prefix.Contains(block.Addr()) || prefix.Contains(ec2LastAddress(block)) ||
			slices.ContainsFunc(addrs, prefix.Contains) || slices.ContainsFunc(prefixes, prefix.Overlaps) {
			continue
		}
		prefixes = append(prefixes, prefix)
		out = append(out, prefix.String())
	}
	return out, nil
}

// ec2ClaimSubnetIPv6 checks addresses a caller names: each inside the
// subnet's range, outside its reserved addresses and free.
func ec2ClaimSubnetIPv6(subnetID string, requested []string, except string) ([]string, error) {
	block, err := ec2SubnetIPv6Block(subnetID)
	if err != nil {
		return nil, err
	}
	addrs, prefixes := ec2SubnetIPv6InUse(subnetID)
	if except != "" {
		if eni, ok := ec2NetworkInterfaces.Get(except); ok {
			addrs = slices.DeleteFunc(addrs, func(a netip.Addr) bool { return slices.Contains(eni.Ipv6Addresses, a.String()) })
		}
	}
	var out []string
	for _, r := range requested {
		addr, err := netip.ParseAddr(r)
		if err != nil || !addr.Is6() || addr.Is4In6() {
			return nil, fmt.Errorf("%q is not a valid IPv6 address", r)
		}
		if !block.Contains(addr) {
			return nil, fmt.Errorf("address %s is not in subnet %s's IPv6 range %s", addr, subnetID, block)
		}
		if ec2AddressReserved(block, addr) {
			return nil, fmt.Errorf("address %s is reserved in subnet %s", addr, subnetID)
		}
		if ec2IPv6Taken(addr, addrs, prefixes) {
			return nil, fmt.Errorf("address %s is already in use in subnet %s", addr, subnetID)
		}
		addrs = append(addrs, addr)
		out = append(out, addr.String())
	}
	return out, nil
}

func eniIPv6XML(eni EC2NetworkInterface) string {
	var b strings.Builder
	b.WriteString("<ipv6AddressesSet>")
	for _, a := range eni.Ipv6Addresses {
		fmt.Fprintf(&b, "<item><ipv6Address>%s</ipv6Address><isPrimaryIpv6>false</isPrimaryIpv6></item>", a)
	}
	b.WriteString("</ipv6AddressesSet><ipv6PrefixSet>")
	for _, p := range eni.Ipv6Prefixes {
		fmt.Fprintf(&b, "<item><ipv6Prefix>%s</ipv6Prefix></item>", p)
	}
	b.WriteString("</ipv6PrefixSet>")
	if len(eni.Ipv6Addresses) > 0 {
		fmt.Fprintf(&b, "<ipv6Address>%s</ipv6Address>", eni.Ipv6Addresses[0])
	}
	fmt.Fprintf(&b, "<ipv6Native>%t</ipv6Native><denyAllIgwTraffic>%t</denyAllIgwTraffic>", eni.PrivateIpAddress == "" && len(eni.Ipv6Addresses) > 0, eni.DenyAllIgwTraffic)
	return b.String()
}
