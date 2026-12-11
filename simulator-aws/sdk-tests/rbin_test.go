package aws_sdk_test

import (
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/aws-sdk-go-v2/service/rbin"
	rbintypes "github.com/aws/aws-sdk-go-v2/service/rbin/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The Recycle Bin tests run against a simulator of their own: a Region-level
// retention rule retains every deleted resource of its type in the Region, and
// a locked rule stays for at least its unlock delay.
func recycleBinClients(t *testing.T) (*rbin.Client, *ec2.Client) {
	t.Helper()
	url := startProcessModeSim(t)
	return rbin.NewFromConfig(sdkConfig(), func(o *rbin.Options) { o.BaseEndpoint = aws.String(url) }),
		ec2.NewFromConfig(sdkConfig(), func(o *ec2.Options) { o.BaseEndpoint = aws.String(url) })
}

func recycleBinDays(days int32) *rbintypes.RetentionPeriod {
	return &rbintypes.RetentionPeriod{RetentionPeriodValue: aws.Int32(days), RetentionPeriodUnit: rbintypes.RetentionPeriodUnitDays}
}

func recycleBinSnapshot(t *testing.T, c *ec2.Client, tags ...ec2types.Tag) string {
	t.Helper()
	vol, err := c.CreateVolume(ctx, &ec2.CreateVolumeInput{AvailabilityZone: aws.String("us-east-1a"), Size: aws.Int32(1)})
	require.NoError(t, err)
	input := &ec2.CreateSnapshotInput{VolumeId: vol.VolumeId, Description: aws.String("recycle bin")}
	if len(tags) > 0 {
		input.TagSpecifications = []ec2types.TagSpecification{{ResourceType: ec2types.ResourceTypeSnapshot, Tags: tags}}
	}
	snap, err := c.CreateSnapshot(ctx, input)
	require.NoError(t, err)
	require.NoError(t, ec2.NewSnapshotCompletedWaiter(c).Wait(ctx,
		&ec2.DescribeSnapshotsInput{SnapshotIds: []string{aws.ToString(snap.SnapshotId)}}, 2*time.Minute))
	return aws.ToString(snap.SnapshotId)
}

// A tag-level rule retains a deleted snapshot that carries one of its tags for
// the rule's retention period, and lets one without the tag be deleted; the
// retained snapshot restores, and a snapshot outside the bin does not.
func TestRecycleBin_TagLevelRuleRetainsTaggedSnapshots(t *testing.T) {
	t.Parallel()
	rb, c := recycleBinClients(t)
	created, err := rb.CreateRule(ctx, &rbin.CreateRuleInput{
		ResourceType:    rbintypes.ResourceTypeEbsSnapshot,
		RetentionPeriod: recycleBinDays(3),
		Description:     aws.String("keep production snapshots"),
		ResourceTags:    []rbintypes.ResourceTag{{ResourceTagKey: aws.String("purpose"), ResourceTagValue: aws.String("production")}},
		Tags:            []rbintypes.Tag{{Key: aws.String("team"), Value: aws.String("storage")}},
	})
	require.NoError(t, err)
	assert.Equal(t, rbintypes.RuleStatusAvailable, created.Status)
	assert.Regexp(t, `^[0-9a-zA-Z]{11}$`, aws.ToString(created.Identifier))
	assert.Equal(t, "arn:aws:rbin:us-east-1:123456789012:rule/"+aws.ToString(created.Identifier), aws.ToString(created.RuleArn))
	assert.Empty(t, created.LockState, "a rule never locked reports no lock state")

	kept := recycleBinSnapshot(t, c, ec2types.Tag{Key: aws.String("purpose"), Value: aws.String("production")})
	dropped := recycleBinSnapshot(t, c, ec2types.Tag{Key: aws.String("purpose"), Value: aws.String("testing")})
	before := time.Now()
	for _, id := range []string{kept, dropped} {
		_, err = c.DeleteSnapshot(ctx, &ec2.DeleteSnapshotInput{SnapshotId: aws.String(id)})
		require.NoError(t, err)
	}

	binned, err := c.ListSnapshotsInRecycleBin(ctx, &ec2.ListSnapshotsInRecycleBinInput{})
	require.NoError(t, err)
	require.Len(t, binned.Snapshots, 1, "only the snapshot carrying the rule's tag is retained")
	got := binned.Snapshots[0]
	assert.Equal(t, kept, aws.ToString(got.SnapshotId))
	assert.Equal(t, "recycle bin", aws.ToString(got.Description))
	require.NotNil(t, got.RecycleBinEnterTime)
	require.NotNil(t, got.RecycleBinExitTime)
	assert.WithinDuration(t, before, *got.RecycleBinEnterTime, time.Minute)
	assert.Equal(t, 72*time.Hour, got.RecycleBinExitTime.Sub(*got.RecycleBinEnterTime))

	_, err = c.DescribeSnapshots(ctx, &ec2.DescribeSnapshotsInput{SnapshotIds: []string{kept}})
	requireAWSErrorCode(t, err, "InvalidSnapshot.NotFound")
	_, err = c.RestoreSnapshotFromRecycleBin(ctx, &ec2.RestoreSnapshotFromRecycleBinInput{SnapshotId: aws.String(dropped)})
	requireAWSErrorCode(t, err, "InvalidSnapshot.NotFound")

	restored, err := c.RestoreSnapshotFromRecycleBin(ctx, &ec2.RestoreSnapshotFromRecycleBinInput{SnapshotId: aws.String(kept)})
	require.NoError(t, err)
	assert.Equal(t, kept, aws.ToString(restored.SnapshotId))
	assert.Equal(t, ec2types.SnapshotStateCompleted, restored.State)
	live, err := c.DescribeSnapshots(ctx, &ec2.DescribeSnapshotsInput{SnapshotIds: []string{kept}})
	require.NoError(t, err)
	require.Len(t, live.Snapshots, 1)
	empty, err := c.ListSnapshotsInRecycleBin(ctx, &ec2.ListSnapshotsInRecycleBinInput{})
	require.NoError(t, err)
	assert.Empty(t, empty.Snapshots)

	tags, err := rb.ListTagsForResource(ctx, &rbin.ListTagsForResourceInput{ResourceArn: created.RuleArn})
	require.NoError(t, err)
	assert.Equal(t, []rbintypes.Tag{{Key: aws.String("team"), Value: aws.String("storage")}}, tags.Tags)
	_, err = rb.TagResource(ctx, &rbin.TagResourceInput{ResourceArn: created.RuleArn,
		Tags: []rbintypes.Tag{{Key: aws.String("stage"), Value: aws.String("prod")}}})
	require.NoError(t, err)
	_, err = rb.UntagResource(ctx, &rbin.UntagResourceInput{ResourceArn: created.RuleArn, TagKeys: []string{"team"}})
	require.NoError(t, err)
	tags, err = rb.ListTagsForResource(ctx, &rbin.ListTagsForResourceInput{ResourceArn: created.RuleArn})
	require.NoError(t, err)
	assert.Equal(t, []rbintypes.Tag{{Key: aws.String("stage"), Value: aws.String("prod")}}, tags.Tags)

	_, err = rb.LockRule(ctx, &rbin.LockRuleInput{Identifier: created.Identifier,
		LockConfiguration: &rbintypes.LockConfiguration{UnlockDelay: &rbintypes.UnlockDelay{
			UnlockDelayValue: aws.Int32(7), UnlockDelayUnit: rbintypes.UnlockDelayUnitDays}}})
	requireAWSErrorCode(t, err, "ValidationException")

	_, err = rb.DeleteRule(ctx, &rbin.DeleteRuleInput{Identifier: created.Identifier})
	require.NoError(t, err)
	_, err = rb.GetRule(ctx, &rbin.GetRuleInput{Identifier: created.Identifier})
	requireAWSErrorCode(t, err, "ResourceNotFoundException")
}

// A Region-level rule retains every deleted resource of its type except those
// carrying an exclusion tag; the longest retention period among matching rules
// applies, and an update changes only what later deletions get.
func TestRecycleBin_RegionLevelRulesRetainVolumesAndAMIs(t *testing.T) {
	t.Parallel()
	rb, c := recycleBinClients(t)
	short, err := rb.CreateRule(ctx, &rbin.CreateRuleInput{
		ResourceType:        rbintypes.ResourceTypeEbsVolume,
		RetentionPeriod:     recycleBinDays(1),
		ExcludeResourceTags: []rbintypes.ResourceTag{{ResourceTagKey: aws.String("scratch"), ResourceTagValue: aws.String("true")}},
	})
	require.NoError(t, err)
	_, err = rb.CreateRule(ctx, &rbin.CreateRuleInput{
		ResourceType:    rbintypes.ResourceTypeEbsVolume,
		RetentionPeriod: recycleBinDays(5),
		ResourceTags:    []rbintypes.ResourceTag{{ResourceTagKey: aws.String("tier"), ResourceTagValue: aws.String("gold")}},
	})
	require.NoError(t, err)

	volume := func(tags ...ec2types.Tag) string {
		input := &ec2.CreateVolumeInput{AvailabilityZone: aws.String("us-east-1a"), Size: aws.Int32(1)}
		if len(tags) > 0 {
			input.TagSpecifications = []ec2types.TagSpecification{{ResourceType: ec2types.ResourceTypeVolume, Tags: tags}}
		}
		out, err := c.CreateVolume(ctx, input)
		require.NoError(t, err)
		return aws.ToString(out.VolumeId)
	}
	plain := volume()
	gold := volume(ec2types.Tag{Key: aws.String("tier"), Value: aws.String("gold")})
	scratch := volume(ec2types.Tag{Key: aws.String("scratch"), Value: aws.String("true")})
	for _, id := range []string{plain, gold, scratch} {
		_, err = c.DeleteVolume(ctx, &ec2.DeleteVolumeInput{VolumeId: aws.String(id)})
		require.NoError(t, err)
	}
	binned, err := c.ListVolumesInRecycleBin(ctx, &ec2.ListVolumesInRecycleBinInput{})
	require.NoError(t, err)
	stay := map[string]time.Duration{}
	for _, v := range binned.Volumes {
		require.NotNil(t, v.RecycleBinEnterTime)
		require.NotNil(t, v.RecycleBinExitTime)
		assert.Equal(t, int32(1), aws.ToInt32(v.Size))
		stay[aws.ToString(v.VolumeId)] = v.RecycleBinExitTime.Sub(*v.RecycleBinEnterTime)
	}
	assert.Equal(t, map[string]time.Duration{plain: 24 * time.Hour, gold: 120 * time.Hour}, stay,
		"the excluded volume is deleted, and the longest matching retention period applies")

	_, err = c.RestoreVolumeFromRecycleBin(ctx, &ec2.RestoreVolumeFromRecycleBinInput{VolumeId: aws.String(scratch)})
	requireAWSErrorCode(t, err, "InvalidVolume.NotFound")
	restored, err := c.RestoreVolumeFromRecycleBin(ctx, &ec2.RestoreVolumeFromRecycleBinInput{VolumeId: aws.String(plain)})
	require.NoError(t, err)
	assert.True(t, aws.ToBool(restored.Return))
	live, err := c.DescribeVolumes(ctx, &ec2.DescribeVolumesInput{VolumeIds: []string{plain}})
	require.NoError(t, err)
	require.Len(t, live.Volumes, 1)
	assert.Equal(t, ec2types.VolumeStateAvailable, live.Volumes[0].State)

	updated, err := rb.UpdateRule(ctx, &rbin.UpdateRuleInput{Identifier: short.Identifier, RetentionPeriod: recycleBinDays(2),
		Description: aws.String("two days")})
	require.NoError(t, err)
	assert.Equal(t, int32(2), aws.ToInt32(updated.RetentionPeriod.RetentionPeriodValue))
	_, err = rb.UpdateRule(ctx, &rbin.UpdateRuleInput{Identifier: short.Identifier, ResourceType: rbintypes.ResourceTypeEbsSnapshot})
	requireAWSErrorCode(t, err, "ValidationException")
	again := volume()
	_, err = c.DeleteVolume(ctx, &ec2.DeleteVolumeInput{VolumeId: aws.String(again)})
	require.NoError(t, err)
	listed, err := c.ListVolumesInRecycleBin(ctx, &ec2.ListVolumesInRecycleBinInput{VolumeIds: []string{gold, again}})
	require.NoError(t, err)
	require.Len(t, listed.Volumes, 2)
	for _, v := range listed.Volumes {
		want := 120 * time.Hour
		if aws.ToString(v.VolumeId) == again {
			want = 48 * time.Hour
		}
		assert.Equal(t, want, v.RecycleBinExitTime.Sub(*v.RecycleBinEnterTime), "the update applies to later deletions only")
	}

	_, err = rb.CreateRule(ctx, &rbin.CreateRuleInput{ResourceType: rbintypes.ResourceTypeEc2Image, RetentionPeriod: recycleBinDays(1)})
	require.NoError(t, err)
	amiSnap := recycleBinSnapshot(t, c)
	reg, err := c.RegisterImage(ctx, &ec2.RegisterImageInput{
		Name: aws.String("binned-ami"), Description: aws.String("an EBS-backed AMI"),
		Architecture: ec2types.ArchitectureValuesX8664, RootDeviceName: aws.String("/dev/sda1"),
		BlockDeviceMappings: []ec2types.BlockDeviceMapping{{DeviceName: aws.String("/dev/sda1"),
			Ebs: &ec2types.EbsBlockDevice{SnapshotId: aws.String(amiSnap), VolumeSize: aws.Int32(1)}}},
	})
	require.NoError(t, err)
	_, err = c.DeregisterImage(ctx, &ec2.DeregisterImageInput{ImageId: reg.ImageId})
	require.NoError(t, err)
	images, err := c.ListImagesInRecycleBin(ctx, &ec2.ListImagesInRecycleBinInput{ImageIds: []string{aws.ToString(reg.ImageId)}})
	require.NoError(t, err)
	require.Len(t, images.Images, 1)
	assert.Equal(t, "binned-ami", aws.ToString(images.Images[0].Name))
	assert.Equal(t, "an EBS-backed AMI", aws.ToString(images.Images[0].Description))
	restoredImage, err := c.RestoreImageFromRecycleBin(ctx, &ec2.RestoreImageFromRecycleBinInput{ImageId: reg.ImageId})
	require.NoError(t, err)
	assert.True(t, aws.ToBool(restoredImage.Return))
	described, err := c.DescribeImages(ctx, &ec2.DescribeImagesInput{ImageIds: []string{aws.ToString(reg.ImageId)}})
	require.NoError(t, err)
	require.Len(t, described.Images, 1)
}

// A Region-level rule locks with an unlock delay; while locked or within its
// unlock delay it can be neither updated nor deleted, and re-locking during
// the delay keeps the delay it was locked with.
func TestRecycleBin_LockedRuleRefusesChanges(t *testing.T) {
	t.Parallel()
	rb, _ := recycleBinClients(t)
	lock := func(days int32) *rbintypes.LockConfiguration {
		return &rbintypes.LockConfiguration{UnlockDelay: &rbintypes.UnlockDelay{
			UnlockDelayValue: aws.Int32(days), UnlockDelayUnit: rbintypes.UnlockDelayUnitDays}}
	}
	created, err := rb.CreateRule(ctx, &rbin.CreateRuleInput{
		ResourceType: rbintypes.ResourceTypeEbsSnapshot, RetentionPeriod: recycleBinDays(7), LockConfiguration: lock(10),
	})
	require.NoError(t, err)
	assert.Equal(t, rbintypes.LockStateLocked, created.LockState)
	require.NotNil(t, created.LockConfiguration)
	assert.Equal(t, int32(10), aws.ToInt32(created.LockConfiguration.UnlockDelay.UnlockDelayValue))

	_, err = rb.UpdateRule(ctx, &rbin.UpdateRuleInput{Identifier: created.Identifier, Description: aws.String("changed")})
	requireAWSErrorCode(t, err, "ConflictException")
	_, err = rb.DeleteRule(ctx, &rbin.DeleteRuleInput{Identifier: created.Identifier})
	requireAWSErrorCode(t, err, "ConflictException")
	_, err = rb.LockRule(ctx, &rbin.LockRuleInput{Identifier: created.Identifier, LockConfiguration: lock(10)})
	requireAWSErrorCode(t, err, "ConflictException")

	unlocked, err := rb.UnlockRule(ctx, &rbin.UnlockRuleInput{Identifier: created.Identifier})
	require.NoError(t, err)
	assert.Equal(t, rbintypes.LockStatePendingUnlock, unlocked.LockState)
	require.NotNil(t, unlocked.LockEndTime)
	assert.WithinDuration(t, time.Now().AddDate(0, 0, 10), *unlocked.LockEndTime, time.Minute)
	got, err := rb.GetRule(ctx, &rbin.GetRuleInput{Identifier: created.Identifier})
	require.NoError(t, err)
	assert.Equal(t, rbintypes.LockStatePendingUnlock, got.LockState)
	assert.True(t, unlocked.LockEndTime.Equal(aws.ToTime(got.LockEndTime)))
	_, err = rb.DeleteRule(ctx, &rbin.DeleteRuleInput{Identifier: created.Identifier})
	requireAWSErrorCode(t, err, "ConflictException")
	_, err = rb.UnlockRule(ctx, &rbin.UnlockRuleInput{Identifier: created.Identifier})
	requireAWSErrorCode(t, err, "ConflictException")

	_, err = rb.LockRule(ctx, &rbin.LockRuleInput{Identifier: created.Identifier, LockConfiguration: lock(20)})
	requireAWSErrorCode(t, err, "ValidationException")
	relocked, err := rb.LockRule(ctx, &rbin.LockRuleInput{Identifier: created.Identifier, LockConfiguration: lock(10)})
	require.NoError(t, err)
	assert.Equal(t, rbintypes.LockStateLocked, relocked.LockState)

	locked, err := rb.ListRules(ctx, &rbin.ListRulesInput{ResourceType: rbintypes.ResourceTypeEbsSnapshot, LockState: rbintypes.LockStateLocked})
	require.NoError(t, err)
	require.Len(t, locked.Rules, 1)
	assert.Equal(t, aws.ToString(created.Identifier), aws.ToString(locked.Rules[0].Identifier))
	none, err := rb.ListRules(ctx, &rbin.ListRulesInput{ResourceType: rbintypes.ResourceTypeEc2Image})
	require.NoError(t, err)
	assert.Empty(t, none.Rules)

	_, err = rb.CreateRule(ctx, &rbin.CreateRuleInput{
		ResourceType: rbintypes.ResourceTypeEbsSnapshot, RetentionPeriod: recycleBinDays(7), LockConfiguration: lock(7),
		ExcludeResourceTags: []rbintypes.ResourceTag{{ResourceTagKey: aws.String("skip")}},
	})
	requireAWSErrorCode(t, err, "ValidationException")
	_, err = rb.CreateRule(ctx, &rbin.CreateRuleInput{
		ResourceType: rbintypes.ResourceTypeEbsSnapshot, RetentionPeriod: recycleBinDays(7), LockConfiguration: lock(6),
	})
	requireAWSErrorCode(t, err, "ValidationException")
	_, err = rb.ListRules(ctx, &rbin.ListRulesInput{ResourceType: rbintypes.ResourceTypeEbsSnapshot, NextToken: aws.String("bm90LWEtdG9rZW4=")})
	requireAWSErrorCode(t, err, "ValidationException")
}
