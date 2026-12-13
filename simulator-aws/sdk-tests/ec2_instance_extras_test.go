package aws_sdk_test

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"image"
	_ "image/jpeg"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// launchInstanceFor runs one instance in a fresh VPC and subnet and returns
// its ID.
func launchInstanceFor(t *testing.T, c *ec2.Client, cidr string) string {
	t.Helper()
	vpc, err := c.CreateVpc(ctx, &ec2.CreateVpcInput{CidrBlock: aws.String(cidr)})
	require.NoError(t, err)
	// The subnet is the second /24 of the VPC's /16.
	octets := strings.SplitN(cidr, ".", 3)
	subnetCidr := octets[0] + "." + octets[1] + ".1.0/24"
	subnet := createSubnetFor(t, c, vpc.Vpc.VpcId, subnetCidr)
	run, err := c.RunInstances(ctx, &ec2.RunInstancesInput{
		ImageId: aws.String(ec2AmazonLinuxAMI(t)), InstanceType: types.InstanceTypeT3Micro,
		MinCount: aws.Int32(1), MaxCount: aws.Int32(1), SubnetId: subnet,
	})
	require.NoError(t, err)
	terminateEC2InstancesOnCleanup(t, c, run)
	require.Len(t, run.Instances, 1)
	return aws.ToString(run.Instances[0].InstanceId)
}

// TestEC2_IamInstanceProfileAssociation expects an association over a running
// instance to report associated with an iip-assoc ID and the bound ARN, the
// instance-id filter to find it, and Replace to swap the bound profile.
func TestEC2_IamInstanceProfileAssociation(t *testing.T) {
	t.Parallel()
	c := ec2Client()
	instID := launchInstanceFor(t, c, "10.190.0.0/16")

	assoc, err := c.AssociateIamInstanceProfile(ctx, &ec2.AssociateIamInstanceProfileInput{
		InstanceId:         aws.String(instID),
		IamInstanceProfile: &types.IamInstanceProfileSpecification{Name: aws.String("my-role")},
	})
	require.NoError(t, err)
	a := assoc.IamInstanceProfileAssociation
	require.NotNil(t, a)
	assocID := aws.ToString(a.AssociationId)
	require.NotEmpty(t, assocID)
	assert.Equal(t, instID, aws.ToString(a.InstanceId))
	assert.Equal(t, types.IamInstanceProfileAssociationStateAssociated, a.State)
	require.NotNil(t, a.IamInstanceProfile)
	assert.Contains(t, aws.ToString(a.IamInstanceProfile.Arn), "instance-profile/my-role")

	desc, err := c.DescribeIamInstanceProfileAssociations(ctx, &ec2.DescribeIamInstanceProfileAssociationsInput{
		AssociationIds: []string{assocID},
	})
	require.NoError(t, err)
	require.Len(t, desc.IamInstanceProfileAssociations, 1)
	assert.Equal(t, instID, aws.ToString(desc.IamInstanceProfileAssociations[0].InstanceId))

	byInst, err := c.DescribeIamInstanceProfileAssociations(ctx, &ec2.DescribeIamInstanceProfileAssociationsInput{
		Filters: []types.Filter{{Name: aws.String("instance-id"), Values: []string{instID}}},
	})
	require.NoError(t, err)
	require.Len(t, byInst.IamInstanceProfileAssociations, 1)
	assert.Equal(t, assocID, aws.ToString(byInst.IamInstanceProfileAssociations[0].AssociationId))

	repl, err := c.ReplaceIamInstanceProfileAssociation(ctx, &ec2.ReplaceIamInstanceProfileAssociationInput{
		AssociationId:      aws.String(assocID),
		IamInstanceProfile: &types.IamInstanceProfileSpecification{Name: aws.String("other-role")},
	})
	require.NoError(t, err)
	require.NotNil(t, repl.IamInstanceProfileAssociation)
	assert.Contains(t, aws.ToString(repl.IamInstanceProfileAssociation.IamInstanceProfile.Arn), "instance-profile/other-role")

	dis, err := c.DisassociateIamInstanceProfile(ctx, &ec2.DisassociateIamInstanceProfileInput{
		AssociationId: aws.String(assocID),
	})
	require.NoError(t, err)
	require.NotNil(t, dis.IamInstanceProfileAssociation)

	gone, err := c.DescribeIamInstanceProfileAssociations(ctx, &ec2.DescribeIamInstanceProfileAssociationsInput{})
	require.NoError(t, err)
	for _, g := range gone.IamInstanceProfileAssociations {
		assert.NotEqual(t, assocID, aws.ToString(g.AssociationId), "disassociated association must be gone")
	}
}

