package ipam

import (
	"errors"
	"fmt"
	"math/big"
	"net"
	"sync"
)

var ErrNoAvailableIP = errors.New("no available IP address in subnet")

// ErrAddressInUse is the error a request for an address leased to another
// owner wraps.
var ErrAddressInUse = errors.New("IP address already leased")

// IPAM tracks explicit leases for a subnet. It allocates from the CIDR's
// address space and the current leases, never from store length or creation
// order.
type IPAM struct {
	mu       sync.Mutex
	network  *net.IPNet
	gateway  net.IP
	reserved map[string]string
	first    int
	last     int
}

// NewIPAM reserves the network address, the gateway and the broadcast address.
func NewIPAM(cidr string, gateway net.IP) (*IPAM, error) {
	return NewIPAMWithReserved(cidr, gateway, HostReservation{First: 1, Last: 1})
}

// HostReservation is how many addresses at each end of a subnet a cloud keeps
// for itself. First counts the network address and Last the broadcast address,
// so neither may be below one.
type HostReservation struct {
	First int
	Last  int
}

// NewIPAMWithReserved hands out only the addresses a cloud leaves to its
// tenants: Amazon VPC and Azure Virtual Network keep the first four and the
// last, Google Cloud VPC the first two and the last two. The gateway stays
// reserved wherever it falls.
func NewIPAMWithReserved(cidr string, gateway net.IP, keep HostReservation) (*IPAM, error) {
	if keep.First < 1 || keep.Last < 1 {
		return nil, fmt.Errorf("a subnet reserves at least its network and broadcast addresses, got first=%d last=%d", keep.First, keep.Last)
	}
	ip, network, err := net.ParseCIDR(cidr)
	if err != nil {
		return nil, err
	}
	ip4 := ip.To4()
	if ip4 == nil {
		return nil, fmt.Errorf("only IPv4 subnets are supported by this substrate phase: %s", cidr)
	}
	network.IP = append(net.IP(nil), ip4...)
	if !network.Contains(gateway) {
		return nil, fmt.Errorf("gateway %s is outside %s", gateway, cidr)
	}
	return &IPAM{
		network:  network,
		gateway:  append(net.IP(nil), gateway.To4()...),
		reserved: map[string]string{gateway.String(): "gateway"},
		first:    keep.First,
		last:     keep.Last,
	}, nil
}

func (i *IPAM) Reserve(owner string, requested net.IP) (net.IP, error) {
	i.mu.Lock()
	defer i.mu.Unlock()

	if requested != nil {
		ip := requested.To4()
		if ip == nil || !i.network.Contains(ip) {
			return nil, fmt.Errorf("requested IP %s is not usable in %s", requested, i.network)
		}
		if i.hostReserved(ipToBig(ip)) {
			return nil, fmt.Errorf("requested IP %s is reserved in %s", requested, i.network)
		}
		key := ip.String()
		if current, ok := i.reserved[key]; ok {
			return nil, fmt.Errorf("%w: %s is leased to %s", ErrAddressInUse, ip, current)
		}
		i.reserved[key] = owner
		return append(net.IP(nil), ip...), nil
	}

	return i.reserveFree(owner, nil)
}

// ReserveFree leases the lowest free address that usable accepts, so a
// caller skips addresses another allocator of the same range still holds.
func (i *IPAM) ReserveFree(owner string, usable func(net.IP) bool) (net.IP, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.reserveFree(owner, usable)
}

func (i *IPAM) reserveFree(owner string, usable func(net.IP) bool) (net.IP, error) {
	start := new(big.Int).Add(ipToBig(i.network.IP), big.NewInt(int64(i.first)))
	end := new(big.Int).Sub(broadcastBig(i.network), big.NewInt(int64(i.last-1)))
	for n := start; n.Cmp(end) < 0; n.Add(n, big.NewInt(1)) {
		ip := bigToIPv4(n)
		key := ip.String()
		if _, ok := i.reserved[key]; ok {
			continue
		}
		if usable != nil && !usable(ip) {
			continue
		}
		i.reserved[key] = owner
		return append(net.IP(nil), ip...), nil
	}
	return nil, ErrNoAvailableIP
}

