package main

import "github.com/e6qu/sockerless-cloud/sim/ipam"

// Lease again every public address the stored public IP addresses and App
// Service Environments hold, under the resource that reserved it, before the
// simulator allocates another.
func azureRestorePublicAddressLeases() {
	if azurePublicIPs != nil {
		for _, pip := range azurePublicIPs.List() {
			ipam.RestoreAzurePublicIPv4(pip.ID, pip.Properties.PublicIPAddress)
		}
	}
	if webHostingEnvironments != nil {
		for _, ase := range webHostingEnvironments.List() {
			for _, address := range aseNetworkingProperties(ase).WindowsOutboundIPAddresses {
				ipam.RestoreAzurePublicIPv4(ase.ID, address)
			}
		}
	}
}
