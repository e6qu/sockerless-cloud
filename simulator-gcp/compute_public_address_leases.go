package main

import (
	"fmt"

	"github.com/e6qu/sockerless-cloud/sim/ipam"
)

// Lease again every external address the stored resources hold, under the
// owner that reserved it, before the simulator allocates another.
func gcpRestorePublicAddressLeases() {
	if gcpAddresses != nil {
		for _, addr := range gcpAddresses.List() {
			ipam.RestoreGCPPublicIPv4(addr.SelfLink, addr.Address)
		}
	}
	if gcpInstances != nil {
		for _, inst := range gcpInstances.List() {
			for i, nic := range inst.NetworkInterfaces {
				for j, config := range nic.AccessConfigs {
					ipam.RestoreGCPPublicIPv4(fmt.Sprintf("%s/networkInterfaces/%d/accessConfigs/%d", inst.SelfLink, i, j), config.NatIP)
				}
			}
		}
	}
	gcpRestoreNATAutoAddressLeases()
	if gcpForwardingRules != nil {
		for _, fr := range gcpForwardingRules.List() {
			ipam.RestoreGCPPublicIPv4(fr.SelfLink, fr.IPAddress)
		}
	}
}
