package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"unicode"
)

//go:embed ec2_platform_vendored.json
var ec2PlatformJSON []byte

// ec2PlatformFacts are the instance-family facts scripts/gen-aws-ec2-platform.go
// compiles from the vendored ec2-nitro-instances,
// ec2-launch-instance-boot-mode and ec2-nitrotpm-prerequisites pages.
type ec2PlatformFacts struct {
	NitroVirtualized      []string `json:"nitroVirtualized"`
	NitroBareMetal        []string `json:"nitroBareMetal"`
	UEFIExcluded          []string `json:"uefiExcluded"`
	UEFIExcludesBareMetal bool     `json:"uefiExcludesBareMetal"`
	NitroTPM              []string `json:"nitroTPM"`
}

var ec2Platform = sync.OnceValue(func() ec2PlatformFacts {
	var p ec2PlatformFacts
	if err := json.Unmarshal(ec2PlatformJSON, &p); err != nil {
		panic("vendored Amazon EC2 platform facts are not valid JSON: " + err.Error())
	}
	return p
})

const (
	ec2BootModeUEFI          = "uefi"
	ec2BootModeLegacyBIOS    = "legacy-bios"
	ec2BootModeUEFIPreferred = "uefi-preferred"
)

// ec2InstanceFamily splits "m7i-flex.large" into "m7i-flex" and "large".
func ec2InstanceFamily(instanceType string) (family, size string) {
	family, size, _ = strings.Cut(strings.ToLower(instanceType), ".")
	return family, size
}

// ec2FamilyMatches reports whether a family the pages name covers the
// instance's family: exactly, or as a generation the page names without its
// attribute letters ("P4" covers p4d and p4de).
func ec2FamilyMatches(listed []string, family string) bool {
	for _, name := range listed {
		if family == name {
			return true
		}
		if rest, ok := strings.CutPrefix(family, name); ok && name != "" &&
			unicode.IsDigit(rune(name[len(name)-1])) && rest != "" && unicode.IsLetter(rune(rest[0])) {
			return true
		}
	}
	return false
}

// Graviton instance types boot UEFI only, and launch UEFI by default.
func ec2InstanceTypeIsGraviton(instanceType string) bool {
	facts, ok := ec2LookupInstanceType(instanceType)
	return ok && slices.Contains(facts.Architectures, "arm64")
}

// "All instances built on the AWS Nitro System support both UEFI and Legacy
// BIOS, except the following: bare metal instances, DL1, G4ad, P4, …"; the
// instances outside the Nitro System boot Legacy BIOS.
func ec2InstanceTypeSupportsUEFI(instanceType string) bool {
	if ec2InstanceTypeIsGraviton(instanceType) {
		return true
	}
	p := ec2Platform()
	family, size := ec2InstanceFamily(instanceType)
	if strings.HasPrefix(size, "metal") {
		return !p.UEFIExcludesBareMetal && ec2FamilyMatches(p.NitroBareMetal, family) && !ec2FamilyMatches(p.UEFIExcluded, family)
	}
	return ec2FamilyMatches(p.NitroVirtualized, family) && !ec2FamilyMatches(p.UEFIExcluded, family)
}

func ec2InstanceTypeSupportsLegacyBIOS(instanceType string) bool {
	return !ec2InstanceTypeIsGraviton(instanceType)
}

// ec2InstanceTypeSupportsNitroTPM reports whether the family is one the
// NitroTPM requirements list; they list virtualized instance types only.
func ec2InstanceTypeSupportsNitroTPM(instanceType string) bool {
	family, size := ec2InstanceFamily(instanceType)
	return !strings.HasPrefix(size, "metal") && ec2FamilyMatches(ec2Platform().NitroTPM, family)
}

// ec2InstanceBoot resolves the boot mode an instance launches in and whether
// it carries a NitroTPM, from the AMI's boot mode parameter and TPM support
// and the instance type, as the launch-instance-boot-mode table decides it.
func ec2InstanceBoot(img EC2Image, instanceType string) (bootMode string, nitroTPM bool, err error) {
	uefi := ec2InstanceTypeSupportsUEFI(instanceType)
	legacy := ec2InstanceTypeSupportsLegacyBIOS(instanceType)
	switch img.BootMode {
	case ec2BootModeUEFI:
		if !uefi {
			return "", false, fmt.Errorf("the instance type '%s' does not support the boot mode '%s' of the image '%s'", instanceType, img.BootMode, img.ImageId)
		}
		bootMode = ec2BootModeUEFI
	case ec2BootModeLegacyBIOS:
		if !legacy {
			return "", false, fmt.Errorf("the instance type '%s' does not support the boot mode '%s' of the image '%s'", instanceType, img.BootMode, img.ImageId)
		}
		bootMode = ec2BootModeLegacyBIOS
	case ec2BootModeUEFIPreferred:
		bootMode = ec2BootModeLegacyBIOS
		if uefi {
			bootMode = ec2BootModeUEFI
		}
	default:
		bootMode = ec2BootModeLegacyBIOS
		if !legacy {
			bootMode = ec2BootModeUEFI
		}
	}
	if img.TpmSupport != "v2.0" {
		return bootMode, false, nil
	}
	if bootMode != ec2BootModeUEFI || !ec2InstanceTypeSupportsNitroTPM(instanceType) {
		return "", false, fmt.Errorf("the instance type '%s' does not support NitroTPM, which the image '%s' requires", instanceType, img.ImageId)
	}
	return bootMode, true, nil
}

func ec2ValidBootMode(mode string) bool {
	return mode == ec2BootModeUEFI || mode == ec2BootModeLegacyBIOS || mode == ec2BootModeUEFIPreferred
}
