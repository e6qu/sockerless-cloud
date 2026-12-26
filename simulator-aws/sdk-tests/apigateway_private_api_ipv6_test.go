package aws_sdk_test

import (
	"fmt"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	apigwtypes "github.com/aws/aws-sdk-go-v2/service/apigateway/types"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/aws-sdk-go-v2/service/ecs"
	ecstypes "github.com/aws/aws-sdk-go-v2/service/ecs/types"
	"github.com/stretchr/testify/require"
)

// TestAPIGateway_PrivateAPIOverIPv6 calls a private REST API over IPv6 from
// a dual-stack Amazon ECS task, through a dual-stack execute-api interface
// endpoint whose private DNS answers A and AAAA records. The task takes an
// IPv6 address because its principal's dualStackIPv6 setting is on and its
// subnet assigns IPv6 on creation; the API's resource policy admits the
// subnet's IPv6 range by aws:VpcSourceIp alone, so the same call over IPv4
// is refused.
func TestAPIGateway_PrivateAPIOverIPv6(t *testing.T) {
	t.Parallel()
	e, c, ecsc := ec2Client(), apigwClient(), ecsClient()

	_, err := ecsc.PutAccountSetting(ctx, &ecs.PutAccountSettingInput{Name: ecstypes.SettingName("dualStackIPv6"), Value: aws.String("enabled")})
	require.NoError(t, err)
	vpcID, block := dualStackVPC(t, e, "10.52.0.0/16")
	v6 := subnet64(block, 1)
	subnet := dualStackSubnet(t, e, vpcID, "10.52.1.0/24", v6)
	_, err = e.ModifySubnetAttribute(ctx, &ec2.ModifySubnetAttributeInput{
		SubnetId: aws.String(subnet), AssignIpv6AddressOnCreation: &ec2types.AttributeBooleanValue{Value: aws.Bool(true)},
	})
	require.NoError(t, err)

	created, err := e.CreateVpcEndpoint(ctx, &ec2.CreateVpcEndpointInput{
		VpcId: aws.String(vpcID), ServiceName: aws.String("com.amazonaws.us-east-1.execute-api"),
		VpcEndpointType: ec2types.VpcEndpointTypeInterface, SubnetIds: []string{subnet}, PrivateDnsEnabled: aws.Bool(true),
		IpAddressType: ec2types.IpAddressTypeDualstack,
	})
	require.NoError(t, err)
	endpointID := aws.ToString(created.VpcEndpoint.VpcEndpointId)
	t.Cleanup(func() {
		_, _ = e.DeleteVpcEndpoints(ctx, &ec2.DeleteVpcEndpointsInput{VpcEndpointIds: []string{endpointID}})
	})
	require.Equal(t, ec2types.DnsRecordIpTypeDualstack, created.VpcEndpoint.DnsOptions.DnsRecordIpType)
	waitVpcEndpointAvailable(t, e, endpointID)
	eni := endpointInterface(t, e, endpointID)
	endpoint4, endpoint6 := aws.ToString(eni.PrivateIpAddress), aws.ToString(eni.Ipv6Address)
	require.NotEmpty(t, endpoint6)

	private := apigwMockAPI(t, c, &apigwtypes.EndpointConfiguration{Types: []apigwtypes.EndpointType{apigwtypes.EndpointTypePrivate}},
		fmt.Sprintf(`{"Version":"2012-10-17","Statement":[`+
			`{"Effect":"Allow","Principal":"*","Action":"execute-api:Invoke","Resource":"execute-api:/*","Condition":{"StringEquals":{"aws:SourceVpce":%q},"IpAddress":{"aws:VpcSourceIp":%q}}}]}`,
			endpointID, v6.String()))
	host := private + ".execute-api.us-east-1.amazonaws.com"
	run := apigwVPCCaller(t, ecsc, subnet)
	require.Equal(t, int32(0), run(
		fmt.Sprintf(`getent ahostsv6 %s | grep -qF %s`, host, endpoint6),
		fmt.Sprintf(`getent ahostsv4 %s | grep -qF %s`, host, endpoint4),
		apigwExpectStatus(200, "-6 https://"+host+"/prod"),
		apigwExpectStatus(403, "-4 https://"+host+"/prod"),
	), "exit 10+n names the nth check that failed: AAAA and A answers, then the call over IPv6 and over IPv4")

	_, err = e.ModifyVpcEndpoint(ctx, &ec2.ModifyVpcEndpointInput{
		VpcEndpointId: aws.String(endpointID), DnsOptions: &ec2types.DnsOptionsSpecification{DnsRecordIpType: ec2types.DnsRecordIpTypeIpv4},
	})
	require.NoError(t, err)
	require.Equal(t, int32(0), run(
		fmt.Sprintf(`! getent ahostsv6 %s | grep -qF %s`, host, endpoint6),
		apigwExpectStatus(403, "https://"+host+"/prod"),
	), "with IPv4 records alone the name leads over IPv4, which the policy refuses")
}