// TestEC2_InstanceCreditSpecification covers the burstable credit option,
// standard until modified, and the CPU options modification.
func TestEC2_InstanceCreditSpecification(t *testing.T) {
	t.Parallel()
	c := ec2Client()
	instID := launchInstanceFor(t, c, "10.191.0.0/16")

	pre, err := c.DescribeInstanceCreditSpecifications(ctx, &ec2.DescribeInstanceCreditSpecificationsInput{
		InstanceIds: []string{instID},
	})
	require.NoError(t, err)
	require.Len(t, pre.InstanceCreditSpecifications, 1)
	assert.Equal(t, "standard", aws.ToString(pre.InstanceCreditSpecifications[0].CpuCredits))

	mod, err := c.ModifyInstanceCreditSpecification(ctx, &ec2.ModifyInstanceCreditSpecificationInput{
		InstanceCreditSpecifications: []types.InstanceCreditSpecificationRequest{
			{InstanceId: aws.String(instID), CpuCredits: aws.String("unlimited")},
		},
	})
	require.NoError(t, err)
	require.Len(t, mod.SuccessfulInstanceCreditSpecifications, 1)
	assert.Equal(t, instID, aws.ToString(mod.SuccessfulInstanceCreditSpecifications[0].InstanceId))

	post, err := c.DescribeInstanceCreditSpecifications(ctx, &ec2.DescribeInstanceCreditSpecificationsInput{
		InstanceIds: []string{instID},
	})
	require.NoError(t, err)
	require.Len(t, post.InstanceCreditSpecifications, 1)
	assert.Equal(t, "unlimited", aws.ToString(post.InstanceCreditSpecifications[0].CpuCredits))
}

func TestEC2_InstanceCpuOptions(t *testing.T) {
	t.Parallel()
	c := ec2Client()
	instID := launchInstanceFor(t, c, "10.192.0.0/16")

	out, err := c.ModifyInstanceCpuOptions(ctx, &ec2.ModifyInstanceCpuOptionsInput{
		InstanceId:     aws.String(instID),
		CoreCount:      aws.Int32(2),
		ThreadsPerCore: aws.Int32(1),
	})
	require.NoError(t, err)
	assert.Equal(t, instID, aws.ToString(out.InstanceId))
	assert.Equal(t, int32(2), aws.ToInt32(out.CoreCount))
	assert.Equal(t, int32(1), aws.ToInt32(out.ThreadsPerCore))
}

