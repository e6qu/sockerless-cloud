package sim

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"maps"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"

	"github.com/e6qu/sockerless-cloud/sim/ipam"
)

// CloudNetwork is a cloud network resource — an Amazon VPC, a Compute Engine
// subnetwork, an Azure virtual network — realized as one engine network over
// the resource's own address range, so every member's engine-assigned address
// is the address the cloud API reports for its interface.
type CloudNetwork struct {
	// Name is the engine network's name, derived from the resource's ID.
	Name string
	// CIDR is the resource's IPv4 range.
	CIDR netip.Prefix
	// IPv6 are the resource's IPv6 ranges, which make the network dual
	// stack. A workload on it takes an IPv6 address only where it names one,
	// as a cloud interface holds only the IPv6 addresses assigned to it.
	IPv6 []netip.Prefix
	// Gateway is the address the cloud's router answers on; the zero value
	// takes the first host of CIDR, where Amazon VPC, Google Cloud VPC and
	// Azure Virtual Network all put it.
	Gateway netip.Addr
	// MTU is the largest packet the cloud network carries, which its
	// documentation states; zero leaves the engine's default.
	MTU int
	// Labels go on the engine network beside the simulator's own.
	Labels map[string]string
	// DynamicRange, when set, is the part of CIDR the engine allocates
	// addresses from; the simulator leases the rest itself, for workloads
	// the engine does not place.
	DynamicRange netip.Prefix
}

// EnsureCloudNetwork wraps ErrAddressRangeInUse when another live engine
// network already holds a range overlapping the requested one. The engine's
// IPAM admits one network per range, so two live cloud networks sharing a
// CIDR do not coexist on one engine.
var ErrAddressRangeInUse = errors.New("address range held by another engine network")

var cloudNetworkMu sync.Mutex

