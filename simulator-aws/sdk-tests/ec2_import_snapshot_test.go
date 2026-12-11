package aws_sdk_test

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// createVMImportRole makes the service role required-permissions describes,
// whose trust policy admits vmie.amazonaws.com with the external ID vmimport.
func createVMImportRole(t *testing.T, name, bucket string) {
	t.Helper()
	createVMImportRoleTrusting(t, name, bucket, "vmimport")
}

func createVMImportRoleTrusting(t *testing.T, name, bucket, externalID string) {
	t.Helper()
	iamc := iamClient()
	_, err := iamc.CreateRole(ctx, &iam.CreateRoleInput{
		RoleName: aws.String(name),
		AssumeRolePolicyDocument: aws.String(`{"Version":"2012-10-17","Statement":[{"Effect":"Allow",` +
			`"Principal":{"Service":"vmie.amazonaws.com"},"Action":"sts:AssumeRole",` +
			`"Condition":{"StringEquals":{"sts:Externalid":"` + externalID + `"}}}]}`),
	})
	require.NoError(t, err)
	_, err = iamc.PutRolePolicy(ctx, &iam.PutRolePolicyInput{
		RoleName:   aws.String(name),
		PolicyName: aws.String("read-disk-images"),
		PolicyDocument: aws.String(`{"Version":"2012-10-17","Statement":[{"Effect":"Allow",` +
			`"Action":["s3:GetObject","s3:GetBucketLocation","s3:ListBucket"],` +
			`"Resource":["arn:aws:s3:::` + bucket + `","arn:aws:s3:::` + bucket + `/*"]}]}`),
	})
	require.NoError(t, err)
}

// TestEC2_ImportSnapshotReadsTheDiskImage imports a RAW disk image from Amazon
// S3: the task completes in the background, the SDK's SnapshotImported waiter
// sees it, and the snapshot takes the image's size.
func TestEC2_ImportSnapshotReadsTheDiskImage(t *testing.T) {
	t.Parallel()
	c := ec2Client()
	s3c := s3Client()
	suffix := fmt.Sprint(time.Now().UnixNano())
	bucket := "import-snap-" + suffix
	role := "vmimport-" + suffix
	_, err := s3c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket)})
	require.NoError(t, err)
	createVMImportRole(t, role, bucket)
	disk := bytes.Repeat([]byte("sockerless-disk-"), 3<<20/16)
	_, err = s3c.PutObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String(bucket), Key: aws.String("disk.raw"), Body: bytes.NewReader(disk),
	})
	require.NoError(t, err)

	_, err = c.ImportSnapshot(ctx, &ec2.ImportSnapshotInput{
		DiskContainer: &ec2types.SnapshotDiskContainer{
			Format:     aws.String("RAW"),
			UserBucket: &ec2types.UserBucket{S3Bucket: aws.String(bucket), S3Key: aws.String("disk.raw")},
		},
		RoleName: aws.String("vmimport-missing-" + suffix),
	})
	requireAWSErrorCode(t, err, "InvalidParameter")

	started, err := c.ImportSnapshot(ctx, &ec2.ImportSnapshotInput{
		Description: aws.String("imported-snap"),
		DiskContainer: &ec2types.SnapshotDiskContainer{
			Format:     aws.String("RAW"),
			UserBucket: &ec2types.UserBucket{S3Bucket: aws.String(bucket), S3Key: aws.String("disk.raw")},
		},
		RoleName: aws.String(role),
	})
	require.NoError(t, err)
	taskID := aws.ToString(started.ImportTaskId)
	require.NotEmpty(t, taskID)
	require.NotNil(t, started.SnapshotTaskDetail)

	imported, err := ec2.NewSnapshotImportedWaiter(c, func(o *ec2.SnapshotImportedWaiterOptions) {
		o.MinDelay = waiterMinDelay
		o.MaxDelay = waiterMaxDelay
	}).WaitForOutput(ctx, &ec2.DescribeImportSnapshotTasksInput{ImportTaskIds: []string{taskID}}, time.Minute)
	require.NoError(t, err)
	require.Len(t, imported.ImportSnapshotTasks, 1)
	detail := imported.ImportSnapshotTasks[0].SnapshotTaskDetail
	assert.Equal(t, "completed", aws.ToString(detail.Status))
	assert.Equal(t, float64(len(disk)), aws.ToFloat64(detail.DiskImageSize))
	assert.Equal(t, bucket, aws.ToString(detail.UserBucket.S3Bucket))
	snapshotID := aws.ToString(detail.SnapshotId)
	require.NotEmpty(t, snapshotID)

	snapshots, err := c.DescribeSnapshots(ctx, &ec2.DescribeSnapshotsInput{SnapshotIds: []string{snapshotID}})
	require.NoError(t, err)
	require.Len(t, snapshots.Snapshots, 1)
	assert.Equal(t, int32(1), aws.ToInt32(snapshots.Snapshots[0].VolumeSize), "a 3 MiB disk rounds up to a 1 GiB snapshot")
	assert.Equal(t, ec2types.SnapshotStateCompleted, snapshots.Snapshots[0].State)
	assert.Equal(t, "vol-ffffffff", aws.ToString(snapshots.Snapshots[0].VolumeId))
}

