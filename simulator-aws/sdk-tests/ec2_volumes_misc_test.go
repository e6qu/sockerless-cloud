package aws_sdk_test

import (
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/smithy-go"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestEC2_CreateSnapshotsSDK snapshots a running instance with a data volume;
// each SnapshotInfo carries the volume id, owner, size and tags.
func TestEC2_CreateSnapshotsSDK(t *testing.T) {
	t.Parallel()
	c := ec2Client()

	vpc, err := c.CreateVpc(ctx, &ec2.CreateVpcInput{CidrBlock: aws.String("10.210.0.0/16")})
	require.NoError(t, err)
	subnet := createSubnetFor(t, c, vpc.Vpc.VpcId, "10.210.1.0/24")
	run, err := c.RunInstances(ctx, &ec2.RunInstancesInput{
		ImageId: aws.String(ec2AmazonLinuxAMI(t)), InstanceType: types.InstanceTypeT3Micro,
		MinCount: aws.Int32(1), MaxCount: aws.Int32(1), SubnetId: subnet,
	})
	require.NoError(t, err)
	terminateEC2InstancesOnCleanup(t, c, run)
	instID := aws.ToString(run.Instances[0].InstanceId)

	vol, err := c.CreateVolume(ctx, &ec2.CreateVolumeInput{
		AvailabilityZone: aws.String("us-east-1a"), Size: aws.Int32(10),
	})
	require.NoError(t, err)
	_, err = c.AttachVolume(ctx, &ec2.AttachVolumeInput{
		VolumeId: vol.VolumeId, InstanceId: aws.String(instID), Device: aws.String("/dev/sdf"),
	})
	require.NoError(t, err)

	out, err := c.CreateSnapshots(ctx, &ec2.CreateSnapshotsInput{
		InstanceSpecification: &types.InstanceSpecification{InstanceId: aws.String(instID)},
		Description:           aws.String("multi-vol set"),
		TagSpecifications: []types.TagSpecification{{
			ResourceType: types.ResourceTypeSnapshot,
			Tags:         []types.Tag{{Key: aws.String("set"), Value: aws.String("nightly")}},
		}},
	})
	require.NoError(t, err)
	// The set covers the root volume and the data volume.
	require.Len(t, out.Snapshots, 2)
	byVol := map[string]types.SnapshotInfo{}
	for _, si := range out.Snapshots {
		byVol[aws.ToString(si.VolumeId)] = si
		assert.NotEmpty(t, aws.ToString(si.SnapshotId))
		require.Len(t, si.Tags, 1)
		assert.Equal(t, "nightly", aws.ToString(si.Tags[0].Value))
	}
	data, ok := byVol[aws.ToString(vol.VolumeId)]
	require.True(t, ok, "data volume is in the snapshot set")
	assert.Equal(t, int32(10), aws.ToInt32(data.VolumeSize))

	setIDs := make([]string, 0, len(out.Snapshots))
	for _, si := range out.Snapshots {
		setIDs = append(setIDs, aws.ToString(si.SnapshotId))
	}
	completed, err := ec2.NewSnapshotCompletedWaiter(c, func(o *ec2.SnapshotCompletedWaiterOptions) {
		o.MinDelay = waiterMinDelay
		o.MaxDelay = waiterMaxDelay
	}).WaitForOutput(ctx, &ec2.DescribeSnapshotsInput{SnapshotIds: setIDs}, time.Minute)
	require.NoError(t, err, "every snapshot in the set completes once its volume's data is captured")
	for _, snap := range completed.Snapshots {
		assert.Equal(t, "100%", aws.ToString(snap.Progress))
	}

	noBoot, err := c.CreateSnapshots(ctx, &ec2.CreateSnapshotsInput{
		InstanceSpecification: &types.InstanceSpecification{
			InstanceId:        aws.String(instID),
			ExcludeBootVolume: aws.Bool(true),
		},
	})
	require.NoError(t, err)
	require.Len(t, noBoot.Snapshots, 1)
	assert.Equal(t, aws.ToString(vol.VolumeId), aws.ToString(noBoot.Snapshots[0].VolumeId))
}

func TestEC2_VolumeStatusSDK(t *testing.T) {
	t.Parallel()
	c := ec2Client()

	vol, err := c.CreateVolume(ctx, &ec2.CreateVolumeInput{
		AvailabilityZone: aws.String("us-east-1a"), Size: aws.Int32(20), VolumeType: types.VolumeTypeGp3,
	})
	require.NoError(t, err)
	volID := aws.ToString(vol.VolumeId)

	st, err := c.DescribeVolumeStatus(ctx, &ec2.DescribeVolumeStatusInput{VolumeIds: []string{volID}})
	require.NoError(t, err)
	require.Len(t, st.VolumeStatuses, 1)
	assert.Equal(t, volID, aws.ToString(st.VolumeStatuses[0].VolumeId))
	assert.Equal(t, types.VolumeStatusInfoStatusOk, st.VolumeStatuses[0].VolumeStatus.Status)

	_, err = c.EnableVolumeIO(ctx, &ec2.EnableVolumeIOInput{VolumeId: aws.String(volID)})
	require.NoError(t, err)

	cp, err := c.CopyVolumes(ctx, &ec2.CopyVolumesInput{SourceVolumeId: aws.String(volID)})
	require.NoError(t, err)
	require.Len(t, cp.Volumes, 1)
	assert.NotEqual(t, volID, aws.ToString(cp.Volumes[0].VolumeId))
	assert.Equal(t, int32(20), aws.ToInt32(cp.Volumes[0].Size))

	// ImportVolume creates a volume through a conversion task.
	imp, err := c.ImportVolume(ctx, &ec2.ImportVolumeInput{
		AvailabilityZone: aws.String("us-east-1a"),
		Image:            &types.DiskImageDetail{Bytes: aws.Int64(1 << 30), Format: types.DiskImageFormatVmdk, ImportManifestUrl: aws.String("https://example/manifest")},
		Volume:           &types.VolumeDetail{Size: aws.Int64(8)},
	})
	require.NoError(t, err)
	assert.NotEmpty(t, aws.ToString(imp.ConversionTask.ConversionTaskId))
}

func TestEC2_RecycleBinSDK(t *testing.T) {
	t.Parallel()
	c := ec2Client()

	// The lists start empty.
	lv, err := c.ListVolumesInRecycleBin(ctx, &ec2.ListVolumesInRecycleBinInput{})
	require.NoError(t, err)
	assert.Empty(t, lv.Volumes)

	ls, err := c.ListSnapshotsInRecycleBin(ctx, &ec2.ListSnapshotsInRecycleBinInput{})
	require.NoError(t, err)
	assert.Empty(t, ls.Snapshots)

	locked, err := c.DescribeLockedSnapshots(ctx, &ec2.DescribeLockedSnapshotsInput{})
	require.NoError(t, err)
	assert.Empty(t, locked.Snapshots)

	_, err = c.RestoreVolumeFromRecycleBin(ctx, &ec2.RestoreVolumeFromRecycleBinInput{VolumeId: aws.String("vol-deadbeef")})
	requireAWSErrorCode(t, err, "InvalidVolume.NotFound")
}

// TestEC2_ReplaceRootVolumeSDK replaces a running instance's root volume three
// ways and reads each result inside the guest: the launch state drops what
// the guest wrote, a CreateImage snapshot brings back what it captured, and an
// AMI boots the other operating system.
func TestEC2_ReplaceRootVolumeSDK(t *testing.T) {
	t.Parallel()
	c := ec2Client()
	s := ssmClient()
	instID := ec2UserDataInstance(t, c, "10.211.0.0/16", "")
	launchRoot := ec2RootVolumeID(t, c, instID)
	ssmShell(t, s, instID, "echo written > /var/tmp/marker")

	_, err := c.CreateReplaceRootVolumeTask(ctx, &ec2.CreateReplaceRootVolumeTaskInput{
		InstanceId: aws.String(instID), ImageId: aws.String(ec2UbuntuAMI(t)), SnapshotId: aws.String("snap-0123456789abcdef0"),
	})
	requireAWSErrorCode(t, err, "InvalidParameterCombination")

	rrv, err := c.CreateReplaceRootVolumeTask(ctx, &ec2.CreateReplaceRootVolumeTaskInput{InstanceId: aws.String(instID)})
	require.NoError(t, err)
	assert.Equal(t, types.ReplaceRootVolumeTaskStatePending, rrv.ReplaceRootVolumeTask.TaskState)
	task := waitForReplaceRootVolumeTask(t, c, aws.ToString(rrv.ReplaceRootVolumeTask.ReplaceRootVolumeTaskId))
	assert.Equal(t, types.ReplaceRootVolumeTaskStateSucceeded, task.TaskState)
	assert.NotEmpty(t, aws.ToString(task.CompleteTime))
	restoredRoot := ec2RootVolumeID(t, c, instID)
	assert.NotEqual(t, launchRoot, restoredRoot, "the replacement is a new volume")
	assert.Equal(t, "gone\n", ssmShell(t, s, instID, "test -e /var/tmp/marker && echo kept || echo gone"),
		"the launch state holds nothing the guest wrote")
	vols, err := c.DescribeVolumes(ctx, &ec2.DescribeVolumesInput{VolumeIds: []string{launchRoot}})
	require.NoError(t, err)
	assert.Equal(t, types.VolumeStateAvailable, vols.Volumes[0].State, "the replaced root volume stays, detached")
	assert.Empty(t, vols.Volumes[0].Attachments)

	ssmShell(t, s, instID, "echo captured > /var/tmp/marker")
	img, err := c.CreateImage(ctx, &ec2.CreateImageInput{
		InstanceId: aws.String(instID), Name: aws.String(uniquename.New("replace-root")), NoReboot: aws.Bool(true),
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = c.DeregisterImage(ctx, &ec2.DeregisterImageInput{ImageId: img.ImageId})
	})
	images, err := ec2.NewImageAvailableWaiter(c, func(o *ec2.ImageAvailableWaiterOptions) {
		o.MinDelay = waiterMinDelay
		o.MaxDelay = waiterMaxDelay
	}).WaitForOutput(ctx, &ec2.DescribeImagesInput{ImageIds: []string{aws.ToString(img.ImageId)}}, 5*time.Minute)
	require.NoError(t, err)
	snapshotID := aws.ToString(images.Images[0].BlockDeviceMappings[0].Ebs.SnapshotId)
	ssmShell(t, s, instID, "rm /var/tmp/marker")

	rrv, err = c.CreateReplaceRootVolumeTask(ctx, &ec2.CreateReplaceRootVolumeTaskInput{
		InstanceId: aws.String(instID), SnapshotId: aws.String(snapshotID), DeleteReplacedRootVolume: aws.Bool(true),
	})
	require.NoError(t, err)
	task = waitForReplaceRootVolumeTask(t, c, aws.ToString(rrv.ReplaceRootVolumeTask.ReplaceRootVolumeTaskId))
	assert.Equal(t, types.ReplaceRootVolumeTaskStateSucceeded, task.TaskState)
	assert.Equal(t, snapshotID, aws.ToString(task.SnapshotId))
	assert.Equal(t, "captured\n", ssmShell(t, s, instID, "cat /var/tmp/marker"), "the snapshot restores what CreateImage captured")
	_, err = c.DescribeVolumes(ctx, &ec2.DescribeVolumesInput{VolumeIds: []string{restoredRoot}})
	requireAWSErrorCode(t, err, "InvalidVolume.NotFound")

	ubuntu := ec2UbuntuAMI(t)
	rrv, err = c.CreateReplaceRootVolumeTask(ctx, &ec2.CreateReplaceRootVolumeTaskInput{
		InstanceId: aws.String(instID), ImageId: aws.String(ubuntu), DeleteReplacedRootVolume: aws.Bool(true),
	})
	require.NoError(t, err)
	task = waitForReplaceRootVolumeTask(t, c, aws.ToString(rrv.ReplaceRootVolumeTask.ReplaceRootVolumeTaskId))
	assert.Equal(t, types.ReplaceRootVolumeTaskStateSucceeded, task.TaskState)
	desc, err := c.DescribeInstances(ctx, &ec2.DescribeInstancesInput{InstanceIds: []string{instID}})
	require.NoError(t, err)
	assert.Equal(t, ubuntu, aws.ToString(desc.Reservations[0].Instances[0].ImageId))
	assert.Equal(t, types.InstanceStateNameRunning, desc.Reservations[0].Instances[0].State.Name)
	assert.Equal(t, "ubuntu\n", ssmShell(t, s, instID, ". /etc/os-release; echo $ID"))

	listed, err := c.DescribeReplaceRootVolumeTasks(ctx, &ec2.DescribeReplaceRootVolumeTasksInput{
		Filters: []types.Filter{{Name: aws.String("instance-id"), Values: []string{instID}}},
	})
	require.NoError(t, err)
	assert.Len(t, listed.ReplaceRootVolumeTasks, 3)

	mac, err := c.CreateDelegateMacVolumeOwnershipTask(ctx, &ec2.CreateDelegateMacVolumeOwnershipTaskInput{
		InstanceId:     aws.String(instID),
		MacCredentials: aws.String("dGVzdA=="),
	})
	require.NoError(t, err)
	assert.Equal(t, types.MacModificationTaskTypeVolumeOwnershipDelegation, mac.MacModificationTask.TaskType)

	sip, err := c.CreateMacSystemIntegrityProtectionModificationTask(ctx, &ec2.CreateMacSystemIntegrityProtectionModificationTaskInput{
		InstanceId:                         aws.String(instID),
		MacCredentials:                     aws.String("dGVzdA=="),
		MacSystemIntegrityProtectionStatus: types.MacSystemIntegrityProtectionSettingStatusDisabled,
	})
	require.NoError(t, err)
	assert.Equal(t, types.MacModificationTaskTypeSIPModification, sip.MacModificationTask.TaskType)
}

func TestEC2_CoipCidrSDK(t *testing.T) {
	t.Parallel()
	c := ec2Client()

	pool, err := c.CreateCoipPool(ctx, &ec2.CreateCoipPoolInput{
		LocalGatewayRouteTableId: aws.String("lgw-rtb-0123456789abcdef0"),
	})
	require.NoError(t, err)
	poolID := aws.ToString(pool.CoipPool.PoolId)
	require.NotEmpty(t, poolID)

	add, err := c.CreateCoipCidr(ctx, &ec2.CreateCoipCidrInput{
		Cidr: aws.String("10.40.0.0/24"), CoipPoolId: aws.String(poolID),
	})
	require.NoError(t, err)
	assert.Equal(t, "10.40.0.0/24", aws.ToString(add.CoipCidr.Cidr))
	assert.Equal(t, poolID, aws.ToString(add.CoipCidr.CoipPoolId))

	del, err := c.DeleteCoipCidr(ctx, &ec2.DeleteCoipCidrInput{
		Cidr: aws.String("10.40.0.0/24"), CoipPoolId: aws.String(poolID),
	})
	require.NoError(t, err)
	assert.Equal(t, "10.40.0.0/24", aws.ToString(del.CoipCidr.Cidr))
}

// TestEC2_DefaultVpcSDK: the account holds a default VPC and "a default subnet
// in each Availability Zone", so CreateDefaultVpc reports
// DefaultVpcAlreadyExists and CreateDefaultSubnet refuses a second one: "You
// can have only one default subnet per Availability Zone."
func TestEC2_DefaultVpcSDK(t *testing.T) {
	t.Parallel()
	c := ec2Client()

	_, err := c.CreateDefaultVpc(ctx, &ec2.CreateDefaultVpcInput{})
	require.Error(t, err)
	var apiErr smithy.APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, "DefaultVpcAlreadyExists", apiErr.ErrorCode())

	// The default VPC holds a /20 default subnet per zone.
	vpcs, err := c.DescribeVpcs(ctx, &ec2.DescribeVpcsInput{
		Filters: []types.Filter{{Name: aws.String("is-default"), Values: []string{"true"}}},
	})
	require.NoError(t, err)
	require.NotEmpty(t, vpcs.Vpcs)
	defVpcID := aws.ToString(vpcs.Vpcs[0].VpcId)
	zones, err := c.DescribeAvailabilityZones(ctx, &ec2.DescribeAvailabilityZonesInput{ZoneNames: []string{"us-east-1b"}})
	require.NoError(t, err)
	require.Len(t, zones.AvailabilityZones, 1)
	zoneID := aws.ToString(zones.AvailabilityZones[0].ZoneId)
	defaults, err := c.DescribeSubnets(ctx, &ec2.DescribeSubnetsInput{Filters: []types.Filter{
		{Name: aws.String("default-for-az"), Values: []string{"true"}},
		{Name: aws.String("availability-zone"), Values: []string{"us-east-1b"}},
	}})
	require.NoError(t, err)
	require.Len(t, defaults.Subnets, 1)
	assert.Equal(t, defVpcID, aws.ToString(defaults.Subnets[0].VpcId))
	assert.Equal(t, "172.31.16.0/20", aws.ToString(defaults.Subnets[0].CidrBlock))
	assert.True(t, aws.ToBool(defaults.Subnets[0].DefaultForAz))
	assert.Equal(t, zoneID, aws.ToString(defaults.Subnets[0].AvailabilityZoneId))

	errorCode := func(err error) string {
		t.Helper()
		var apiErr smithy.APIError
		require.ErrorAs(t, err, &apiErr)
		return apiErr.ErrorCode()
	}
	_, err = c.CreateDefaultSubnet(ctx, &ec2.CreateDefaultSubnetInput{AvailabilityZone: aws.String("us-east-1b")})
	assert.Equal(t, "DefaultSubnetAlreadyExistsInAvailabilityZone", errorCode(err))
	_, err = c.CreateDefaultSubnet(ctx, &ec2.CreateDefaultSubnetInput{AvailabilityZoneId: aws.String(zoneID)})
	assert.Equal(t, "DefaultSubnetAlreadyExistsInAvailabilityZone", errorCode(err), "the zone id names the same zone")
	// "Either AvailabilityZone or AvailabilityZoneId must be specified, but
	// not both."
	_, err = c.CreateDefaultSubnet(ctx, &ec2.CreateDefaultSubnetInput{AvailabilityZone: aws.String("us-east-1b"), AvailabilityZoneId: aws.String(zoneID)})
	assert.Equal(t, "InvalidParameterCombination", errorCode(err))
	_, err = c.CreateDefaultSubnet(ctx, &ec2.CreateDefaultSubnetInput{})
	assert.Equal(t, "MissingParameter", errorCode(err))
	_, err = c.CreateDefaultSubnet(ctx, &ec2.CreateDefaultSubnetInput{AvailabilityZone: aws.String("us-east-1z")})
	assert.Equal(t, "InvalidParameterValue", errorCode(err))
}