// EnsureCloudNetwork creates the engine network realizing a cloud network
// resource, or returns the one its name already holds. A range an engine
// network of a dead simulator run still holds is reclaimed first; a range a
// live or foreign network holds fails with ErrAddressRangeInUse. Returns the
// engine network's ID.
func EnsureCloudNetwork(ctx context.Context, spec CloudNetwork) (_ string, err error) {
	cloudNetworkMu.Lock()
	defer cloudNetworkMu.Unlock()
	cli := DockerClient()
	if err := RequireContainerRuntime("creating a cloud network"); err != nil {
		return "", err
	}
	if !spec.CIDR.IsValid() || !spec.CIDR.Addr().Is4() {
		return "", fmt.Errorf("cloud network %s: %q is not an IPv4 range", spec.Name, spec.CIDR)
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for _, block := range spec.IPv6 {
		if !block.IsValid() || !block.Addr().Is6() || block.Addr().Is4In6() {
			return "", fmt.Errorf("cloud network %s: %q is not an IPv6 range", spec.Name, block)
		}
	}
	if len(spec.IPv6) > 0 {
		if err := requireDualStackEngine(ctx); err != nil {
			return "", fmt.Errorf("cloud network %s: %w", spec.Name, err)
		}
	}
	var reattach []reattachment
	if existing, err := cli.NetworkInspect(ctx, spec.Name, client.NetworkInspectOptions{}); err == nil {
		if sameIPv6Ranges(existing.Network.IPAM.Config, spec.IPv6) {
			networkIPv6.Store(spec.Name, existing.Network.EnableIPv6)
			return existing.Network.ID, nil
		}
		// The engine adds no range to a network it made, so a network whose
		// resource gained or lost an IPv6 range is made again, and what was
		// on it comes back at the addresses it held.
		if reattach, err = detachAll(ctx, spec.Name, existing.Network.Containers); err != nil {
			return "", fmt.Errorf("cloud network %s: recreate with its IPv6 ranges: %w", spec.Name, err)
		}
		if _, err := cli.NetworkRemove(ctx, spec.Name, client.NetworkRemoveOptions{}); err != nil && !cerrdefs.IsNotFound(err) {
			return "", fmt.Errorf("cloud network %s: recreate with its IPv6 ranges: %w", spec.Name, err)
		}
		networkIPv6.Delete(spec.Name)
		defer func() {
			for _, r := range reattach {
				if connectErr := r.connect(spec.Name); connectErr != nil {
					err = errors.Join(err, fmt.Errorf("cloud network %s: reattach %s: %w", spec.Name, r.container, connectErr))
				}
			}
		}()
	}
	gateway := spec.Gateway
	if !gateway.IsValid() {
		gateway = spec.CIDR.Masked().Addr().Next()
	}
	create := func() (string, error) {
		config := network.IPAMConfig{Subnet: spec.CIDR.Masked(), Gateway: gateway}
		if spec.DynamicRange.IsValid() {
			config.IPRange = spec.DynamicRange.Masked()
		}
		var options map[string]string
		if spec.MTU > 0 {
			options = map[string]string{"com.docker.network.driver.mtu": strconv.Itoa(spec.MTU)}
		}
		configs := []network.IPAMConfig{config}
		for _, block := range spec.IPv6 {
			configs = append(configs, network.IPAMConfig{Subnet: block.Masked()})
		}
		ipv6 := len(spec.IPv6) > 0
		resp, err := cli.NetworkCreate(ctx, spec.Name, client.NetworkCreateOptions{
			Driver:     "bridge",
			EnableIPv6: &ipv6,
			IPAM: &network.IPAM{
				Config: configs,
			},
			Options: options,
			Labels:  simulatorLabels(spec.Labels),
		})
		if err != nil {
			return "", err
		}
		networkIPv6.Store(spec.Name, ipv6)
		return resp.ID, nil
	}
	id, err := create()
	if err == nil {
		return id, nil
	}
	if existing, inspectErr := cli.NetworkInspect(ctx, spec.Name, client.NetworkInspectOptions{}); inspectErr == nil {
		networkIPv6.Store(spec.Name, existing.Network.EnableIPv6)
		return existing.Network.ID, nil
	}
	if !addressRangeInUseError(err) {
		return "", fmt.Errorf("cloud network create %s (%s): %w", spec.Name, spec.CIDR, err)
	}
	if reclaimOrphanedRange(ctx, cli, spec.CIDR) {
		if id, err = create(); err == nil {
			return id, nil
		}
	}
	return "", fmt.Errorf("cloud network create %s (%s): %w: %w", spec.Name, spec.CIDR, ErrAddressRangeInUse, err)
}

// platformRange is where platform networks take their ranges from: the
// shared address space of RFC 6598, which no cloud hands a customer resource,
// so a platform network never collides with a cloud network's CIDR.
var platformRange = netip.MustParsePrefix("100.64.0.0/10")

// EnsurePlatformNetwork creates the engine network the workloads on no cloud
// network join, or returns the one its name already holds, and reports its
// IPv4 range. The network takes a /24 of the shared address space chosen by
// its name, moving to the next /24 while a live network holds the chosen
// one, so two simulators on one engine each get their own. The engine
// allocates container addresses from the upper half of the /24; the lower
// half is the simulator's to lease through LeasePlatformAddress, for the
// sidecars, the node agent and the guests the engine does not place. A
// platform network without that split is recreated once nothing is attached
// to it.
func EnsurePlatformNetwork(ctx context.Context, name string, labels map[string]string) (string, netip.Prefix, error) {
	if err := RequireContainerRuntime("creating the platform network"); err != nil {
		return "", netip.Prefix{}, err
	}
	cli := DockerClient()
	inspectCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if existing, err := cli.NetworkInspect(inspectCtx, name, client.NetworkInspectOptions{}); err == nil {
		for _, cfg := range existing.Network.IPAM.Config {
			if !cfg.Subnet.IsValid() || !cfg.Subnet.Addr().Is4() {
				continue
			}
			if cfg.IPRange.IsValid() {
				return existing.Network.ID, cfg.Subnet, nil
			}
			if len(existing.Network.Containers) > 0 {
				return "", netip.Prefix{}, fmt.Errorf("platform network %s predates leased addresses and has containers attached; remove it once they are gone", name)
			}
			if _, err := cli.NetworkRemove(inspectCtx, existing.Network.ID, client.NetworkRemoveOptions{}); err != nil {
				return "", netip.Prefix{}, fmt.Errorf("platform network %s predates leased addresses: remove it: %w", name, err)
			}
			break
		}
	}
	const slots = 1 << 14 // /24s in a /10
	h := fnv.New32a()
	_, _ = h.Write([]byte(name))
	first := int(h.Sum32() % slots)
	base := platformRange.Addr().As4()
	for i := range slots {
		slot := (first + i) % slots
		addr := netip.AddrFrom4([4]byte{base[0], base[1] | byte(slot>>8), byte(slot), 0})
		cidr := netip.PrefixFrom(addr, 24)
		id, err := EnsureCloudNetwork(ctx, CloudNetwork{Name: name, CIDR: cidr, Labels: labels, DynamicRange: platformDynamicRange(cidr)})
		if err == nil {
			return id, cidr, nil
		}
		if !errors.Is(err, ErrAddressRangeInUse) {
			return "", netip.Prefix{}, err
		}
	}
	return "", netip.Prefix{}, fmt.Errorf("platform network %s: every /24 of %s is held by a live network", name, platformRange)
}

// platformDynamicRange is the upper half of a platform network's /24, which
// the engine allocates from.
func platformDynamicRange(cidr netip.Prefix) netip.Prefix {
	octets := cidr.Masked().Addr().As4()
	octets[3] = 128
	return netip.PrefixFrom(netip.AddrFrom4(octets), 25)
}

// platformLeases is the ledger of the lower half of each platform network:
// the simulator's own addresses, which the engine never allocates.
var platformLeases = struct {
	sync.Mutex
	byNetwork map[string]*ipam.IPAM
	ranges    map[string]netip.Prefix
}{byNetwork: map[string]*ipam.IPAM{}, ranges: map[string]netip.Prefix{}}

// platformLeaseFloor is the first address of a platform network the ledger
// leases: the addresses below it are the gateway's and the fixed ones the
// simulator's sidecars and node agent take.
const platformLeaseFloor = 16

func platformLedger(ctx context.Context, network string) (*ipam.IPAM, error) {
	platformLeases.Lock()
	defer platformLeases.Unlock()
	if ledger, ok := platformLeases.byNetwork[network]; ok {
		return ledger, nil
	}
	cli := DockerClient()
	if err := RequireContainerRuntime("leasing a platform address"); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	details, err := cli.NetworkInspect(ctx, network, client.NetworkInspectOptions{})
	if err != nil {
		return nil, fmt.Errorf("inspect platform network %s: %w", network, err)
	}
	var cidr netip.Prefix
	var gateway netip.Addr
	for _, cfg := range details.Network.IPAM.Config {
		if cfg.Subnet.IsValid() && cfg.Subnet.Addr().Is4() {
			if !cfg.IPRange.IsValid() {
				return nil, fmt.Errorf("platform network %s predates leased addresses; remove it once nothing is attached", network)
			}
			cidr, gateway = cfg.Subnet, cfg.Gateway
		}
	}
	if !cidr.IsValid() {
		return nil, fmt.Errorf("platform network %s has no IPv4 range", network)
	}
	if !gateway.IsValid() {
		gateway = cidr.Masked().Addr().Next()
	}
	// The ledger covers the lower half: everything from the floor up to the
	// engine's range, counted as the addresses the subnet keeps at each end.
	ledger, err := ipam.NewIPAMWithReserved(cidr.String(), net.IP(gateway.AsSlice()), ipam.HostReservation{First: platformLeaseFloor, Last: 1 << (32 - cidr.Bits() - 1)})
	if err != nil {
		return nil, err
	}
	// Containers attached already, this process's or an earlier one's, hold
	// their addresses whichever half they fall in.
	for id, endpoint := range details.Network.Containers {
		if endpoint.IPv4Address.IsValid() {
			_, _ = ledger.Reserve(id, net.IP(endpoint.IPv4Address.Addr().AsSlice()))
		}
	}
	platformLeases.byNetwork[network] = ledger
	platformLeases.ranges[network] = cidr
	return ledger, nil
}

// LeasePlatformAddress leases an address of the platform network to owner,
// the one requested when it is valid, and returns it with the release that
// gives it back. The engine never allocates the address to a container, so a
// guest the engine does not place can take it.
func LeasePlatformAddress(ctx context.Context, network, owner string, requested netip.Addr) (netip.Addr, func(), error) {
	ledger, err := platformLedger(ctx, network)
	if err != nil {
		return netip.Addr{}, nil, err
	}
	// A container holds its address on the engine until it is removed, which
	// a stop with a grace reaches after its lease went back; the engine's
	// view of the network says which addresses are still taken.
	held, err := attachedAddresses(ctx, network)
	if err != nil {
		return netip.Addr{}, nil, err
	}
	var ip net.IP
	if requested.IsValid() {
		if holder, ok := held[requested]; ok {
			return netip.Addr{}, nil, fmt.Errorf("platform network %s: %w: %s is attached as %s", network, ipam.ErrAddressInUse, requested, holder)
		}
		ip, err = ledger.Reserve(owner, net.IP(requested.AsSlice()))
	} else {
		ip, err = ledger.ReserveFree(owner, func(candidate net.IP) bool {
			addr, _ := netip.AddrFromSlice(candidate)
			_, taken := held[addr.Unmap()]
			return !taken
		})
	}
	if err != nil {
		return netip.Addr{}, nil, fmt.Errorf("platform network %s: %w", network, err)
	}
	addr, _ := netip.AddrFromSlice(ip)
	addr = addr.Unmap()
	return addr, func() { ledger.Release(ip) }, nil
}

// attachedAddresses lists the IPv4 addresses of the containers attached to
// the network, by the address, as the engine sees them now.
func attachedAddresses(ctx context.Context, network string) (map[netip.Addr]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	details, err := DockerClient().NetworkInspect(ctx, network, client.NetworkInspectOptions{})
	if err != nil {
		return nil, fmt.Errorf("inspect platform network %s: %w", network, err)
	}
	held := make(map[netip.Addr]string, len(details.Network.Containers))
	for id, endpoint := range details.Network.Containers {
		if endpoint.IPv4Address.IsValid() {
			held[endpoint.IPv4Address.Addr().Unmap()] = id
		}
	}
	return held, nil
}

// ReservePlatformAddress records that owner holds addr on the platform
// network when the address is one of the network's — the address of a
// workload an earlier process placed there, which the engine's view of the
// network does not show for a guest — and returns the release. An address
// outside the network is another network's, and the release does nothing.
func ReservePlatformAddress(ctx context.Context, network string, addr netip.Addr, owner string) (func(), error) {
	ledger, err := platformLedger(ctx, network)
	if err != nil {
		return nil, err
	}
	platformLeases.Lock()
	cidr := platformLeases.ranges[network]
	platformLeases.Unlock()
	if !cidr.Contains(addr) {
		return func() {}, nil
	}
	ip := net.IP(addr.AsSlice())
	if _, err := ledger.Reserve(owner, ip); err != nil {
		if errors.Is(err, ipam.ErrAddressInUse) {
			// The engine's view already recorded it: a container's address.
			return func() {}, nil
		}
		return nil, fmt.Errorf("platform network %s: %w", network, err)
	}
	return func() { ledger.Release(ip) }, nil
}

// addressRangeInUseError classifies a network-create failure as "this range
// is taken": netavark reports "subnet … is already used on the host or by
// another config", Docker "Pool overlaps with other one on this address
// space". Anything else is a real daemon failure the caller must surface.
func addressRangeInUseError(err error) bool {
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "already used") || strings.Contains(msg, "overlap")
}