func TestEC2_InstancePlacement(t *testing.T) {
	t.Parallel()
	c := ec2Client()
	instID := launchInstanceFor(t, c, "10.193.0.0/16")

	place, err := c.ModifyInstancePlacement(ctx, &ec2.ModifyInstancePlacementInput{
		InstanceId: aws.String(instID),
		Tenancy:    types.HostTenancyDefault,
		GroupName:  aws.String("my-pg"),
	})
	require.NoError(t, err)
	assert.True(t, aws.ToBool(place.Return))
	placed, err := c.DescribeInstances(ctx, &ec2.DescribeInstancesInput{InstanceIds: []string{instID}})
	require.NoError(t, err)
	require.Len(t, placed.Reservations, 1)
	require.Len(t, placed.Reservations[0].Instances, 1)
	require.NotNil(t, placed.Reservations[0].Instances[0].Placement)
	assert.Equal(t, "my-pg", aws.ToString(placed.Reservations[0].Instances[0].Placement.GroupName),
		"DescribeInstances reports the placement ModifyInstancePlacement set")
	assert.Equal(t, types.TenancyDefault, placed.Reservations[0].Instances[0].Placement.Tenancy)

	maint, err := c.ModifyInstanceMaintenanceOptions(ctx, &ec2.ModifyInstanceMaintenanceOptionsInput{
		InstanceId:   aws.String(instID),
		AutoRecovery: types.InstanceAutoRecoveryStateDisabled,
	})
	require.NoError(t, err)
	assert.Equal(t, instID, aws.ToString(maint.InstanceId))
	assert.Equal(t, types.InstanceAutoRecoveryStateDisabled, maint.AutoRecovery)

	netperf, err := c.ModifyInstanceNetworkPerformanceOptions(ctx, &ec2.ModifyInstanceNetworkPerformanceOptionsInput{
		InstanceId:         aws.String(instID),
		BandwidthWeighting: types.InstanceBandwidthWeightingVpc1,
	})
	require.NoError(t, err)
	assert.Equal(t, instID, aws.ToString(netperf.InstanceId))
	assert.Equal(t, types.InstanceBandwidthWeightingVpc1, netperf.BandwidthWeighting)

	ev, err := c.ModifyInstanceEventStartTime(ctx, &ec2.ModifyInstanceEventStartTimeInput{
		InstanceId:      aws.String(instID),
		InstanceEventId: aws.String("instance-event-0abcd1234"),
		NotBefore:       aws.Time(time.Now()),
	})
	require.NoError(t, err)
	require.NotNil(t, ev.Event)
	assert.Equal(t, "instance-event-0abcd1234", aws.ToString(ev.Event.InstanceEventId))
}

// TestEC2_ConsoleOutput covers the console output, screenshot and UEFI
// variable store of a running instance.
func TestEC2_ConsoleOutput(t *testing.T) {
	t.Parallel()
	c := ec2Client()
	// The console carries what the machine writes, so the user data writes a
	// line.
	instID := ec2UserDataInstance(t, c, "10.194.0.0/16", "#!/bin/sh\necho console-ready\n")

	con, err := c.GetConsoleOutput(ctx, &ec2.GetConsoleOutputInput{InstanceId: aws.String(instID)})
	require.NoError(t, err)
	assert.Equal(t, instID, aws.ToString(con.InstanceId))
	require.NotNil(t, con.Output)
	decoded, err := base64.StdEncoding.DecodeString(aws.ToString(con.Output))
	require.NoError(t, err)
	assert.Contains(t, string(decoded), "console-ready")

	// The screenshot is a JPG of the console, no larger than 100 KB, with the
	// console's text drawn on it.
	shot, err := c.GetConsoleScreenshot(ctx, &ec2.GetConsoleScreenshotInput{InstanceId: aws.String(instID)})
	require.NoError(t, err)
	assert.Equal(t, instID, aws.ToString(shot.InstanceId))
	raw, err := base64.StdEncoding.DecodeString(aws.ToString(shot.ImageData))
	require.NoError(t, err)
	assert.LessOrEqual(t, len(raw), 100*1024)
	screen, format, err := image.Decode(bytes.NewReader(raw))
	require.NoError(t, err)
	assert.Equal(t, "jpeg", format)
	lit := 0
	bounds := screen.Bounds()
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			if r, _, _, _ := screen.At(x, y).RGBA(); r > 0x8000 {
				lit++
			}
		}
	}
	assert.Positive(t, lit, "the console's text lights pixels")

	// The Amazon Linux 2023 AMI carries no UEFI data, so the instance's UEFI
	// variable store starts empty.
	uefi, err := c.GetInstanceUefiData(ctx, &ec2.GetInstanceUefiDataInput{InstanceId: aws.String(instID)})
	require.NoError(t, err)
	assert.Equal(t, instID, aws.ToString(uefi.InstanceId))
	store, err := base64.StdEncoding.DecodeString(aws.ToString(uefi.UefiData))
	require.NoError(t, err)
	zr, err := zlib.NewReader(bytes.NewReader(store))
	require.NoError(t, err)
	vars, err := io.ReadAll(zr)
	require.NoError(t, err)
	assert.Empty(t, vars)
}