func TestEC2_PrefixListsSDK(t *testing.T) {
	t.Parallel()
	c := ec2Client()

	pls, err := c.DescribePrefixLists(ctx, &ec2.DescribePrefixListsInput{})
	require.NoError(t, err)
	require.NotEmpty(t, pls.PrefixLists, "AWS-managed gateway-endpoint prefix lists are always present")
	foundS3 := false
	for _, pl := range pls.PrefixLists {
		if name := aws.ToString(pl.PrefixListName); name == "com.amazonaws.us-east-1.s3" {
			foundS3 = true
			assert.NotEmpty(t, pl.Cidrs)
		}
	}
	assert.True(t, foundS3, "S3 gateway-endpoint prefix list present")

	mpl, err := c.CreateManagedPrefixList(ctx, &ec2.CreateManagedPrefixListInput{
		PrefixListName: aws.String("sdk-test-pl"),
		AddressFamily:  aws.String("IPv4"),
		MaxEntries:     aws.Int32(5),
		Entries: []types.AddPrefixListEntry{
			{Cidr: aws.String("10.50.0.0/24"), Description: aws.String("one")},
		},
	})
	require.NoError(t, err)
	plID := aws.ToString(mpl.PrefixList.PrefixListId)

	assoc, err := c.GetManagedPrefixListAssociations(ctx, &ec2.GetManagedPrefixListAssociationsInput{
		PrefixListId: aws.String(plID),
	})
	require.NoError(t, err)
	assert.Empty(t, assoc.PrefixListAssociations, "no SG rule references the new list yet")

	restored, err := c.RestoreManagedPrefixListVersion(ctx, &ec2.RestoreManagedPrefixListVersionInput{
		PrefixListId:    aws.String(plID),
		CurrentVersion:  aws.Int64(1),
		PreviousVersion: aws.Int64(1),
	})
	require.NoError(t, err)
	assert.Equal(t, plID, aws.ToString(restored.PrefixList.PrefixListId))
}