// reclaimOrphanedRange removes the simulator networks overlapping cidr that a
// dead simulator run created and that only that run's containers join,
// together with those containers, and reports whether it removed any.
//
// Every condition is load-bearing. The simulator label keeps the sweep inside
// networks this project made; the overlap keeps it to what blocks the caller.
// Containers a dead run left attached — the network's own sidecar, a workload
// its reaper never collected — use the network no more than an empty one; any
// other attached container means something still does. Only a dead owner
// makes a network an orphan: another live simulator on the host has idle
// networks too. So check the owner recorded on the network and on each
// attached container — same hostname, hence the same pid namespace, and a pid
// no process holds — and leave one whose owner cannot be checked.
func reclaimOrphanedRange(ctx context.Context, cli *client.Client, cidr netip.Prefix) bool {
	nets, err := cli.NetworkList(ctx, client.NetworkListOptions{
		Filters: client.Filters{}.Add("label", "sockerless-sim=true"),
	})
	if err != nil {
		return false
	}
	reclaimed := false
	for _, n := range nets.Items {
		if (simulatorRunID != "" && n.Labels["sockerless-sim-run"] == simulatorRunID) || !ownerIsDead(n.Labels) {
			continue
		}
		details, err := cli.NetworkInspect(ctx, n.ID, client.NetworkInspectOptions{})
		if err != nil {
			continue
		}
		overlaps := false
		for _, cfg := range details.Network.IPAM.Config {
			if cfg.Subnet.IsValid() && cfg.Subnet.Overlaps(cidr) {
				overlaps = true
				break
			}
		}
		if !overlaps || !removeOrphanedAttachments(ctx, cli, details.Network.Containers) {
			continue
		}
		if _, err := cli.NetworkRemove(ctx, n.ID, client.NetworkRemoveOptions{}); err == nil {
			reclaimed = true
		}
	}
	return reclaimed
}

