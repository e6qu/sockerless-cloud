package aws_sdk_test

import (
	"fmt"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/e6qu/sockerless-cloud/testutil/heldports"
	"github.com/e6qu/sockerless-cloud/testutil/simready"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/ecs"
	ecstypes "github.com/aws/aws-sdk-go-v2/service/ecs/types"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// startProcessModeSim starts another simulator-aws from TestMain's binary with
// SIM_RUNTIME=process, which never creates a Docker client, and returns its base
// URL.
func startProcessModeSim(t *testing.T) string {
	t.Helper()
	port, dnsPort, err := holdSimulatorPorts()
	require.NoError(t, err)
	t.Cleanup(func() { heldports.Release(port, dnsPort) })
	cmd := exec.Command(binaryPath)
	cmd.Env = append(
		os.Environ(),
		fmt.Sprintf("SIM_LISTEN_ADDR=:%d", port),
		fmt.Sprintf("SIM_DNS_PORT=%d", dnsPort),
		"SIM_RUNTIME=process",
		"SIM_LOG_LEVEL=warn",
	)
	cmd.Stdout = os.Stdout
	require.NoError(t, heldports.Hand(cmd, port, dnsPort))
	require.NoError(t, simready.Start(cmd, os.Stderr), "start the process-mode simulator")
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-exited
	})
	return fmt.Sprintf("http://127.0.0.1:%d", port)
}

