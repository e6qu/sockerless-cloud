package aws_cli_test

import (
	"strings"
	"testing"
	"time"
)

func snapshotForEBSCLI(t *testing.T, q func(args ...string) string) string {
	t.Helper()
	vol := q("ec2", "create-volume", "--availability-zone", "us-east-1a", "--size", "8",
		"--query", "VolumeId", "--output", "text")
	return q("ec2", "create-snapshot", "--volume-id", vol, "--query", "SnapshotId", "--output", "text")
}

func TestEC2CLI_EbsEncryptionByDefault(t *testing.T) {
	q := func(args ...string) string { return strings.TrimSpace(runCLI(t, awsCLI(args...))) }

	if v := q("ec2", "enable-ebs-encryption-by-default",
		"--query", "EbsEncryptionByDefault", "--output", "text"); v != "True" {
		t.Fatalf("enable: got %q, want True", v)
	}
	if v := q("ec2", "get-ebs-encryption-by-default",
		"--query", "EbsEncryptionByDefault", "--output", "text"); v != "True" {
		t.Fatalf("get after enable: got %q, want True", v)
	}
	if v := q("ec2", "disable-ebs-encryption-by-default",
		"--query", "EbsEncryptionByDefault", "--output", "text"); v != "False" {
		t.Fatalf("disable: got %q, want False", v)
	}

	const cmk = "arn:aws:kms:us-east-1:000000000000:key/aaaa1111-2222-3333-4444-555566667777"
	if v := q("ec2", "modify-ebs-default-kms-key-id", "--kms-key-id", cmk,
		"--query", "KmsKeyId", "--output", "text"); v != cmk {
		t.Fatalf("modify kms key: got %q, want %q", v, cmk)
	}
	if v := q("ec2", "get-ebs-default-kms-key-id",
		"--query", "KmsKeyId", "--output", "text"); v != cmk {
		t.Fatalf("get kms key: got %q, want %q", v, cmk)
	}
	if v := q("ec2", "reset-ebs-default-kms-key-id",
		"--query", "KmsKeyId", "--output", "text"); !strings.Contains(v, "aws/ebs") {
		t.Fatalf("reset kms key: got %q, want AWS-managed key", v)
	}
}

// TestEC2CLI_FastSnapshotRestores waits for fast snapshot restores to settle
// to enabled.
func TestEC2CLI_FastSnapshotRestores(t *testing.T) {
	t.Parallel()
	q := func(args ...string) string { return strings.TrimSpace(runCLI(t, awsCLI(args...))) }
	snap := snapshotForEBSCLI(t, q)

	n := q("ec2", "enable-fast-snapshot-restores",
		"--source-snapshot-ids", snap, "--availability-zones", "us-east-1a", "us-east-1b",
		"--query", "length(Successful)", "--output", "text")
	if n != "2" {
		t.Fatalf("enable-fast-snapshot-restores Successful: got %q, want 2", n)
	}

	// The AWS CLI has no waiter for fast snapshot restore, so poll its state.
	awaitState := func(az, want string) {
		t.Helper()
		for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(time.Second) {
			state := q("ec2", "describe-fast-snapshot-restores",
				"--filters", "Name=snapshot-id,Values="+snap, "Name=availability-zone,Values="+az,
				"--query", "FastSnapshotRestores[0].State", "--output", "text")
			if state == want {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("fast snapshot restore in %s is %q, want %q", az, state, want)
			}
		}
	}
	awaitState("us-east-1a", "enabled")
	awaitState("us-east-1b", "enabled")

	dis := q("ec2", "disable-fast-snapshot-restores",
		"--source-snapshot-ids", snap, "--availability-zones", "us-east-1a",
		"--query", "Successful[0].State", "--output", "text")
	if dis != "disabling" {
		t.Fatalf("disable state: got %q, want disabling", dis)
	}
	awaitState("us-east-1a", "disabled")
}

func TestEC2CLI_SnapshotTier(t *testing.T) {
	t.Parallel()
	q := func(args ...string) string { return strings.TrimSpace(runCLI(t, awsCLI(args...))) }
	snap := snapshotForEBSCLI(t, q)

	if v := q("ec2", "modify-snapshot-tier", "--snapshot-id", snap, "--storage-tier", "archive",
		"--query", "SnapshotId", "--output", "text"); v != snap {
		t.Fatalf("modify-snapshot-tier SnapshotId: got %q, want %q", v, snap)
	}

	perm := q("ec2", "restore-snapshot-tier", "--snapshot-id", snap, "--permanent-restore",
		"--query", "IsPermanentRestore", "--output", "text")
	if perm != "True" {
		t.Fatalf("restore-snapshot-tier IsPermanentRestore: got %q, want True", perm)
	}

	dur := q("ec2", "restore-snapshot-tier", "--snapshot-id", snap, "--temporary-restore-days", "7",
		"--query", "RestoreDuration", "--output", "text")
	if dur != "7" {
		t.Fatalf("restore-snapshot-tier RestoreDuration: got %q, want 7", dur)
	}

	runCLIExpectError(t, awsCLI("ec2", "restore-snapshot-from-recycle-bin", "--snapshot-id", snap))
}

func TestEC2CLI_SnapshotBlockPublicAccess(t *testing.T) {
	q := func(args ...string) string { return strings.TrimSpace(runCLI(t, awsCLI(args...))) }

	if v := q("ec2", "enable-snapshot-block-public-access", "--state", "block-all-sharing",
		"--query", "State", "--output", "text"); v != "block-all-sharing" {
		t.Fatalf("enable: got %q, want block-all-sharing", v)
	}
	if v := q("ec2", "get-snapshot-block-public-access-state",
		"--query", "State", "--output", "text"); v != "block-all-sharing" {
		t.Fatalf("get after enable: got %q, want block-all-sharing", v)
	}
	if v := q("ec2", "disable-snapshot-block-public-access",
		"--query", "State", "--output", "text"); v != "unblocked" {
		t.Fatalf("disable: got %q, want unblocked", v)
	}
	if v := q("ec2", "get-snapshot-block-public-access-state",
		"--query", "State", "--output", "text"); v != "unblocked" {
		t.Fatalf("get after disable: got %q, want unblocked", v)
	}
}

func TestEC2CLI_VolumeAttribute(t *testing.T) {
	t.Parallel()
	q := func(args ...string) string { return strings.TrimSpace(runCLI(t, awsCLI(args...))) }

	vol := q("ec2", "create-volume", "--availability-zone", "us-east-1a", "--size", "8",
		"--query", "VolumeId", "--output", "text")

	if v := q("ec2", "describe-volume-attribute", "--volume-id", vol, "--attribute", "autoEnableIO",
		"--query", "AutoEnableIO.Value", "--output", "text"); v != "False" {
		t.Fatalf("autoEnableIO default: got %q, want False", v)
	}

	runCLI(t, awsCLI("ec2", "modify-volume-attribute", "--volume-id", vol, "--auto-enable-io"))

	if v := q("ec2", "describe-volume-attribute", "--volume-id", vol, "--attribute", "autoEnableIO",
		"--query", "AutoEnableIO.Value", "--output", "text"); v != "True" {
		t.Fatalf("autoEnableIO after modify: got %q, want True", v)
	}
}