// removeOrphanedAttachments removes the containers attached to a network,
// keyed by container ID, when every one is a simulator container whose
// owner is dead, and reports whether the network is left with none.
func removeOrphanedAttachments[T any](ctx context.Context, cli *client.Client, attached map[string]T) bool {
	for id := range attached {
		inspect, err := cli.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
		if err != nil || inspect.Container.Config == nil {
			return false
		}
		labels := inspect.Container.Config.Labels
		if labels["sockerless-sim"] != "true" || labels["sockerless-sim-run"] == simulatorRunID || !ownerIsDead(labels) {
			return false
		}
	}
	for id := range attached {
		if _, err := cli.ContainerRemove(ctx, id, client.ContainerRemoveOptions{Force: true, RemoveVolumes: true}); err != nil && !cerrdefs.IsNotFound(err) {
			return false
		}
	}
	return true
}

// ownerIsDead reports whether the process recorded on a simulator resource's
// labels is known to be gone: it ran on this host, and its pid is not held.
func ownerIsDead(labels map[string]string) bool {
	if labels["sockerless-sim-host"] == "" || labels["sockerless-sim-host"] != simulatorOwnerHost {
		return false
	}
	pid, err := strconv.Atoi(labels["sockerless-sim-pid"])
	if err != nil || pid <= 0 {
		return false
	}
	return !ProcessAlive(pid)
}