func TestEC2_SecurityGroupReferencesSDK(t *testing.T) {
	t.Parallel()
	c := ec2Client()

	vpc, err := c.CreateVpc(ctx, &ec2.CreateVpcInput{CidrBlock: aws.String("10.212.0.0/16")})
	require.NoError(t, err)
	vpcID := aws.ToString(vpc.Vpc.VpcId)

	sg, err := c.CreateSecurityGroup(ctx, &ec2.CreateSecurityGroupInput{
		GroupName: aws.String("sg-refs"), Description: aws.String("refs test"), VpcId: aws.String(vpcID),
	})
	require.NoError(t, err)
	sgID := aws.ToString(sg.GroupId)

	forVpc, err := c.GetSecurityGroupsForVpc(ctx, &ec2.GetSecurityGroupsForVpcInput{VpcId: aws.String(vpcID)})
	require.NoError(t, err)
	found := false
	for _, g := range forVpc.SecurityGroupForVpcs {
		if aws.ToString(g.GroupId) == sgID {
			found = true
		}
	}
	assert.True(t, found, "the created SG is listed for its VPC")

	refs, err := c.DescribeSecurityGroupReferences(ctx, &ec2.DescribeSecurityGroupReferencesInput{
		GroupId: []string{sgID},
	})
	require.NoError(t, err)
	assert.Empty(t, refs.SecurityGroupReferenceSet, "no other SG references this group")

	stale, err := c.DescribeStaleSecurityGroups(ctx, &ec2.DescribeStaleSecurityGroupsInput{VpcId: aws.String(vpcID)})
	require.NoError(t, err)
	assert.Empty(t, stale.StaleSecurityGroupSet, "no stale rules in a fresh VPC")
}