// ReserveBlock leases every address of the lowest free block of prefixLen
// bits that starts on a multiple of its size, so the block is a CIDR of its
// own.
func (i *IPAM) ReserveBlock(owner string, prefixLen int) (*net.IPNet, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	ones, _ := i.network.Mask.Size()
	if prefixLen < ones || prefixLen > 32 {
		return nil, fmt.Errorf("a /%d block does not fit in %s", prefixLen, i.network)
	}
	size := new(big.Int).Lsh(big.NewInt(1), uint(32-prefixLen))
	end := new(big.Int).Add(broadcastBig(i.network), big.NewInt(1))
	for start := ipToBig(i.network.IP); start.Cmp(end) < 0; start = new(big.Int).Add(start, size) {
		if i.blockFree(start, size) {
			for k := new(big.Int).Set(start); k.Cmp(new(big.Int).Add(start, size)) < 0; k.Add(k, big.NewInt(1)) {
				i.reserved[bigToIPv4(k).String()] = owner
			}
			return &net.IPNet{IP: bigToIPv4(start), Mask: net.CIDRMask(prefixLen, 32)}, nil
		}
	}
	return nil, ErrNoAvailableIP
}

func (i *IPAM) blockFree(start, size *big.Int) bool {
	for k := new(big.Int).Set(start); k.Cmp(new(big.Int).Add(start, size)) < 0; k.Add(k, big.NewInt(1)) {
		if _, held := i.reserved[bigToIPv4(k).String()]; held || i.hostReserved(k) {
			return false
		}
	}
	return true
}

func (i *IPAM) restore(owner string, ip net.IP) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if !i.network.Contains(ip) || i.hostReserved(ipToBig(ip)) {
		return
	}
	if _, held := i.reserved[ip.String()]; !held {
		i.reserved[ip.String()] = owner
	}
}

func (i *IPAM) Release(ip net.IP) {
	if ip == nil {
		return
	}
	ip4 := ip.To4()
	if ip4 == nil {
		// The allocator hands out only IPv4, so a non-IPv4 value is none of its
		// leases; return before the nil To4 below panics.
		return
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	key := ip4.String()
	if i.reserved[key] == "gateway" {
		return
	}
	delete(i.reserved, key)
}

func (i *IPAM) Gateway() net.IP {
	i.mu.Lock()
	defer i.mu.Unlock()
	return append(net.IP(nil), i.gateway...)
}

func (i *IPAM) CIDR() string {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.network.String()
}

func (i *IPAM) PrefixBits() int {
	i.mu.Lock()
	defer i.mu.Unlock()
	ones, _ := i.network.Mask.Size()
	return ones
}

func (i *IPAM) hostReserved(n *big.Int) bool {
	low := new(big.Int).Add(ipToBig(i.network.IP), big.NewInt(int64(i.first)))
	high := new(big.Int).Sub(broadcastBig(i.network), big.NewInt(int64(i.last-1)))
	return n.Cmp(low) < 0 || n.Cmp(high) >= 0
}

func broadcastBig(network *net.IPNet) *big.Int {
	start := ipToBig(network.IP)
	ones, bits := network.Mask.Size()
	hostCount := new(big.Int).Lsh(big.NewInt(1), uint(bits-ones))
	return new(big.Int).Add(start, new(big.Int).Sub(hostCount, big.NewInt(1)))
}

func ipToBig(ip net.IP) *big.Int {
	return new(big.Int).SetBytes(ip.To4())
}

func bigToIPv4(n *big.Int) net.IP {
	b := n.Bytes()
	out := make([]byte, 4)
	copy(out[4-len(b):], b)
	return net.IP(out)
}