// ConnectContainerToNetworkAt connects a running container to an engine
// network at a fixed IPv4 address inside the network's range, with the given
// DNS aliases.
func ConnectContainerToNetworkAt(containerName, networkName string, aliases []string, ipv4 netip.Addr) error {
	return connectContainerToNetwork(containerName, networkName, aliases, ipv4, netip.Addr{}, 0)
}

// ConnectContainerToNetworkBehindGateway connects a container to a network
// at an address without that network ever providing the container's default
// gateway: the engine picks the gateway endpoint by priority and then by
// network name, and a container that bridges guests onto the networks it
// joins must keep its default route on the network it started on.
func ConnectContainerToNetworkBehindGateway(containerName, networkName string, ipv4 netip.Addr) error {
	return connectContainerToNetwork(containerName, networkName, nil, ipv4, netip.Addr{}, -1)
}

// DisconnectContainerFromNetwork takes a container off an engine network it
// joined; a network the engine no longer has is nothing to leave.
func DisconnectContainerFromNetwork(ctx context.Context, containerID, networkName string) error {
	cli := DockerClient()
	if err := RequireContainerRuntime("disconnecting a container from a network"); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	_, err := cli.NetworkDisconnect(ctx, networkName, client.NetworkDisconnectOptions{Container: containerID})
	if err != nil && !cerrdefs.IsNotFound(err) {
		return err
	}
	return nil
}

func connectContainerToNetwork(containerName, networkName string, aliases []string, ipv4, ipv6 netip.Addr, gwPriority int) error {
	cli := DockerClient()
	if err := RequireContainerRuntime("connecting a container to a network"); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	options, err := endpointIPv6Options(ctx, networkName, ipv6)
	if err != nil {
		return err
	}
	_, err = cli.NetworkConnect(ctx, networkName, client.NetworkConnectOptions{
		Container: containerName,
		EndpointConfig: &network.EndpointSettings{
			Aliases:    aliases,
			IPAMConfig: &network.EndpointIPAMConfig{IPv4Address: ipv4, IPv6Address: ipv6},
			GwPriority: gwPriority,
			DriverOpts: options,
		},
	})
	return err
}