func TestEC2_LaunchTemplateDataSDK(t *testing.T) {
	t.Parallel()
	ltName := uniquename.New("sdk-lt-data")
	c := ec2Client()

	vpc, err := c.CreateVpc(ctx, &ec2.CreateVpcInput{CidrBlock: aws.String("10.213.0.0/16")})
	require.NoError(t, err)
	subnet := createSubnetFor(t, c, vpc.Vpc.VpcId, "10.213.1.0/24")
	run, err := c.RunInstances(ctx, &ec2.RunInstancesInput{
		ImageId: aws.String(ec2AmazonLinuxAMI(t)), InstanceType: types.InstanceTypeT3Small,
		MinCount: aws.Int32(1), MaxCount: aws.Int32(1), SubnetId: subnet,
	})
	require.NoError(t, err)
	terminateEC2InstancesOnCleanup(t, c, run)
	instID := aws.ToString(run.Instances[0].InstanceId)

	data, err := c.GetLaunchTemplateData(ctx, &ec2.GetLaunchTemplateDataInput{InstanceId: aws.String(instID)})
	require.NoError(t, err)
	assert.Equal(t, ec2AmazonLinuxAMI(t), aws.ToString(data.LaunchTemplateData.ImageId))
	assert.Equal(t, types.InstanceTypeT3Small, data.LaunchTemplateData.InstanceType)

	lt, err := c.CreateLaunchTemplate(ctx, &ec2.CreateLaunchTemplateInput{
		LaunchTemplateName: aws.String(ltName),
		LaunchTemplateData: &types.RequestLaunchTemplateData{ImageId: aws.String("ami-11111111")},
	})
	require.NoError(t, err)
	ltID := aws.ToString(lt.LaunchTemplate.LaunchTemplateId)
	_, err = c.CreateLaunchTemplateVersion(ctx, &ec2.CreateLaunchTemplateVersionInput{
		LaunchTemplateId:   aws.String(ltID),
		LaunchTemplateData: &types.RequestLaunchTemplateData{ImageId: aws.String("ami-22222222")},
	})
	require.NoError(t, err)

	del, err := c.DeleteLaunchTemplateVersions(ctx, &ec2.DeleteLaunchTemplateVersionsInput{
		LaunchTemplateId: aws.String(ltID),
		Versions:         []string{"2"},
	})
	require.NoError(t, err)
	require.Len(t, del.SuccessfullyDeletedLaunchTemplateVersions, 1)
	assert.Equal(t, int64(2), aws.ToInt64(del.SuccessfullyDeletedLaunchTemplateVersions[0].VersionNumber))

	// Deleting the default version (1) fails.
	fail, err := c.DeleteLaunchTemplateVersions(ctx, &ec2.DeleteLaunchTemplateVersionsInput{
		LaunchTemplateId: aws.String(ltID),
		Versions:         []string{"1"},
	})
	require.NoError(t, err)
	require.Len(t, fail.UnsuccessfullyDeletedLaunchTemplateVersions, 1)
}

