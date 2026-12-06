package main

import (
	"fmt"
	"log"
	"net"
	"strings"
	"sync"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/ipam"
)

// Each NAT IP address offers 64,512 source ports, the well-known ones
// excepted, and a VM takes 64 of them unless the NAT sets minPortsPerVm
// (cloud-nat-ports-and-addresses.md.gz).
const (
	gcpNATPortsPerAddress      = 64512
	gcpNATDefaultMinPortsPerVM = 64
)

type gcpNATAutoAddressSet struct {
	Addresses []string `json:"addresses"`
}

var (
	gcpNATAutoAddresses   sim.Store[gcpNATAutoAddressSet]
	gcpNATAutoAddressesMu sync.Mutex
)

func gcpNATKey(routerSelfLink, nat string) string { return routerSelfLink + "/nats/" + nat }

func gcpNATAutoAllocates(nat ComputeRouterNAT) bool {
	return strings.EqualFold(nat.NatIpAllocateOption, "AUTO_ONLY") && !strings.EqualFold(nat.Type, "PRIVATE")
}

// The VMs a NAT serves: the instances of the subnetworks it covers that have
// no external address of their own and run.
func gcpNATServedVMs(router ComputeRouter) map[string]int {
	served := map[string]int{}
	if gcpSubnetworks == nil || gcpInstances == nil {
		return served
	}
	project := gcpProjectFromSelfLink(router.SelfLink)
	network := gcpCanonicalComputeRef(router.Network, project, "global", "networks", "default")
	region := gcpLastPathElement(router.Region)
	for _, subnet := range gcpSubnetworks.Filter(func(subnet ComputeSubnetwork) bool {
		return gcpLastPathElement(subnet.Region) == region &&
			gcpCanonicalComputeRef(subnet.Network, gcpProjectFromSelfLink(subnet.SelfLink), "global", "networks", "default") == network
	}) {
		covering, ok := gcpCloudNATOf(subnet)
		if !ok || covering.router.SelfLink != router.SelfLink {
			continue
		}
		for _, inst := range gcpInstancesBySubnetwork.LookupAll(gcpInstances, subnet.SelfLink, func(inst ComputeInstance) []string {
			keys := make([]string, 0, len(inst.NetworkInterfaces))
			for _, ni := range inst.NetworkInterfaces {
				keys = append(keys, ni.Subnetwork)
			}
			return keys
		}) {
			if len(inst.NetworkInterfaces) == 0 || inst.NetworkInterfaces[0].Subnetwork != subnet.SelfLink {
				continue
			}
			if gcpInstanceHasExternalAddress(inst) || !gcpInstanceUsesPorts(inst) {
				continue
			}
			served[covering.nat.Name]++
		}
	}
	return served
}

func gcpInstanceHasExternalAddress(inst ComputeInstance) bool {
	for _, access := range inst.NetworkInterfaces[0].AccessConfigs {
		if access.Type == "" || strings.EqualFold(access.Type, "ONE_TO_ONE_NAT") {
			return true
		}
	}
	return false
}

func gcpInstanceUsesPorts(inst ComputeInstance) bool {
	switch inst.Status {
	case "PROVISIONING", "STAGING", "RUNNING", "REPAIRING", "":
		return true
	}
	return false
}

// The addresses a NAT needs for vms VMs at its minimum ports per VM.
func gcpNATAddressesNeeded(nat ComputeRouterNAT, vms int) int {
	ports := int(nat.MinPortsPerVm)
	if ports <= 0 {
		ports = gcpNATDefaultMinPortsPerVM
	}
	return (vms*ports + gcpNATPortsPerAddress - 1) / gcpNATPortsPerAddress
}

// Cloud NAT adds an address when its VMs need more ports than its addresses
// offer, and removes addresses only once no VM uses their ports: it does not
// move a VM between addresses, so a NAT whose VMs shrink keeps the addresses
// it has until none remains.
func gcpSyncNATAutoAddresses(router ComputeRouter) map[string][]string {
	gcpNATAutoAddressesMu.Lock()
	defer gcpNATAutoAddressesMu.Unlock()
	out := map[string][]string{}
	if gcpNATAutoAddresses == nil {
		return out
	}
	served := gcpNATServedVMs(router)
	for _, nat := range router.Nats {
		if !gcpNATAutoAllocates(nat) {
			continue
		}
		key := gcpNATKey(router.SelfLink, nat.Name)
		set, _ := gcpNATAutoAddresses.Get(key)
		need := gcpNATAddressesNeeded(nat, served[nat.Name])
		switch {
		case need == 0:
			gcpReleaseNATAutoAddresses(key, set)
			set = gcpNATAutoAddressSet{}
		case len(set.Addresses) < need:
			for len(set.Addresses) < need {
				ip, err := ipam.ReserveGCPPublicIPv4(fmt.Sprintf("%s/%d", key, len(set.Addresses)), nil)
				if err != nil {
					log.Printf("compute: cloud nat %s: reserve an address: %v", key, err)
					break
				}
				set.Addresses = append(set.Addresses, ip.String())
			}
			gcpNATAutoAddresses.Put(key, set)
		}
		out[nat.Name] = set.Addresses
	}
	return out
}