// networkIPv6 records, by engine network name, whether the network is dual
// stack.
var networkIPv6 sync.Map

// endpointIPv6Options are the driver options of an endpoint on network: on
// a dual-stack network, an endpoint given no IPv6 address turns IPv6 off on
// its interface, and the engine then releases the IPv6 address it assigned.
// A workload holds only the IPv6 addresses its cloud interface holds.
func endpointIPv6Options(ctx context.Context, name string, ipv6 netip.Addr) (map[string]string, error) {
	if ipv6.IsValid() {
		return nil, nil
	}
	dual, ok := networkIPv6.Load(name)
	if !ok {
		cli := DockerClient()
		inspected, err := cli.NetworkInspect(ctx, name, client.NetworkInspectOptions{})
		if err != nil {
			if cerrdefs.IsNotFound(err) {
				return nil, nil
			}
			return nil, fmt.Errorf("inspect network %s: %w", name, err)
		}
		dual = inspected.Network.EnableIPv6
		networkIPv6.Store(name, dual)
	}
	if on, _ := dual.(bool); on {
		return map[string]string{"com.docker.network.endpoint.sysctls": "net.ipv6.conf.IFNAME.disable_ipv6=1"}, nil
	}
	return nil, nil
}

// ErrDualStackEngine marks an engine that cannot hold a dual-stack cloud
// network: one where a workload holds only the IPv6 addresses its cloud
// interface holds.
var ErrDualStackEngine = errors.New("the container engine cannot hold a dual-stack cloud network")

// dualStackEngineMajor is the first Docker Engine release that drops the IPv6
// address of an interface its endpoint sysctl turns IPv6 off on before it
// advertises the interface's addresses; an older one fails the container's
// start with "failed to advertise addresses".
const dualStackEngineMajor = 29

var dualStackEngine struct {
	once sync.Once
	err  error
}

func requireDualStackEngine(ctx context.Context) error {
	dualStackEngine.once.Do(func() {
		info, err := DockerClient().ServerVersion(ctx, client.ServerVersionOptions{})
		if err != nil {
			dualStackEngine.err = fmt.Errorf("read the container engine's version: %w", err)
			return
		}
		var components []string
		for _, c := range info.Components {
			components = append(components, c.Name)
		}
		dualStackEngine.err = dualStackEngineRefusal(info.Version, components)
	})
	return dualStackEngine.err
}

// dualStackEngineRefusal names why an engine of version, made of components,
// cannot hold a dual-stack cloud network, or is nil when it can.
func dualStackEngineRefusal(version string, components []string) error {
	for _, c := range components {
		if strings.EqualFold(c, "Podman Engine") {
			return fmt.Errorf("%w: Podman %s is not one the simulator holds them on; run Docker Engine %d or later", ErrDualStackEngine, version, dualStackEngineMajor)
		}
	}
	major, _, _ := strings.Cut(strings.TrimPrefix(version, "v"), ".")
	if n, err := strconv.Atoi(major); err != nil || n < dualStackEngineMajor {
		return fmt.Errorf("%w: Docker Engine %s keeps the IPv6 address of an interface whose IPv6 is off; run Docker Engine %d or later", ErrDualStackEngine, version, dualStackEngineMajor)
	}
	return nil
}

// reattachment is a container's place on a network about to be recreated.
type reattachment struct {
	container string
	endpoint  network.EndpointSettings
}