func TestEC2_Ipv6AddressesSDK(t *testing.T) {
	t.Parallel()
	c := ec2Client()

	vpcID, block := dualStackVPC(t, c, "10.214.0.0/16")
	v6 := subnet64(block, 3)
	subnet := aws.String(dualStackSubnet(t, c, vpcID, "10.214.1.0/24", v6))
	eni, err := c.CreateNetworkInterface(ctx, &ec2.CreateNetworkInterfaceInput{SubnetId: subnet})
	require.NoError(t, err)
	eniID := aws.ToString(eni.NetworkInterface.NetworkInterfaceId)

	named := addressIn(v6, 0x60)
	asn, err := c.AssignIpv6Addresses(ctx, &ec2.AssignIpv6AddressesInput{
		NetworkInterfaceId: aws.String(eniID), Ipv6AddressCount: aws.Int32(2), Ipv6Addresses: []string{named},
	})
	require.NoError(t, err)
	require.Len(t, asn.AssignedIpv6Addresses, 3)
	assert.Contains(t, asn.AssignedIpv6Addresses, named)
	assert.Equal(t, eniID, aws.ToString(asn.NetworkInterfaceId))
	for _, a := range asn.AssignedIpv6Addresses {
		assert.True(t, v6.Contains(netip.MustParseAddr(a)), "%s is in %s", a, v6)
	}
	described, err := c.DescribeNetworkInterfaces(ctx, &ec2.DescribeNetworkInterfacesInput{NetworkInterfaceIds: []string{eniID}})
	require.NoError(t, err)
	assert.ElementsMatch(t, asn.AssignedIpv6Addresses, ipv6Of(described.NetworkInterfaces[0]))

	prefixes, err := c.AssignIpv6Addresses(ctx, &ec2.AssignIpv6AddressesInput{NetworkInterfaceId: aws.String(eniID), Ipv6PrefixCount: aws.Int32(1)})
	require.NoError(t, err)
	require.Len(t, prefixes.AssignedIpv6Prefixes, 1)
	assert.True(t, strings.HasSuffix(prefixes.AssignedIpv6Prefixes[0], "/80"), prefixes.AssignedIpv6Prefixes[0])

	un, err := c.UnassignIpv6Addresses(ctx, &ec2.UnassignIpv6AddressesInput{
		NetworkInterfaceId: aws.String(eniID), Ipv6Addresses: asn.AssignedIpv6Addresses, Ipv6Prefixes: prefixes.AssignedIpv6Prefixes,
	})
	require.NoError(t, err)
	assert.Len(t, un.UnassignedIpv6Addresses, 3)
	assert.Equal(t, prefixes.AssignedIpv6Prefixes, un.UnassignedIpv6Prefixes)

	_, err = c.UnassignPrivateIpAddresses(ctx, &ec2.UnassignPrivateIpAddressesInput{
		NetworkInterfaceId: aws.String(eniID), PrivateIpAddresses: []string{"10.214.1.55"},
	})
	require.NoError(t, err)

	pools, err := c.DescribeIpv6Pools(ctx, &ec2.DescribeIpv6PoolsInput{PoolIds: []string{"ipv6pool-ec2-0123456789abcdef0"}})
	require.NoError(t, err)
	assert.Empty(t, pools.Ipv6Pools)
}