// Release the addresses of the NATs that no longer allocate automatically,
// which a switch to manual assignment deletes, or whose router is gone.
func gcpPruneNATAutoAddresses() {
	gcpNATAutoAddressesMu.Lock()
	defer gcpNATAutoAddressesMu.Unlock()
	if gcpNATAutoAddresses == nil || gcpRouters == nil {
		return
	}
	for _, row := range gcpNATAutoAddresses.ListPrefix("") {
		routerLink, natName, _ := strings.Cut(row.ID, "/nats/")
		if router, ok := gcpRouters.Get(routerLink); ok {
			if nat, ok := gcpRouterNATNamed(router, natName); ok && gcpNATAutoAllocates(nat) {
				continue
			}
		}
		gcpReleaseNATAutoAddresses(row.ID, row.Item)
	}
}

func gcpReleaseNATAutoAddresses(key string, set gcpNATAutoAddressSet) {
	for _, address := range set.Addresses {
		ipam.ReleasePublicIPv4(net.ParseIP(address))
	}
	gcpNATAutoAddresses.Delete(key)
}

func gcpRouterNATNamed(router ComputeRouter, name string) (ComputeRouterNAT, bool) {
	for _, nat := range router.Nats {
		if nat.Name == name {
			return nat, true
		}
	}
	return ComputeRouterNAT{}, false
}

func gcpRestoreNATAutoAddressLeases() {
	if gcpNATAutoAddresses == nil {
		return
	}
	for _, row := range gcpNATAutoAddresses.ListPrefix("") {
		for i, address := range row.Item.Addresses {
			ipam.RestoreGCPPublicIPv4(fmt.Sprintf("%s/%d", row.ID, i), address)
		}
	}
}

// The addresses a NAT the router configures translates to, with their mode:
// the ones it allocated, or the ones its configuration names.
type gcpNATAddressUse struct {
	address, resource, mode string
}

func gcpRouterNATAddresses(rt ComputeRouter) (map[string][]gcpNATAddressUse, map[string]int) {
	served := gcpNATServedVMs(rt)
	auto := gcpSyncNATAutoAddresses(rt)
	project := gcpProjectFromSelfLink(rt.SelfLink)
	region := gcpLastPathElement(rt.Region)
	out := map[string][]gcpNATAddressUse{}
	for _, nat := range rt.Nats {
		if gcpNATAutoAllocates(nat) {
			for _, address := range auto[nat.Name] {
				out[nat.Name] = append(out[nat.Name], gcpNATAddressUse{address: address, mode: "AUTO"})
			}
			continue
		}
		for _, ref := range nat.NatIps {
			link := normalizeComputeRegionalAddressRef(project, region, ref)
			use := gcpNATAddressUse{resource: "https://www.googleapis.com/compute/v1/" + link, mode: "MANUAL"}
			if gcpAddresses != nil {
				if addr, ok := gcpAddresses.Get(link); ok {
					use.address = addr.Address
				}
			}
			out[nat.Name] = append(out[nat.Name], use)
		}
	}
	return out, served
}

func gcpRouterNATStatus(rt ComputeRouter) []map[string]any {
	addresses, served := gcpRouterNATAddresses(rt)
	var status []map[string]any
	for _, nat := range rt.Nats {
		entry := map[string]any{
			"name":                          nat.Name,
			"numVmEndpointsWithNatMappings": served[nat.Name],
		}
		var auto, user, resources []string
		for _, use := range addresses[nat.Name] {
			if use.mode == "AUTO" {
				auto = append(auto, use.address)
				continue
			}
			resources = append(resources, use.resource)
			if use.address != "" {
				user = append(user, use.address)
			}
		}
		if len(auto) > 0 {
			entry["autoAllocatedNatIps"] = auto
		}
		if len(resources) > 0 {
			entry["userAllocatedNatIpResources"] = resources
			entry["userAllocatedNatIps"] = user
		}
		if !gcpNATAutoAllocates(nat) {
			if extra := gcpNATAddressesNeeded(nat, served[nat.Name]) - len(user); extra > 0 {
				entry["minExtraNatIpsNeeded"] = extra
			}
		}
		status = append(status, entry)
	}
	return status
}

// A NAT assigns its VMs to its addresses in order, so the first ones its VMs
// need are in use and the rest unused.
func gcpRouterNATIPInfo(rt ComputeRouter, natName string) []map[string]any {
	addresses, served := gcpRouterNATAddresses(rt)
	result := []map[string]any{}
	for _, nat := range rt.Nats {
		if natName != "" && nat.Name != natName {
			continue
		}
		inUse := gcpNATAddressesNeeded(nat, served[nat.Name])
		mappings := []map[string]any{}
		for i, use := range addresses[nat.Name] {
			if use.address == "" {
				continue
			}
			usage := "UNUSED"
			if i < inUse {
				usage = "IN_USE"
			}
			mappings = append(mappings, map[string]any{"natIp": use.address, "mode": use.mode, "usage": usage})
		}
		result = append(result, map[string]any{"natName": nat.Name, "natIpInfoMappings": mappings})
	}
	return result
}
