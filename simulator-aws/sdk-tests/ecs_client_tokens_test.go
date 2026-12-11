package aws_sdk_test

import (
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ecs"
	ecstypes "github.com/aws/aws-sdk-go-v2/service/ecs/types"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestECS_RunTaskClientTokenLaunchesOnce(t *testing.T) {
	t.Parallel()
	client := ecsClient()
	cluster := uniquename.New("token-cluster")
	_, err := client.CreateCluster(ctx, &ecs.CreateClusterInput{ClusterName: aws.String(cluster)})
	require.NoError(t, err)
	subnetID := createECSTestSubnet(t, "run-task-token")
	definition, err := client.RegisterTaskDefinition(ctx, &ecs.RegisterTaskDefinitionInput{
		Family:                  aws.String(uniquename.New("token-task")),
		RequiresCompatibilities: []ecstypes.Compatibility{ecstypes.CompatibilityFargate},
		NetworkMode:             ecstypes.NetworkModeAwsvpc,
		Cpu:                     aws.String("256"),
		Memory:                  aws.String("512"),
		ContainerDefinitions: []ecstypes.ContainerDefinition{{
			Name:        aws.String("app"),
			Image:       aws.String("mirror.gcr.io/library/alpine:latest"),
			Command:     []string{"sleep", "30"},
			StopTimeout: aws.Int32(2),
		}},
	})
	require.NoError(t, err)
	run := &ecs.RunTaskInput{
		Cluster:        aws.String(cluster),
		TaskDefinition: definition.TaskDefinition.TaskDefinitionArn,
		LaunchType:     ecstypes.LaunchTypeFargate,
		NetworkConfiguration: &ecstypes.NetworkConfiguration{
			AwsvpcConfiguration: &ecstypes.AwsVpcConfiguration{Subnets: []string{subnetID}},
		},
		ClientToken: aws.String(uniquename.New("run-token")),
	}
	first, err := client.RunTask(ctx, run)
	require.NoError(t, err)
	require.Len(t, first.Tasks, 1)
	taskArn := aws.ToString(first.Tasks[0].TaskArn)
	cleanupECSTask(t, client, cluster, taskArn)

	retry, err := client.RunTask(ctx, run)
	require.NoError(t, err)
	require.Len(t, retry.Tasks, 1, "a retry under the same client token launches no second task")
	assert.Equal(t, taskArn, aws.ToString(retry.Tasks[0].TaskArn))
	listed, err := client.ListTasks(ctx, &ecs.ListTasksInput{Cluster: aws.String(cluster)})
	require.NoError(t, err)
	assert.Equal(t, []string{taskArn}, listed.TaskArns)

	changed := *run
	changed.StartedBy = aws.String("someone-else")
	_, err = client.RunTask(ctx, &changed)
	var conflict *ecstypes.ConflictException
	require.True(t, errors.As(err, &conflict), "reusing a client token with other parameters was accepted: %v", err)
	assert.Equal(t, []string{taskArn}, conflict.ResourceIds)

	_, err = client.StopTask(ctx, &ecs.StopTaskInput{Cluster: aws.String(cluster), Task: aws.String(taskArn)})
	require.NoError(t, err)
	waitTaskStopped(t, client, cluster, taskArn)
	stopped, err := client.RunTask(ctx, run)
	require.NoError(t, err)
	require.Len(t, stopped.Tasks, 1)
	assert.Equal(t, "STOPPED", aws.ToString(stopped.Tasks[0].LastStatus))
	assert.Nil(t, stopped.Tasks[0].TaskDefinitionArn, "a stopped task answers only its ARN and statuses")
}

func TestECS_CreateServiceClientTokenCreatesOnce(t *testing.T) {
	t.Parallel()
	client := ecsClient()
	cluster := uniquename.New("token-svc-cluster")
	_, err := client.CreateCluster(ctx, &ecs.CreateClusterInput{ClusterName: aws.String(cluster)})
	require.NoError(t, err)
	definition, err := client.RegisterTaskDefinition(ctx, &ecs.RegisterTaskDefinitionInput{
		Family: aws.String(uniquename.New("token-svc-task")),
		ContainerDefinitions: []ecstypes.ContainerDefinition{{
			Name: aws.String("app"), Image: aws.String("mirror.gcr.io/library/alpine:latest"), Memory: aws.Int32(64),
		}},
	})
	require.NoError(t, err)
	create := &ecs.CreateServiceInput{
		Cluster:        aws.String(cluster),
		ServiceName:    aws.String("web"),
		TaskDefinition: definition.TaskDefinition.TaskDefinitionArn,
		DesiredCount:   aws.Int32(0),
		ClientToken:    aws.String(uniquename.New("svc-token")),
	}
	first, err := client.CreateService(ctx, create)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = client.DeleteService(ctx, &ecs.DeleteServiceInput{Cluster: aws.String(cluster), Service: aws.String("web"), Force: aws.Bool(true)})
	})
	retry, err := client.CreateService(ctx, create)
	require.NoError(t, err, "a retry under the same client token must not fail as a duplicate")
	assert.Equal(t, aws.ToString(first.Service.ServiceArn), aws.ToString(retry.Service.ServiceArn))

	changed := *create
	changed.DesiredCount = aws.Int32(1)
	_, err = client.CreateService(ctx, &changed)
	var invalid *ecstypes.InvalidParameterException
	require.True(t, errors.As(err, &invalid), "reusing a client token with other parameters was accepted: %v", err)
}

func TestECS_CreateGatewayIgnoresARetriedClientToken(t *testing.T) {
	t.Parallel()
	client := ecsClient()
	name := uniquename.New("token-gw")
	roleArn := createECSGatewayInfrastructureRole(t, name+"-infrastructure")
	_, subnets := createECSTestVPCSubnets(t, name, 2)
	create := func(token string, team string) (*ecs.CreateGatewayOutput, error) {
		return client.CreateGateway(ctx, &ecs.CreateGatewayInput{
			Name:                  aws.String(name),
			InfrastructureRoleArn: aws.String(roleArn),
			DeletionProtection:    aws.Bool(false),
			Configuration: &ecstypes.GatewayConfigurationMemberHostSharedAlb{Value: ecstypes.HostSharedAlbConfiguration{
				NetworkConfiguration: &ecstypes.GatewayElbNetworkConfiguration{
					Subnets: subnets, IpAddressType: ecstypes.GatewayElbIpAddressTypeIpv4,
				},
			}},
			Tags:        []ecstypes.Tag{{Key: aws.String("team"), Value: aws.String(team)}},
			ClientToken: aws.String(token),
		})
	}
	token := uniquename.New("gw-token")
	first, err := create(token, "web")
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = client.DeleteGateway(ctx, &ecs.DeleteGatewayInput{Gateway: first.GatewayArn}) })

	retry, err := create(token, "web")
	require.NoError(t, err)
	assert.Equal(t, aws.ToString(first.GatewayArn), aws.ToString(retry.GatewayArn))
	changed, err := create(token, "data")
	require.NoError(t, err, "a request whose token matches a previous one is ignored without an error")
	assert.Equal(t, aws.ToString(first.GatewayArn), aws.ToString(changed.GatewayArn))

	_, err = create(uniquename.New("gw-token"), "web")
	requireECSAPIErrorCode(t, err, "InvalidParameterException")
}