func TestEC2_DefaultCreditSpecificationSDK(t *testing.T) {
	c := ec2Client()

	got, err := c.GetDefaultCreditSpecification(ctx, &ec2.GetDefaultCreditSpecificationInput{
		InstanceFamily: types.UnlimitedSupportedInstanceFamilyT3,
	})
	require.NoError(t, err)
	assert.Equal(t, "unlimited", aws.ToString(got.InstanceFamilyCreditSpecification.CpuCredits))

	mod, err := c.ModifyDefaultCreditSpecification(ctx, &ec2.ModifyDefaultCreditSpecificationInput{
		InstanceFamily: types.UnlimitedSupportedInstanceFamilyT3, CpuCredits: aws.String("standard"),
	})
	require.NoError(t, err)
	assert.Equal(t, "standard", aws.ToString(mod.InstanceFamilyCreditSpecification.CpuCredits))
	t.Cleanup(func() {
		_, err := c.ModifyDefaultCreditSpecification(ctx, &ec2.ModifyDefaultCreditSpecificationInput{
			InstanceFamily: types.UnlimitedSupportedInstanceFamilyT3, CpuCredits: aws.String("unlimited"),
		})
		assert.NoError(t, err, "restore the account's T3 default credit specification")
	})

	az, err := c.ModifyAvailabilityZoneGroup(ctx, &ec2.ModifyAvailabilityZoneGroupInput{
		GroupName: aws.String("us-east-1-wl1-bos-wlz-1"), OptInStatus: types.ModifyAvailabilityZoneOptInStatusOptedIn,
	})
	require.NoError(t, err)
	assert.True(t, aws.ToBool(az.Return))

	vpc, err := c.CreateVpc(ctx, &ec2.CreateVpcInput{CidrBlock: aws.String("10.215.0.0/16")})
	require.NoError(t, err)
	vpcID := aws.ToString(vpc.Vpc.VpcId)
	tenancy, err := c.ModifyVpcTenancy(ctx, &ec2.ModifyVpcTenancyInput{
		VpcId: aws.String(vpcID), InstanceTenancy: types.VpcTenancyDefault,
	})
	require.NoError(t, err)
	assert.True(t, aws.ToBool(tenancy.ReturnValue))

	subnet := createSubnetFor(t, c, vpc.Vpc.VpcId, "10.215.1.0/24")
	run, err := c.RunInstances(ctx, &ec2.RunInstancesInput{
		ImageId: aws.String(ec2AmazonLinuxAMI(t)), InstanceType: types.InstanceTypeT3Micro,
		MinCount: aws.Int32(1), MaxCount: aws.Int32(1), SubnetId: subnet,
	})
	require.NoError(t, err)
	terminateEC2InstancesOnCleanup(t, c, run)
	instID := aws.ToString(run.Instances[0].InstanceId)
	dns, err := c.ModifyPrivateDnsNameOptions(ctx, &ec2.ModifyPrivateDnsNameOptionsInput{
		InstanceId: aws.String(instID), EnableResourceNameDnsARecord: aws.Bool(true),
	})
	require.NoError(t, err)
	assert.True(t, aws.ToBool(dns.Return))
	_, err = c.SendDiagnosticInterrupt(ctx, &ec2.SendDiagnosticInterruptInput{InstanceId: aws.String(instID)})
	require.NoError(t, err)

	eni, err := c.CreateNetworkInterface(ctx, &ec2.CreateNetworkInterfaceInput{SubnetId: subnet})
	require.NoError(t, err)
	eniID := aws.ToString(eni.NetworkInterface.NetworkInterfaceId)
	attr, err := c.DescribeNetworkInterfaceAttribute(ctx, &ec2.DescribeNetworkInterfaceAttributeInput{
		NetworkInterfaceId: aws.String(eniID), Attribute: types.NetworkInterfaceAttributeSourceDestCheck,
	})
	require.NoError(t, err)
	require.NotNil(t, attr.SourceDestCheck)
	assert.True(t, aws.ToBool(attr.SourceDestCheck.Value))
	_, err = c.ResetNetworkInterfaceAttribute(ctx, &ec2.ResetNetworkInterfaceAttributeInput{
		NetworkInterfaceId: aws.String(eniID), SourceDestCheck: aws.String("sourceDestCheck"),
	})
	require.NoError(t, err)
	_, err = c.ModifyPublicIpDnsNameOptions(ctx, &ec2.ModifyPublicIpDnsNameOptionsInput{
		NetworkInterfaceId: aws.String(eniID), HostnameType: types.PublicIpDnsOptionPublicDualStackDnsName,
	})
	require.NoError(t, err)

	rt, err := c.CreateRouteTable(ctx, &ec2.CreateRouteTableInput{VpcId: aws.String(vpcID)})
	require.NoError(t, err)
	rtID := aws.ToString(rt.RouteTable.RouteTableId)
	assoc, err := c.AssociateRouteTable(ctx, &ec2.AssociateRouteTableInput{
		RouteTableId: aws.String(rtID), SubnetId: subnet,
	})
	require.NoError(t, err)
	rt2, err := c.CreateRouteTable(ctx, &ec2.CreateRouteTableInput{VpcId: aws.String(vpcID)})
	require.NoError(t, err)
	repl, err := c.ReplaceRouteTableAssociation(ctx, &ec2.ReplaceRouteTableAssociationInput{
		AssociationId: assoc.AssociationId, RouteTableId: rt2.RouteTable.RouteTableId,
	})
	require.NoError(t, err)
	assert.NotEmpty(t, aws.ToString(repl.NewAssociationId))

	ep, err := c.CreateVpcEndpoint(ctx, &ec2.CreateVpcEndpointInput{
		VpcId: aws.String(vpcID), ServiceName: aws.String("com.amazonaws.us-east-1.s3"),
		VpcEndpointType: types.VpcEndpointTypeGateway,
	})
	require.NoError(t, err)
	em, err := c.ModifyVpcEndpoint(ctx, &ec2.ModifyVpcEndpointInput{
		VpcEndpointId:    ep.VpcEndpoint.VpcEndpointId,
		AddRouteTableIds: []string{rtID},
	})
	require.NoError(t, err)
	assert.True(t, aws.ToBool(em.Return))
}

