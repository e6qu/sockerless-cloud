package aws_sdk_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/aws-sdk-go-v2/service/ecs"
	ecstypes "github.com/aws/aws-sdk-go-v2/service/ecs/types"
	"github.com/aws/aws-sdk-go-v2/service/lambda"
	lambdatypes "github.com/aws/aws-sdk-go-v2/service/lambda/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestLambda_VpcConfig_Ipv6AllowedForDualStackReachesIPv6 expects a function
// that allows IPv6 for its dual-stack subnet to reach an Amazon ECS task at
// the task's IPv6 address, and a function on the same subnet that leaves the
// option off, as it is by default, to have no IPv6 to reach it with.
func TestLambda_VpcConfig_Ipv6AllowedForDualStackReachesIPv6(t *testing.T) {
	t.Parallel()
	lc, e, ecsc := lambdaClient(), ec2Client(), ecsClient()

	_, err := ecsc.PutAccountSetting(ctx, &ecs.PutAccountSettingInput{Name: ecstypes.SettingName("dualStackIPv6"), Value: aws.String("enabled")})
	require.NoError(t, err)
	vpcID, block := dualStackVPC(t, e, "10.229.0.0/16")
	subnet := dualStackSubnet(t, e, vpcID, "10.229.1.0/24", subnet64(block, 1))
	_, err = e.ModifySubnetAttribute(ctx, &ec2.ModifySubnetAttributeInput{
		SubnetId: aws.String(subnet), AssignIpv6AddressOnCreation: &ec2types.AttributeBooleanValue{Value: aws.Bool(true)},
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = e.DeleteSubnet(ctx, &ec2.DeleteSubnetInput{SubnetId: aws.String(subnet)})
		_, _ = e.DeleteVpc(ctx, &ec2.DeleteVpcInput{VpcId: aws.String(vpcID)})
	})

	target := lambdaIPv6Target(t, ecsc, subnet)

	invoke := func(name string, allow bool) *lambda.InvokeOutput {
		t.Helper()
		_, err := lc.CreateFunction(ctx, &lambda.CreateFunctionInput{
			FunctionName:  aws.String(name),
			Role:          aws.String(serviceRole(t, "lambda.amazonaws.com")),
			PackageType:   lambdatypes.PackageTypeImage,
			Code:          &lambdatypes.FunctionCode{ImageUri: aws.String(lambdaHandlerImageName)},
			Architectures: nativeLambdaArchitectures(),
			Timeout:       aws.Int32(10),
			VpcConfig:     &lambdatypes.VpcConfig{SubnetIds: []string{subnet}, Ipv6AllowedForDualStack: aws.Bool(allow)},
		})
		require.NoError(t, err)
		t.Cleanup(func() {
			_, _ = lc.DeleteFunction(ctx, &lambda.DeleteFunctionInput{FunctionName: aws.String(name)})
		})
		cfg, err := lc.GetFunctionConfiguration(ctx, &lambda.GetFunctionConfigurationInput{FunctionName: aws.String(name)})
		require.NoError(t, err)
		assert.Equal(t, allow, aws.ToBool(cfg.VpcConfig.Ipv6AllowedForDualStack))
		out, err := lc.Invoke(ctx, &lambda.InvokeInput{
			FunctionName: aws.String(name),
			Payload:      []byte(fmt.Sprintf(`{"action":"http-get","url":"http://[%s]:8080/"}`, target)),
		})
		require.NoError(t, err)
		return out
	}

	allowed := invoke("vpc-ipv6-allowed", true)
	require.Nil(t, allowed.FunctionError, "%s", allowed.Payload)
	var response struct {
		StatusCode int    `json:"statusCode"`
		Body       string `json:"body"`
	}
	require.NoError(t, json.Unmarshal(allowed.Payload, &response))
	assert.Equal(t, 200, response.StatusCode)
	assert.Equal(t, "lambda-ipv6-ok\n", response.Body)

	refused := invoke("vpc-ipv6-default", false)
	require.NotNil(t, refused.FunctionError, "a function without IPv6 reached %s: %s", target, refused.Payload)
}

