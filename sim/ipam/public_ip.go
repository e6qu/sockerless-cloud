package ipam

import (
	"net"
	"sync"
)

var publicIPv4Pool = struct {
	sync.Mutex
	ipams map[string]*IPAM
}{
	ipams: mustPublicIPAMs(),
}

func ReservePublicIPv4(owner string, requested net.IP) (net.IP, error) {
	return reservePublicIPv4("default", owner, requested)
}

func ReserveAWSPublicIPv4(owner string, requested net.IP) (net.IP, error) {
	return reservePublicIPv4("aws", owner, requested)
}

func ReserveGCPPublicIPv4(owner string, requested net.IP) (net.IP, error) {
	return reservePublicIPv4("gcp", owner, requested)
}

func ReserveAzurePublicIPv4(owner string, requested net.IP) (net.IP, error) {
	return reservePublicIPv4("azure", owner, requested)
}

// ReserveAWSPublicIPv4Block leases an aligned block of the AWS public range,
// as Amazon provides a contiguous public IPv4 CIDR to an IPAM pool.
func ReserveAWSPublicIPv4Block(owner string, prefixLen int) (*net.IPNet, error) {
	publicIPv4Pool.Lock()
	defer publicIPv4Pool.Unlock()
	return publicIPv4Pool.ipams["aws"].ReserveBlock(owner, prefixLen)
}

// The pools live in memory, so a simulator that reloads its resources leases
// their addresses again before it allocates: otherwise it hands one out twice.
// An address outside the pool, or one a resource sharing it leased already,
// is left as it is.
func RestoreAWSPublicIPv4(owner, address string)   { restorePublicIPv4("aws", owner, address) }
func RestoreGCPPublicIPv4(owner, address string)   { restorePublicIPv4("gcp", owner, address) }
func RestoreAzurePublicIPv4(owner, address string) { restorePublicIPv4("azure", owner, address) }

func restorePublicIPv4(pool, owner, address string) {
	ip := net.ParseIP(address).To4()
	if ip == nil {
		return
	}
	publicIPv4Pool.Lock()
	defer publicIPv4Pool.Unlock()
	publicIPv4Pool.ipams[pool].restore(owner, ip)
}

func reservePublicIPv4(pool, owner string, requested net.IP) (net.IP, error) {
	publicIPv4Pool.Lock()
	defer publicIPv4Pool.Unlock()
	return publicIPv4Pool.ipams[pool].Reserve(owner, requested)
}

func ReleasePublicIPv4(ip net.IP) {
	publicIPv4Pool.Lock()
	defer publicIPv4Pool.Unlock()
	// Every pool owns a disjoint CIDR, so an address belongs to at most one
	// pool: at most one Release frees the lease, and the rest are no-ops on an
	// address not leased.
	for _, ipam := range publicIPv4Pool.ipams {
		ipam.Release(ip)
	}
}

func mustPublicIPAMs() map[string]*IPAM {
	// Each pool MUST use a disjoint CIDR: ReleasePublicIPv4 frees an address from
	// every pool, so overlapping ranges let one tenant's release free another
	// tenant's lease (and a same-IP reservation across two pools collide).
	specs := map[string]struct {
		cidr    string
		gateway net.IP
	}{
		"default": {"8.35.210.0/24", net.IPv4(8, 35, 210, 1)},
		"aws":     {"3.2.0.0/24", net.IPv4(3, 2, 0, 1)},
		"gcp":     {"8.34.210.0/24", net.IPv4(8, 34, 210, 1)},
		"azure":   {"13.82.0.0/24", net.IPv4(13, 82, 0, 1)},
	}
	ipams := make(map[string]*IPAM, len(specs))
	for name, spec := range specs {
		ipam, err := NewIPAM(spec.cidr, spec.gateway)
		if err != nil {
			panic(err)
		}
		ipams[name] = ipam
	}
	return ipams
}