func TestEC2_InterruptibleAndTasksSDK(t *testing.T) {
	t.Parallel()
	c := ec2Client()

	alloc, err := c.CreateInterruptibleCapacityReservationAllocation(ctx, &ec2.CreateInterruptibleCapacityReservationAllocationInput{
		CapacityReservationId: aws.String("cr-0123456789abcdef0"),
		InstanceCount:         aws.Int32(3),
	})
	require.NoError(t, err)
	assert.Equal(t, int32(3), aws.ToInt32(alloc.TargetInstanceCount))

	upd, err := c.UpdateInterruptibleCapacityReservationAllocation(ctx, &ec2.UpdateInterruptibleCapacityReservationAllocationInput{
		CapacityReservationId: aws.String("cr-0123456789abcdef0"),
		TargetInstanceCount:   aws.Int32(5),
	})
	require.NoError(t, err)
	assert.Equal(t, int32(5), aws.ToInt32(upd.TargetInstanceCount))

	tasks, err := c.DescribeExportTasks(ctx, &ec2.DescribeExportTasksInput{})
	require.NoError(t, err)
	assert.Empty(t, tasks.ExportTasks)

	_, err = c.CancelExportTask(ctx, &ec2.CancelExportTaskInput{ExportTaskId: aws.String("export-i-0123456789abcdef0")})
	require.NoError(t, err)

	imp, err := c.CancelImportTask(ctx, &ec2.CancelImportTaskInput{ImportTaskId: aws.String("import-ami-0123456789abcdef0")})
	require.NoError(t, err)
	assert.Equal(t, "import-ami-0123456789abcdef0", aws.ToString(imp.ImportTaskId))

	// An unknown pool has no associated CIDRs.
	cidrs, err := c.GetAssociatedIpv6PoolCidrs(ctx, &ec2.GetAssociatedIpv6PoolCidrsInput{PoolId: aws.String("ipv6pool-ec2-0123456789abcdef0")})
	require.NoError(t, err)
	assert.Empty(t, cidrs.Ipv6CidrAssociations)
}