// lambdaIPv6Target runs an Amazon ECS task serving HTTP on port 8080 in the
// subnet and returns the task's IPv6 address.
func lambdaIPv6Target(t *testing.T, ecsc *ecs.Client, subnet string) string {
	t.Helper()
	cluster := "lambda-ipv6-target"
	_, err := ecsc.CreateCluster(ctx, &ecs.CreateClusterInput{ClusterName: aws.String(cluster)})
	require.NoError(t, err)
	definition, err := ecsc.RegisterTaskDefinition(ctx, &ecs.RegisterTaskDefinitionInput{
		Family:                  aws.String(cluster),
		NetworkMode:             ecstypes.NetworkModeAwsvpc,
		RequiresCompatibilities: []ecstypes.Compatibility{ecstypes.CompatibilityFargate},
		Cpu:                     aws.String("256"),
		Memory:                  aws.String("512"),
		ContainerDefinitions: []ecstypes.ContainerDefinition{{
			StopTimeout: aws.Int32(2),
			Name:        aws.String("http-target"),
			Image:       aws.String("mirror.gcr.io/library/busybox:latest"),
			Essential:   aws.Bool(true),
			Command:     []string{"sh", "-c", "echo lambda-ipv6-ok > /tmp/index.html; exec httpd -f -p 8080 -h /tmp"},
		}},
	})
	require.NoError(t, err)
	definitionARN := aws.ToString(definition.TaskDefinition.TaskDefinitionArn)
	t.Cleanup(func() {
		_, _ = ecsc.DeregisterTaskDefinition(ctx, &ecs.DeregisterTaskDefinitionInput{TaskDefinition: aws.String(definitionARN)})
		_, _ = ecsc.DeleteCluster(ctx, &ecs.DeleteClusterInput{Cluster: aws.String(cluster)})
	})
	started, err := ecsc.RunTask(ctx, &ecs.RunTaskInput{
		Cluster: aws.String(cluster), TaskDefinition: aws.String(definitionARN), LaunchType: ecstypes.LaunchTypeFargate,
		NetworkConfiguration: &ecstypes.NetworkConfiguration{AwsvpcConfiguration: &ecstypes.AwsVpcConfiguration{Subnets: []string{subnet}}},
	})
	require.NoError(t, err)
	require.Len(t, started.Tasks, 1)
	taskARN := aws.ToString(started.Tasks[0].TaskArn)
	t.Cleanup(func() {
		_, _ = ecsc.StopTask(ctx, &ecs.StopTaskInput{Cluster: aws.String(cluster), Task: aws.String(taskARN)})
	})
	waitForECSTaskStatus(t, ecsc, cluster, taskARN, "RUNNING")
	described, err := ecsc.DescribeTasks(ctx, &ecs.DescribeTasksInput{Cluster: aws.String(cluster), Tasks: []string{taskARN}})
	require.NoError(t, err)
	require.Len(t, described.Tasks, 1)
	require.NotEmpty(t, described.Tasks[0].Containers)
	require.NotEmpty(t, described.Tasks[0].Containers[0].NetworkInterfaces)
	ipv6 := aws.ToString(described.Tasks[0].Containers[0].NetworkInterfaces[0].Ipv6Address)
	require.NotEmpty(t, ipv6, "the task in a subnet that assigns IPv6 holds an IPv6 address")
	return ipv6
}

// TestLambda_VpcConfig_Ipv6AllowedForDualStackNeedsDualStackSubnets expects
// CreateFunction to refuse IPv6 for a subnet without an IPv6 range: the
// option needs every subnet the function joins to be dual-stack.
func TestLambda_VpcConfig_Ipv6AllowedForDualStackNeedsDualStackSubnets(t *testing.T) {
	t.Parallel()
	lc, e := lambdaClient(), ec2Client()
	vpcID, block := dualStackVPC(t, e, "10.230.0.0/16")
	dual := dualStackSubnet(t, e, vpcID, "10.230.1.0/24", subnet64(block, 1))
	sn, err := e.CreateSubnet(ctx, &ec2.CreateSubnetInput{VpcId: aws.String(vpcID), CidrBlock: aws.String("10.230.2.0/24")})
	require.NoError(t, err)
	v4only := aws.ToString(sn.Subnet.SubnetId)
	t.Cleanup(func() {
		_, _ = e.DeleteSubnet(ctx, &ec2.DeleteSubnetInput{SubnetId: aws.String(dual)})
		_, _ = e.DeleteSubnet(ctx, &ec2.DeleteSubnetInput{SubnetId: aws.String(v4only)})
		_, _ = e.DeleteVpc(ctx, &ec2.DeleteVpcInput{VpcId: aws.String(vpcID)})
	})

	_, err = lc.CreateFunction(ctx, &lambda.CreateFunctionInput{
		FunctionName:  aws.String("vpc-ipv6-v4-subnet"),
		Role:          aws.String(serviceRole(t, "lambda.amazonaws.com")),
		PackageType:   lambdatypes.PackageTypeImage,
		Code:          &lambdatypes.FunctionCode{ImageUri: aws.String(lambdaHandlerImageName)},
		Architectures: nativeLambdaArchitectures(),
		VpcConfig:     &lambdatypes.VpcConfig{SubnetIds: []string{dual, v4only}, Ipv6AllowedForDualStack: aws.Bool(true)},
	})
	var invalid *lambdatypes.InvalidParameterValueException
	require.True(t, errors.As(err, &invalid), "%v", err)

	name := "vpc-ipv6-dual-subnet"
	_, err = lc.CreateFunction(ctx, &lambda.CreateFunctionInput{
		FunctionName:  aws.String(name),
		Role:          aws.String(serviceRole(t, "lambda.amazonaws.com")),
		PackageType:   lambdatypes.PackageTypeImage,
		Code:          &lambdatypes.FunctionCode{ImageUri: aws.String(lambdaHandlerImageName)},
		Architectures: nativeLambdaArchitectures(),
		VpcConfig:     &lambdatypes.VpcConfig{SubnetIds: []string{dual}, Ipv6AllowedForDualStack: aws.Bool(true)},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = lc.DeleteFunction(ctx, &lambda.DeleteFunctionInput{FunctionName: aws.String(name)}) })
	_, err = lc.UpdateFunctionConfiguration(ctx, &lambda.UpdateFunctionConfigurationInput{
		FunctionName: aws.String(name),
		VpcConfig:    &lambdatypes.VpcConfig{SubnetIds: []string{v4only}, Ipv6AllowedForDualStack: aws.Bool(true)},
	})
	require.True(t, errors.As(err, &invalid), "%v", err)
}
