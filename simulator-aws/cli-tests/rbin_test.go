package aws_cli_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// `aws rbin` manages retention rules and `aws ec2` the resources they retain,
// against a simulator of their own: a locked Region-level rule retains every
// deleted snapshot in the Region for at least its unlock delay.
func TestRecycleBinCLI_RetentionRules(t *testing.T) {
	t.Parallel()
	url := startProcessModeSim(t)
	cli := func(args ...string) *exec.Cmd {
		cmd := exec.Command("aws", args...)
		cmd.Env = append(os.Environ(),
			"AWS_ENDPOINT_URL="+url,
			"AWS_ACCESS_KEY_ID=test",
			"AWS_SECRET_ACCESS_KEY=test",
			"AWS_DEFAULT_REGION=us-east-1",
			"AWS_PAGER=",
		)
		return cmd
	}
	text := func(args ...string) string {
		return strings.TrimSpace(runCLI(t, cli(append(args, "--output", "text")...)))
	}

	type rule struct {
		Identifier      string
		RuleArn         string
		Status          string
		LockState       string
		LockEndTime     string
		RetentionPeriod struct{ RetentionPeriodValue int }
		Description     string
	}
	parse := func(out string) rule {
		t.Helper()
		var r rule
		if err := json.Unmarshal([]byte(out), &r); err != nil {
			t.Fatalf("parse rule: %v\n%s", err, out)
		}
		return r
	}

	tagged := parse(runCLI(t, cli("rbin", "create-rule",
		"--retention-period", "RetentionPeriodValue=2,RetentionPeriodUnit=DAYS",
		"--resource-type", "EBS_SNAPSHOT",
		"--description", "Match snapshots with a specific tag",
		"--resource-tags", "ResourceTagKey=purpose,ResourceTagValue=production",
		"--tags", "Key=team,Value=storage",
		"--output", "json")))
	if tagged.Status != "available" || !strings.HasSuffix(tagged.RuleArn, ":rule/"+tagged.Identifier) {
		t.Fatalf("create-rule: got %+v", tagged)
	}
	if got := text("rbin", "list-tags-for-resource", "--resource-arn", tagged.RuleArn, "--query", "Tags[0].Value"); got != "storage" {
		t.Fatalf("list-tags-for-resource: got %q", got)
	}
	runCLI(t, cli("rbin", "tag-resource", "--resource-arn", tagged.RuleArn, "--tags", "Key=stage,Value=prod"))
	runCLI(t, cli("rbin", "untag-resource", "--resource-arn", tagged.RuleArn, "--tag-keys", "team"))
	if got := text("rbin", "list-tags-for-resource", "--resource-arn", tagged.RuleArn, "--query", "Tags[].Key"); got != "stage" {
		t.Fatalf("list-tags-for-resource after untag: got %q", got)
	}
	updated := parse(runCLI(t, cli("rbin", "update-rule", "--identifier", tagged.Identifier,
		"--retention-period", "RetentionPeriodValue=3,RetentionPeriodUnit=DAYS",
		"--description", "Retain for three days", "--output", "json")))
	if updated.RetentionPeriod.RetentionPeriodValue != 3 || updated.Description != "Retain for three days" {
		t.Fatalf("update-rule: got %+v", updated)
	}

	vol := text("ec2", "create-volume", "--availability-zone", "us-east-1a", "--size", "1", "--query", "VolumeId")
	snap := text("ec2", "create-snapshot", "--volume-id", vol,
		"--tag-specifications", "ResourceType=snapshot,Tags=[{Key=purpose,Value=production}]", "--query", "SnapshotId")
	runCLI(t, cli("ec2", "wait", "snapshot-completed", "--snapshot-ids", snap))
	runCLI(t, cli("ec2", "delete-snapshot", "--snapshot-id", snap))
	if got := text("ec2", "list-snapshots-in-recycle-bin", "--snapshot-id", snap, "--query", "Snapshots[0].SnapshotId"); got != snap {
		t.Fatalf("list-snapshots-in-recycle-bin: got %q, want %q", got, snap)
	}
	if got := text("ec2", "restore-snapshot-from-recycle-bin", "--snapshot-id", snap, "--query", "SnapshotId"); got != snap {
		t.Fatalf("restore-snapshot-from-recycle-bin: got %q", got)
	}
	if got := text("ec2", "describe-snapshots", "--snapshot-ids", snap, "--query", "Snapshots[0].State"); got != "completed" {
		t.Fatalf("describe-snapshots after restore: got %q", got)
	}

	vol2 := text("ec2", "create-volume", "--availability-zone", "us-east-1a", "--size", "1", "--query", "VolumeId")
	runCLI(t, cli("rbin", "create-rule", "--retention-period", "RetentionPeriodValue=1,RetentionPeriodUnit=DAYS",
		"--resource-type", "EBS_VOLUME"))
	runCLI(t, cli("ec2", "delete-volume", "--volume-id", vol2))
	if got := text("ec2", "list-volumes-in-recycle-bin", "--volume-ids", vol2, "--query", "Volumes[0].VolumeId"); got != vol2 {
		t.Fatalf("list-volumes-in-recycle-bin: got %q", got)
	}
	if got := text("ec2", "restore-volume-from-recycle-bin", "--volume-id", vol2, "--query", "Return"); got != "True" {
		t.Fatalf("restore-volume-from-recycle-bin: got %q", got)
	}

	locked := parse(runCLI(t, cli("rbin", "create-rule",
		"--retention-period", "RetentionPeriodValue=7,RetentionPeriodUnit=DAYS",
		"--resource-type", "EC2_IMAGE", "--description", "Match all AMIs",
		"--lock-configuration", "UnlockDelay={UnlockDelayUnit=DAYS,UnlockDelayValue=7}", "--output", "json")))
	if locked.LockState != "locked" {
		t.Fatalf("create-rule with a lock: got %+v", locked)
	}
	if out := runCLIExpectError(t, cli("rbin", "delete-rule", "--identifier", locked.Identifier)); !strings.Contains(out, "ConflictException") {
		t.Fatalf("delete-rule of a locked rule: got %q", out)
	}
	unlocked := parse(runCLI(t, cli("rbin", "unlock-rule", "--identifier", locked.Identifier, "--output", "json")))
	if unlocked.LockState != "pending_unlock" || unlocked.LockEndTime == "" {
		t.Fatalf("unlock-rule: got %+v", unlocked)
	}
	if got := text("rbin", "lock-rule", "--identifier", locked.Identifier,
		"--lock-configuration", "UnlockDelay={UnlockDelayUnit=DAYS,UnlockDelayValue=7}", "--query", "LockState"); got != "locked" {
		t.Fatalf("lock-rule during the unlock delay: got %q", got)
	}
	if got := text("rbin", "list-rules", "--resource-type", "EC2_IMAGE", "--lock-state", "locked", "--query", "Rules[0].Identifier"); got != locked.Identifier {
		t.Fatalf("list-rules: got %q", got)
	}
	if got := text("rbin", "get-rule", "--identifier", locked.Identifier, "--query", "Description"); got != "Match all AMIs" {
		t.Fatalf("get-rule: got %q", got)
	}

	runCLI(t, cli("rbin", "delete-rule", "--identifier", tagged.Identifier))
	if out := runCLIExpectError(t, cli("rbin", "get-rule", "--identifier", tagged.Identifier)); !strings.Contains(out, "ResourceNotFoundException") {
		t.Fatalf("get-rule after delete-rule: got %q", out)
	}
}