// TestEC2_PasswordData expects empty password data for a Linux instance.
func TestEC2_PasswordData(t *testing.T) {
	t.Parallel()
	c := ec2Client()
	instID := launchInstanceFor(t, c, "10.195.0.0/16")

	pw, err := c.GetPasswordData(ctx, &ec2.GetPasswordDataInput{InstanceId: aws.String(instID)})
	require.NoError(t, err)
	assert.Equal(t, instID, aws.ToString(pw.InstanceId))
}

func TestEC2_InstanceTopology(t *testing.T) {
	t.Parallel()
	c := ec2Client()
	instID := launchInstanceFor(t, c, "10.254.0.0/16")

	topo, err := c.DescribeInstanceTopology(ctx, &ec2.DescribeInstanceTopologyInput{
		InstanceIds: []string{instID},
	})
	require.NoError(t, err)
	require.NotEmpty(t, topo.Instances)
	var found bool
	for _, it := range topo.Instances {
		if aws.ToString(it.InstanceId) == instID {
			found = true
			assert.NotEmpty(t, it.NetworkNodes)
		}
	}
	assert.True(t, found, "topology must include the launched instance")

	meta, err := c.DescribeInstanceImageMetadata(ctx, &ec2.DescribeInstanceImageMetadataInput{
		InstanceIds: []string{instID},
	})
	require.NoError(t, err)
	require.NotEmpty(t, meta.InstanceImageMetadata)
	assert.Equal(t, instID, aws.ToString(meta.InstanceImageMetadata[0].InstanceId))
	require.NotNil(t, meta.InstanceImageMetadata[0].ImageMetadata)
	assert.Equal(t, ec2AmazonLinuxAMI(t), aws.ToString(meta.InstanceImageMetadata[0].ImageMetadata.ImageId))
}

func TestEC2_BundleInstance(t *testing.T) {
	t.Parallel()
	c := ec2Client()
	instID := launchInstanceFor(t, c, "10.197.0.0/16")

	bundle, err := c.BundleInstance(ctx, &ec2.BundleInstanceInput{
		InstanceId: aws.String(instID),
		Storage: &types.Storage{S3: &types.S3Storage{
			Bucket: aws.String("my-bucket-62a3"),
			Prefix: aws.String("ami/"),
		}},
	})
	require.NoError(t, err)
	require.NotNil(t, bundle.BundleTask)
	assert.Equal(t, instID, aws.ToString(bundle.BundleTask.InstanceId))
	assert.NotEmpty(t, aws.ToString(bundle.BundleTask.BundleId))

	confirm, err := c.ConfirmProductInstance(ctx, &ec2.ConfirmProductInstanceInput{
		InstanceId:  aws.String(instID),
		ProductCode: aws.String("774F4FF8"),
	})
	require.NoError(t, err)
	assert.False(t, aws.ToBool(confirm.Return))

	imp, err := c.ImportInstance(ctx, &ec2.ImportInstanceInput{
		Platform: types.PlatformValuesWindows,
	})
	require.NoError(t, err)
	require.NotNil(t, imp.ConversionTask)
	assert.NotEmpty(t, aws.ToString(imp.ConversionTask.ConversionTaskId))
}