func detachAll(ctx context.Context, name string, attached map[string]network.EndpointResource) ([]reattachment, error) {
	cli := DockerClient()
	var out []reattachment
	for id := range attached {
		inspected, err := cli.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
		if err != nil {
			if cerrdefs.IsNotFound(err) {
				continue
			}
			return out, fmt.Errorf("inspect %s: %w", id, err)
		}
		var ep *network.EndpointSettings
		if inspected.Container.NetworkSettings != nil {
			ep = inspected.Container.NetworkSettings.Networks[name]
		}
		if ep == nil {
			continue
		}
		ipam := network.EndpointIPAMConfig{IPv4Address: ep.IPAddress}
		if ep.IPAMConfig != nil {
			ipam = *ep.IPAMConfig
			if !ipam.IPv4Address.IsValid() {
				ipam.IPv4Address = ep.IPAddress
			}
		}
		r := reattachment{container: id, endpoint: network.EndpointSettings{
			Aliases:    ep.Aliases,
			IPAMConfig: &ipam,
			MacAddress: ep.MacAddress,
			GwPriority: ep.GwPriority,
			DriverOpts: ep.DriverOpts,
		}}
		if _, err := cli.NetworkDisconnect(ctx, name, client.NetworkDisconnectOptions{Container: id, Force: true}); err != nil && !cerrdefs.IsNotFound(err) {
			return out, fmt.Errorf("disconnect %s: %w", id, err)
		}
		out = append(out, r)
	}
	return out, nil
}

// connect puts the container back on the recreated network, with IPv6 off
// on its interface unless it held a fixed IPv6 address.
func (r reattachment) connect(name string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	endpoint := r.endpoint
	options, err := endpointIPv6Options(ctx, name, endpoint.IPAMConfig.IPv6Address)
	if err != nil {
		return err
	}
	if options != nil {
		endpoint.DriverOpts = maps.Clone(endpoint.DriverOpts)
		if endpoint.DriverOpts == nil {
			endpoint.DriverOpts = map[string]string{}
		}
		maps.Copy(endpoint.DriverOpts, options)
	}
	_, err = DockerClient().NetworkConnect(ctx, name, client.NetworkConnectOptions{Container: r.container, EndpointConfig: &endpoint})
	return err
}

func sameIPv6Ranges(configs []network.IPAMConfig, want []netip.Prefix) bool {
	var have []netip.Prefix
	for _, c := range configs {
		if c.Subnet.Addr().Is6() {
			have = append(have, c.Subnet.Masked())
		}
	}
	if len(have) != len(want) {
		return false
	}
	for _, w := range want {
		if !slices.Contains(have, w.Masked()) {
			return false
		}
	}
	return true
}

// ContainerNetworkAddresses is a container's IPv4 address on each engine
// network it is attached to, by network name.
func ContainerNetworkAddresses(ctx context.Context, containerID string) (map[string]netip.Addr, error) {
	cli := DockerClient()
	if err := RequireContainerRuntime("inspecting a container's networks"); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	inspected, err := cli.ContainerInspect(ctx, containerID, client.ContainerInspectOptions{})
	if err != nil {
		return nil, fmt.Errorf("inspect %s: %w", containerID, err)
	}
	out := map[string]netip.Addr{}
	if inspected.Container.NetworkSettings == nil {
		return out, nil
	}
	for name, ep := range inspected.Container.NetworkSettings.Networks {
		if ep != nil && ep.IPAddress.IsValid() {
			out[name] = ep.IPAddress
		}
	}
	return out, nil
}

func ContainerEnvironment(ctx context.Context, containerID string) (map[string]string, error) {
	cli := DockerClient()
	if err := RequireContainerRuntime("inspecting a container's environment"); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	inspected, err := cli.ContainerInspect(ctx, containerID, client.ContainerInspectOptions{})
	if err != nil {
		return nil, fmt.Errorf("inspect %s: %w", containerID, err)
	}
	out := map[string]string{}
	if inspected.Container.Config == nil {
		return out, nil
	}
	for _, kv := range inspected.Container.Config.Env {
		k, v, _ := strings.Cut(kv, "=")
		out[k] = v
	}
	return out, nil
}

// ContainerIPv4On returns a container's address on the named engine network,
// or the zero value when it is not on it.
func ContainerIPv4On(ctx context.Context, containerID, network string) netip.Addr {
	cli := DockerClient()
	if cli == nil {
		return netip.Addr{}
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	inspected, err := cli.ContainerInspect(ctx, containerID, client.ContainerInspectOptions{})
	if err != nil || inspected.Container.NetworkSettings == nil {
		return netip.Addr{}
	}
	if ep := inspected.Container.NetworkSettings.Networks[network]; ep != nil && ep.IPAddress.IsValid() {
		return ep.IPAddress
	}
	return netip.Addr{}
}
