package aws_cli_test

import (
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"strings"
	"testing"
)

// An AMI registered with UEFI boot and TPM support v2.0 launches instances with
// a NitroTPM, whose endorsement key get-instance-tpm-ek-pub returns, and a UEFI
// variable store that starts as the AMI's UEFI data.
func TestEC2CLI_NitroTPMAndUEFIData(t *testing.T) {
	t.Parallel()
	q := func(args ...string) string { return strings.TrimSpace(runCLI(t, awsCLI(args...))) }
	const uefiData = "eJwrzk/OTi3KSS0uBgAXRAQ/"
	location := q("ec2", "describe-images", "--image-ids", ec2AmazonLinuxAMI(t),
		"--query", "Images[0].ImageLocation", "--output", "text")
	ami := q("ec2", "register-image", "--name", "cli-nitrotpm-ami", "--architecture", "x86_64",
		"--root-device-name", "/dev/xvda", "--virtualization-type", "hvm", "--image-location", location,
		"--boot-mode", "uefi", "--tpm-support", "v2.0", "--uefi-data", uefiData,
		"--query", "ImageId", "--output", "text")
	if v := q("ec2", "describe-image-attribute", "--image-id", ami, "--attribute", "tpmSupport",
		"--query", "TpmSupport.Value", "--output", "text"); v != "v2.0" {
		t.Fatalf("describe-image-attribute tpmSupport: got %q, want v2.0", v)
	}

	vpc := q("ec2", "create-vpc", "--cidr-block", "10.87.0.0/16", "--query", "Vpc.VpcId", "--output", "text")
	subnet := q("ec2", "create-subnet", "--vpc-id", vpc, "--cidr-block", "10.87.1.0/24",
		"--query", "Subnet.SubnetId", "--output", "text")
	inst := q("ec2", "run-instances", "--image-id", ami, "--instance-type", "t3.micro", "--subnet-id", subnet,
		"--query", "Instances[0].InstanceId", "--output", "text")
	terminateCLIInstanceOnCleanup(t, inst)

	if v := q("ec2", "describe-instances", "--instance-ids", inst,
		"--query", "Reservations[0].Instances[0].[BootMode,CurrentInstanceBootMode,TpmSupport]", "--output", "text"); strings.Join(strings.Fields(v), " ") != "uefi uefi v2.0" {
		t.Fatalf("describe-instances boot fields: got %q, want 'uefi uefi v2.0'", v)
	}

	der := q("ec2", "get-instance-tpm-ek-pub", "--instance-id", inst,
		"--key-type", "rsa-2048", "--key-format", "der",
		"--query", "KeyValue", "--output", "text")
	raw, err := base64.StdEncoding.DecodeString(der)
	if err != nil {
		t.Fatalf("get-instance-tpm-ek-pub der: %v", err)
	}
	pub, err := x509.ParsePKIXPublicKey(raw)
	if err != nil {
		t.Fatalf("get-instance-tpm-ek-pub der is not a PKIX key: %v", err)
	}
	if k, ok := pub.(*rsa.PublicKey); !ok || k.N.BitLen() != 2048 {
		t.Fatalf("get-instance-tpm-ek-pub der: got %T, want a 2048-bit RSA key", pub)
	}
	// TPM_ALG_RSA, SHA-256 and the EK object attributes open the TPMT_PUBLIC.
	tpmt := q("ec2", "get-instance-tpm-ek-pub", "--instance-id", inst,
		"--key-type", "rsa-2048", "--key-format", "tpmt",
		"--query", "KeyValue", "--output", "text")
	if !strings.HasPrefix(tpmt, "AAEACwADALIAIINxl2dEhL") {
		t.Fatalf("get-instance-tpm-ek-pub tpmt: got %q", tpmt)
	}

	if v := q("ec2", "get-instance-uefi-data", "--instance-id", inst,
		"--query", "UefiData", "--output", "text"); v != uefiData {
		t.Fatalf("get-instance-uefi-data: got %q, want %q", v, uefiData)
	}
}