func ec2RootVolumeID(t *testing.T, c *ec2.Client, instanceID string) string {
	t.Helper()
	desc, err := c.DescribeInstances(ctx, &ec2.DescribeInstancesInput{InstanceIds: []string{instanceID}})
	require.NoError(t, err)
	inst := desc.Reservations[0].Instances[0]
	for _, m := range inst.BlockDeviceMappings {
		if aws.ToString(m.DeviceName) == aws.ToString(inst.RootDeviceName) {
			return aws.ToString(m.Ebs.VolumeId)
		}
	}
	t.Fatalf("instance %s maps no root volume", instanceID)
	return ""
}

// The SDK has no waiter for a root volume replacement task, so poll its state.
func waitForReplaceRootVolumeTask(t *testing.T, c *ec2.Client, taskID string) types.ReplaceRootVolumeTask {
	t.Helper()
	deadline := time.Now().Add(5 * time.Minute)
	for {
		desc, err := c.DescribeReplaceRootVolumeTasks(ctx, &ec2.DescribeReplaceRootVolumeTasksInput{ReplaceRootVolumeTaskIds: []string{taskID}})
		require.NoError(t, err)
		require.Len(t, desc.ReplaceRootVolumeTasks, 1)
		task := desc.ReplaceRootVolumeTasks[0]
		switch task.TaskState {
		case types.ReplaceRootVolumeTaskStateSucceeded, types.ReplaceRootVolumeTaskStateFailed, types.ReplaceRootVolumeTaskStateFailedDetached:
			return task
		}
		require.True(t, time.Now().Before(deadline), "task %s still %s", taskID, task.TaskState)
		time.Sleep(time.Second)
	}
}