// TestEC2_ImportSnapshotRejectsAnImageNotInItsFormat declares raw bytes a VMDK:
// the task fails disk validation, which the SnapshotImported waiter reports as
// its failure state.
func TestEC2_ImportSnapshotRejectsAnImageNotInItsFormat(t *testing.T) {
	t.Parallel()
	c := ec2Client()
	s3c := s3Client()
	suffix := fmt.Sprint(time.Now().UnixNano())
	bucket := "import-bad-" + suffix
	role := "vmimport-bad-" + suffix
	_, err := s3c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket)})
	require.NoError(t, err)
	createVMImportRole(t, role, bucket)
	_, err = s3c.PutObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String(bucket), Key: aws.String("disk.vmdk"), Body: bytes.NewReader(bytes.Repeat([]byte{7}, 4096)),
	})
	require.NoError(t, err)

	started, err := c.ImportSnapshot(ctx, &ec2.ImportSnapshotInput{
		DiskContainer: &ec2types.SnapshotDiskContainer{
			Format: aws.String("VMDK"),
			Url:    aws.String("s3://" + bucket + "/disk.vmdk"),
		},
		RoleName: aws.String(role),
	})
	require.NoError(t, err)
	taskID := aws.ToString(started.ImportTaskId)
	_, err = ec2.NewSnapshotImportedWaiter(c, func(o *ec2.SnapshotImportedWaiterOptions) {
		o.MinDelay = waiterMinDelay
		o.MaxDelay = waiterMaxDelay
	}).WaitForOutput(ctx, &ec2.DescribeImportSnapshotTasksInput{ImportTaskIds: []string{taskID}}, time.Minute)
	require.ErrorContains(t, err, "waiter state transitioned to Failure")

	tasks, err := c.DescribeImportSnapshotTasks(ctx, &ec2.DescribeImportSnapshotTasksInput{ImportTaskIds: []string{taskID}})
	require.NoError(t, err)
	require.Len(t, tasks.ImportSnapshotTasks, 1)
	assert.Equal(t, "ClientError: Disk validation failed [Unsupported VMDK File Format]",
		aws.ToString(tasks.ImportSnapshotTasks[0].SnapshotTaskDetail.StatusMessage))
}

// TestEC2_ImportSnapshotReadsAsTheServiceRole reads the disk image through
// GetObject as the service role: a role that trusts VM Import/Export under
// another external ID is refused, and a bucket policy that denies the role
// fails the task.
func TestEC2_ImportSnapshotReadsAsTheServiceRole(t *testing.T) {
	t.Parallel()
	c := ec2Client()
	s3c := s3Client()
	suffix := fmt.Sprint(time.Now().UnixNano())
	bucket := "import-denied-" + suffix
	role := "vmimport-denied-" + suffix
	_, err := s3c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket)})
	require.NoError(t, err)
	createVMImportRole(t, role, bucket)
	createVMImportRoleTrusting(t, "vmimport-other-"+suffix, bucket, "another-id")
	_, err = s3c.PutObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String(bucket), Key: aws.String("disk.raw"), Body: bytes.NewReader(bytes.Repeat([]byte{1}, 4096)),
	})
	require.NoError(t, err)
	container := &ec2types.SnapshotDiskContainer{Format: aws.String("RAW"),
		UserBucket: &ec2types.UserBucket{S3Bucket: aws.String(bucket), S3Key: aws.String("disk.raw")}}

	_, err = c.ImportSnapshot(ctx, &ec2.ImportSnapshotInput{DiskContainer: container, RoleName: aws.String("vmimport-other-" + suffix)})
	requireAWSErrorCode(t, err, "InvalidParameter")

	_, err = s3c.PutBucketPolicy(ctx, &s3.PutBucketPolicyInput{Bucket: aws.String(bucket), Policy: aws.String(
		`{"Version":"2012-10-17","Statement":[{"Effect":"Deny","Principal":{"AWS":"arn:aws:iam::123456789012:role/` + role + `"},` +
			`"Action":"s3:GetObject","Resource":"arn:aws:s3:::` + bucket + `/*"}]}`)})
	require.NoError(t, err)
	started, err := c.ImportSnapshot(ctx, &ec2.ImportSnapshotInput{DiskContainer: container, RoleName: aws.String(role)})
	require.NoError(t, err)
	taskID := aws.ToString(started.ImportTaskId)
	_, err = ec2.NewSnapshotImportedWaiter(c, func(o *ec2.SnapshotImportedWaiterOptions) {
		o.MinDelay = waiterMinDelay
		o.MaxDelay = waiterMaxDelay
	}).WaitForOutput(ctx, &ec2.DescribeImportSnapshotTasksInput{ImportTaskIds: []string{taskID}}, time.Minute)
	require.ErrorContains(t, err, "waiter state transitioned to Failure")
	tasks, err := c.DescribeImportSnapshotTasks(ctx, &ec2.DescribeImportSnapshotTasksInput{ImportTaskIds: []string{taskID}})
	require.NoError(t, err)
	require.Len(t, tasks.ImportSnapshotTasks, 1)
	message := aws.ToString(tasks.ImportSnapshotTasks[0].SnapshotTaskDetail.StatusMessage)
	assert.True(t, strings.HasPrefix(message, "ClientError: Unable to read the disk image s3://"+bucket+"/disk.raw: AccessDenied: "), message)
	assert.Contains(t, message, "assumed-role/"+role+"/")
	assert.Contains(t, message, "explicit deny in a resource-based policy")
}