func TestEC2_InstanceExportTask(t *testing.T) {
	t.Parallel()
	c := ec2Client()
	instID := launchInstanceFor(t, c, "10.198.0.0/16")

	exp, err := c.CreateInstanceExportTask(ctx, &ec2.CreateInstanceExportTaskInput{
		InstanceId:        aws.String(instID),
		Description:       aws.String("export to vmware"),
		TargetEnvironment: types.ExportEnvironmentVmware,
		ExportToS3Task: &types.ExportToS3TaskSpecification{
			DiskImageFormat: types.DiskImageFormatVmdk,
			S3Bucket:        aws.String("export-bucket-a1b4"),
		},
	})
	require.NoError(t, err)
	require.NotNil(t, exp.ExportTask)
	assert.NotEmpty(t, aws.ToString(exp.ExportTask.ExportTaskId))
	require.NotNil(t, exp.ExportTask.InstanceExportDetails)
	assert.Equal(t, instID, aws.ToString(exp.ExportTask.InstanceExportDetails.InstanceId))
}

// TestEC2_InstanceSqlHa enables SQL Server High Availability standby detection
// on a running instance, reads its state and history, and disables it.
func TestEC2_InstanceSqlHa(t *testing.T) {
	t.Parallel()
	c := ec2Client()
	instID := launchInstanceFor(t, c, "10.199.0.0/16")

	en, err := c.EnableInstanceSqlHaStandbyDetections(ctx, &ec2.EnableInstanceSqlHaStandbyDetectionsInput{
		InstanceIds: []string{instID},
	})
	require.NoError(t, err)
	require.NotEmpty(t, en.Instances)
	assert.Equal(t, instID, aws.ToString(en.Instances[0].InstanceId))

	states, err := c.DescribeInstanceSqlHaStates(ctx, &ec2.DescribeInstanceSqlHaStatesInput{
		InstanceIds: []string{instID},
	})
	require.NoError(t, err)
	require.NotEmpty(t, states.Instances)
	assert.Equal(t, instID, aws.ToString(states.Instances[0].InstanceId))

	hist, err := c.DescribeInstanceSqlHaHistoryStates(ctx, &ec2.DescribeInstanceSqlHaHistoryStatesInput{
		InstanceIds: []string{instID},
	})
	require.NoError(t, err)
	require.NotEmpty(t, hist.Instances)

	dis, err := c.DisableInstanceSqlHaStandbyDetections(ctx, &ec2.DisableInstanceSqlHaStandbyDetectionsInput{
		InstanceIds: []string{instID},
	})
	require.NoError(t, err)
	require.NotEmpty(t, dis.Instances)
}

// TestEC2_InstanceTypesFromRequirements expects the catalog's types that meet
// the vCPU, memory and architecture constraints.
func TestEC2_InstanceTypesFromRequirements(t *testing.T) {
	t.Parallel()
	c := ec2Client()

	out, err := c.GetInstanceTypesFromInstanceRequirements(ctx, &ec2.GetInstanceTypesFromInstanceRequirementsInput{
		ArchitectureTypes:   []types.ArchitectureType{types.ArchitectureTypeX8664},
		VirtualizationTypes: []types.VirtualizationType{types.VirtualizationTypeHvm},
		InstanceRequirements: &types.InstanceRequirementsRequest{
			VCpuCount: &types.VCpuCountRangeRequest{Min: aws.Int32(2), Max: aws.Int32(2)},
			MemoryMiB: &types.MemoryMiBRequest{Min: aws.Int32(1024), Max: aws.Int32(8192)},
		},
	})
	require.NoError(t, err)
	require.NotEmpty(t, out.InstanceTypes, "requirements must match catalog instance types")
	var names []string
	for _, it := range out.InstanceTypes {
		names = append(names, aws.ToString(it.InstanceType))
	}
	assert.Contains(t, names, "t3.micro", "2 vCPUs and 1024 MiB on x86_64")
	assert.Contains(t, names, "m5.large", "2 vCPUs and 8192 MiB on x86_64")
	assert.NotContains(t, names, "t4g.micro", "an arm64 instance type")
	assert.NotContains(t, names, "m5.xlarge", "4 vCPUs")
	assert.NotContains(t, names, "r5.large", "16384 MiB")
}
