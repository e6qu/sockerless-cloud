package main

import (
	"slices"
	"strings"
	"testing"
)

// The cases come from the vendored ec2-nitro-instances,
// ec2-launch-instance-boot-mode and ec2-nitrotpm-prerequisites pages.
func TestEC2InstanceTypeBootSupport(t *testing.T) {
	for _, c := range []struct {
		instanceType      string
		uefi, legacy, tpm bool
	}{
		{"t3.micro", true, true, true},
		{"m7i-flex.large", true, true, true},
		{"t4g.nano", true, false, true},
		{"t2.micro", false, true, false},
		{"m5.metal", false, true, false},
		{"p4d.24xlarge", false, true, false},
		{"g4ad.xlarge", false, true, false},
		{"g4dn.xlarge", true, true, true},
	} {
		if got := ec2InstanceTypeSupportsUEFI(c.instanceType); got != c.uefi {
			t.Errorf("%s supports UEFI: got %t, want %t", c.instanceType, got, c.uefi)
		}
		if got := ec2InstanceTypeSupportsLegacyBIOS(c.instanceType); got != c.legacy {
			t.Errorf("%s supports Legacy BIOS: got %t, want %t", c.instanceType, got, c.legacy)
		}
		if got := ec2InstanceTypeSupportsNitroTPM(c.instanceType); got != c.tpm {
			t.Errorf("%s supports NitroTPM: got %t, want %t", c.instanceType, got, c.tpm)
		}
	}
}

func TestEC2InstanceBootResolution(t *testing.T) {
	for _, c := range []struct {
		bootMode, tpm, instanceType string
		want                        string
		wantTPM                     bool
	}{
		{"", "", "t3.micro", ec2BootModeLegacyBIOS, false},
		{"", "", "t4g.nano", ec2BootModeUEFI, false},
		{ec2BootModeUEFIPreferred, "", "t3.micro", ec2BootModeUEFI, false},
		{ec2BootModeUEFIPreferred, "", "t2.micro", ec2BootModeLegacyBIOS, false},
		{ec2BootModeUEFI, "v2.0", "t3.micro", ec2BootModeUEFI, true},
		{ec2BootModeLegacyBIOS, "", "t3.micro", ec2BootModeLegacyBIOS, false},
	} {
		img := EC2Image{ImageId: "ami-test", BootMode: c.bootMode, TpmSupport: c.tpm}
		got, tpm, err := ec2InstanceBoot(img, c.instanceType)
		if err != nil || got != c.want || tpm != c.wantTPM {
			t.Errorf("%q/%q on %s: got %q, %t, %v; want %q, %t", c.bootMode, c.tpm, c.instanceType, got, tpm, err, c.want, c.wantTPM)
		}
	}
	for _, c := range []struct{ bootMode, tpm, instanceType string }{
		{ec2BootModeUEFI, "", "t2.micro"},
		{ec2BootModeLegacyBIOS, "", "t4g.nano"},
		{ec2BootModeUEFI, "v2.0", "t2.micro"},
		{ec2BootModeLegacyBIOS, "v2.0", "t3.micro"},
	} {
		img := EC2Image{ImageId: "ami-test", BootMode: c.bootMode, TpmSupport: c.tpm}
		if _, _, err := ec2InstanceBoot(img, c.instanceType); err == nil {
			t.Errorf("%q/%q launches on %s", c.bootMode, c.tpm, c.instanceType)
		}
	}
}

func TestEC2ScreenText(t *testing.T) {
	rows := ec2ScreenText("\x1b[0;32mOK\x1b[0m boot\r\na\tb\n" + strings.Repeat("x", 85) + "\n\n")
	want := []string{"OK boot", "a       b", strings.Repeat("x", 80), "xxxxx"}
	if !slices.Equal(rows, want) {
		t.Fatalf("got %q, want %q", rows, want)
	}
	var many strings.Builder
	for i := range 40 {
		many.WriteString(strings.Repeat("y", i%3) + "\n")
	}
	if got := len(ec2ScreenText(many.String())); got != ec2ScreenRows {
		t.Fatalf("the screen holds %d rows, want %d", got, ec2ScreenRows)
	}
}