// TestECS_ManagedEBSRunTaskProcessMode runs a managed-EBS task under
// SIM_RUNTIME=process, where a host path backs the volume as it backs
// ec2:CreateVolume, and the simulator keeps serving.
func TestECS_ManagedEBSRunTaskProcessMode(t *testing.T) {
	t.Parallel()
	url := startProcessModeSim(t)
	ecsc := ecs.NewFromConfig(sdkConfig(), func(o *ecs.Options) { o.BaseEndpoint = aws.String(url) })
	ec2c := ec2.NewFromConfig(sdkConfig(), func(o *ec2.Options) { o.BaseEndpoint = aws.String(url) })
	iamc := iam.NewFromConfig(sdkConfig(), func(o *iam.Options) { o.BaseEndpoint = aws.String(url) })
	role, err := iamc.CreateRole(ctx, &iam.CreateRoleInput{
		RoleName: aws.String("managed-ebs-process"),
		AssumeRolePolicyDocument: aws.String(`{"Version":"2012-10-17","Statement":[{"Effect":"Allow",` +
			`"Principal":{"Service":"ecs.amazonaws.com"},"Action":"sts:AssumeRole"}]}`),
	})
	require.NoError(t, err)
	const policyARN = "arn:aws:iam::aws:policy/service-role/AmazonECSInfrastructureRolePolicyForVolumes"
	policy, err := iamc.GetPolicy(ctx, &iam.GetPolicyInput{PolicyArn: aws.String(policyARN)})
	require.NoError(t, err)
	require.Equal(t, "v5", aws.ToString(policy.Policy.DefaultVersionId))
	_, err = iamc.AttachRolePolicy(ctx, &iam.AttachRolePolicyInput{
		RoleName: aws.String("managed-ebs-process"), PolicyArn: aws.String(policyARN),
	})
	require.NoError(t, err)

	vpcOut, err := ec2c.CreateVpc(ctx, &ec2.CreateVpcInput{CidrBlock: aws.String("10.245.0.0/16")})
	require.NoError(t, err)
	vpcID := aws.ToString(vpcOut.Vpc.VpcId)
	subnetOut, err := ec2c.CreateSubnet(ctx, &ec2.CreateSubnetInput{
		VpcId:     aws.String(vpcID),
		CidrBlock: aws.String("10.245.1.0/24"),
	})
	require.NoError(t, err)
	subnetID := aws.ToString(subnetOut.Subnet.SubnetId)

	clusterName := "managed-ebs-process"
	_, err = ecsc.CreateCluster(ctx, &ecs.CreateClusterInput{ClusterName: aws.String(clusterName)})
	require.NoError(t, err)

	tdOut, err := ecsc.RegisterTaskDefinition(ctx, &ecs.RegisterTaskDefinitionInput{
		Family:                  aws.String("managed-ebs-process"),
		NetworkMode:             ecstypes.NetworkModeAwsvpc,
		RequiresCompatibilities: []ecstypes.Compatibility{ecstypes.CompatibilityFargate},
		Cpu:                     aws.String("256"),
		Memory:                  aws.String("512"),
		Volumes: []ecstypes.Volume{{
			Name:               aws.String("workspace"),
			ConfiguredAtLaunch: aws.Bool(true),
		}},
		ContainerDefinitions: []ecstypes.ContainerDefinition{{
			StopTimeout: aws.Int32(2),
			Name:        aws.String("app"),
			Image:       aws.String("mirror.gcr.io/library/alpine:3.20"),
			MountPoints: []ecstypes.MountPoint{{
				SourceVolume:  aws.String("workspace"),
				ContainerPath: aws.String("/workspace"),
			}},
		}},
	})
	require.NoError(t, err)

	runOut, err := ecsc.RunTask(ctx, &ecs.RunTaskInput{
		Cluster:        aws.String(clusterName),
		TaskDefinition: tdOut.TaskDefinition.TaskDefinitionArn,
		LaunchType:     ecstypes.LaunchTypeFargate,
		NetworkConfiguration: &ecstypes.NetworkConfiguration{
			AwsvpcConfiguration: &ecstypes.AwsVpcConfiguration{Subnets: []string{subnetID}},
		},
		VolumeConfigurations: []ecstypes.TaskVolumeConfiguration{{
			Name: aws.String("workspace"),
			ManagedEBSVolume: &ecstypes.TaskManagedEBSVolumeConfiguration{
				RoleArn:    role.Role.Arn,
				SizeInGiB:  aws.Int32(1),
				VolumeType: aws.String("gp3"),
				// deleteOnTermination=true runs the volume cleanup without a Docker client.
				TerminationPolicy: &ecstypes.TaskManagedEBSVolumeTerminationPolicy{
					DeleteOnTermination: aws.Bool(true),
				},
			},
		}},
	})
	require.NoError(t, err)
	require.Len(t, runOut.Tasks, 1)
	taskArn := aws.ToString(runOut.Tasks[0].TaskArn)
	require.NotEmpty(t, taskArn)

	// Wait for the task to stop and its volume to be deleted, which a crashed
	// simulator never reports.
	stopped, err := ecs.NewTasksStoppedWaiter(ecsc, func(o *ecs.TasksStoppedWaiterOptions) {
		o.MinDelay = waiterMinDelay
		o.MaxDelay = waiterMaxDelay
	}).WaitForOutput(ctx, &ecs.DescribeTasksInput{Cluster: aws.String(clusterName), Tasks: []string{taskArn}}, time.Minute)
	require.NoError(t, err, "simulator must keep serving through the managed-EBS task transition (issue #569)")
	var volumeID string
	for _, attachment := range stopped.Tasks[0].Attachments {
		if aws.ToString(attachment.Type) != "AmazonElasticBlockStorage" {
			continue
		}
		for _, detail := range attachment.Details {
			if aws.ToString(detail.Name) == "volumeId" {
				volumeID = aws.ToString(detail.Value)
			}
		}
	}
	require.NotEmpty(t, volumeID, "the stopped task must name its managed Amazon EBS volume")
	require.NoError(t, ec2.NewVolumeDeletedWaiter(ec2c, func(o *ec2.VolumeDeletedWaiterOptions) {
		o.MinDelay = waiterMinDelay
		o.MaxDelay = waiterMaxDelay
	}).Wait(ctx, &ec2.DescribeVolumesInput{VolumeIds: []string{volumeID}}, time.Minute),
		"deleteOnTermination must delete the task's managed Amazon EBS volume")

	// An unrelated control-plane call proves the simulator is alive.
	_, err = ecsc.ListClusters(ctx, &ecs.ListClustersInput{})
	require.NoError(t, err, "simulator must still be alive after a process-mode managed-EBS RunTask")
	assert.Contains(t, taskArn, "task/")
}
