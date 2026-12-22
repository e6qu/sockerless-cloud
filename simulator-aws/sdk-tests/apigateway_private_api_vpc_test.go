package aws_sdk_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/acm"
	"github.com/aws/aws-sdk-go-v2/service/apigateway"
	apigwtypes "github.com/aws/aws-sdk-go-v2/service/apigateway/types"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/aws-sdk-go-v2/service/ecs"
	ecstypes "github.com/aws/aws-sdk-go-v2/service/ecs/types"
	"github.com/aws/aws-sdk-go-v2/service/route53"
	r53types "github.com/aws/aws-sdk-go-v2/service/route53/types"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/require"
)

// apigwMockAPI creates a REST API of the endpoint configuration whose root
// GET answers 200 from a MOCK integration.
func apigwMockAPI(t *testing.T, c *apigateway.Client, endpoint *apigwtypes.EndpointConfiguration, policy string) string {
	t.Helper()
	api, err := c.CreateRestApi(ctx, &apigateway.CreateRestApiInput{Name: aws.String(uniquename.New("vpc-api")), EndpointConfiguration: endpoint, Policy: aws.String(policy)})
	require.NoError(t, err)
	apiID := aws.ToString(api.Id)
	t.Cleanup(func() { _, _ = c.DeleteRestApi(ctx, &apigateway.DeleteRestApiInput{RestApiId: aws.String(apiID)}) })
	root := aws.ToString(api.RootResourceId)
	_, err = c.PutMethod(ctx, &apigateway.PutMethodInput{
		RestApiId: aws.String(apiID), ResourceId: aws.String(root), HttpMethod: aws.String("GET"), AuthorizationType: aws.String("NONE"),
	})
	require.NoError(t, err)
	_, err = c.PutIntegration(ctx, &apigateway.PutIntegrationInput{
		RestApiId: aws.String(apiID), ResourceId: aws.String(root), HttpMethod: aws.String("GET"), Type: apigwtypes.IntegrationTypeMock,
		RequestTemplates: map[string]string{"application/json": `{"statusCode": 200}`},
	})
	require.NoError(t, err)
	_, err = c.PutMethodResponse(ctx, &apigateway.PutMethodResponseInput{
		RestApiId: aws.String(apiID), ResourceId: aws.String(root), HttpMethod: aws.String("GET"), StatusCode: aws.String("200"),
	})
	require.NoError(t, err)
	_, err = c.PutIntegrationResponse(ctx, &apigateway.PutIntegrationResponseInput{
		RestApiId: aws.String(apiID), ResourceId: aws.String(root), HttpMethod: aws.String("GET"), StatusCode: aws.String("200"),
		ResponseTemplates: map[string]string{"application/json": `{"vpce":"$context.identity.vpceId"}`},
	})
	require.NoError(t, err)
	apigwDeploy(t, c, apiID, "prod", nil)
	return apiID
}

// apigwVPCCaller returns a function that runs an Amazon ECS task in subnet
// whose shell runs the prelude, then each check in turn, and returns the
// task's exit code: 0 when every check held, 10+n when the nth did not.
func apigwVPCCaller(t *testing.T, ecsc *ecs.Client, subnet string, prelude ...string) func(checks ...string) int32 {
	t.Helper()
	cluster := uniquename.New("vpc-caller")
	_, err := ecsc.CreateCluster(ctx, &ecs.CreateClusterInput{ClusterName: aws.String(cluster)})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = ecsc.DeleteCluster(ctx, &ecs.DeleteClusterInput{Cluster: aws.String(cluster)}) })
	t.Cleanup(func() { stopECSTasksInSubnet(t, ecsc, subnet) })
	return func(checks ...string) int32 {
		t.Helper()
		script := append(append([]string{}, prelude...),
			`status() { curl -s -o /dev/null -w '%{http_code}' --max-time 20 "$@"; }`,
			`answer() { want=$1; shift; got=$(curl -s -w ' %{http_code}' --max-time 20 "$@"); echo "$got"; [ "${got##* }" = "$want" ]; }`,
		)
		for i, check := range checks {
			script = append(script, fmt.Sprintf("%s || exit %d", check, 10+i))
		}
		definition, err := ecsc.RegisterTaskDefinition(ctx, &ecs.RegisterTaskDefinitionInput{
			Family:                  aws.String(cluster),
			NetworkMode:             ecstypes.NetworkModeAwsvpc,
			RequiresCompatibilities: []ecstypes.Compatibility{ecstypes.CompatibilityFargate},
			Cpu:                     aws.String("256"),
			Memory:                  aws.String("512"),
			ContainerDefinitions: []ecstypes.ContainerDefinition{{
				Name:       aws.String("caller"),
				Image:      aws.String("mirror.gcr.io/amazon/aws-cli:2.27.49"),
				EntryPoint: []string{"sh", "-c"},
				Command:    []string{strings.Join(script, "\n")},
			}},
		})
		require.NoError(t, err)
		started, err := ecsc.RunTask(ctx, &ecs.RunTaskInput{
			Cluster: aws.String(cluster), TaskDefinition: definition.TaskDefinition.TaskDefinitionArn,
			LaunchType: ecstypes.LaunchTypeFargate,
			NetworkConfiguration: &ecstypes.NetworkConfiguration{
				AwsvpcConfiguration: &ecstypes.AwsVpcConfiguration{Subnets: []string{subnet}},
			},
		})
		require.NoError(t, err)
		require.Len(t, started.Tasks, 1)
		taskArn := aws.ToString(started.Tasks[0].TaskArn)
		cleanupECSTask(t, ecsc, cluster, taskArn)
		task := waitTaskStopped(t, ecsc, cluster, taskArn)
		require.NotEmpty(t, task.Containers)
		require.NotNil(t, task.Containers[0].ExitCode, "%s", aws.ToString(task.StoppedReason))
		return aws.ToInt32(task.Containers[0].ExitCode)
	}
}

// apigwExpectStatus is the check that curl, given args, answers status.
func apigwExpectStatus(status int, args string) string {
	return fmt.Sprintf(`[ "$(status %s)" = %d ]`, args, status)
}

// apigwExpectAnswer is the check that curl, given args, answers status with
// a body that holds want, which must hold no single quote.
func apigwExpectAnswer(status int, want, args string) string {
	return fmt.Sprintf(`answer %d %s | grep -qF -- '%s'`, status, args, want)
}

// TestAPIGateway_PrivateAPIFromInsideTheVPC runs an Amazon ECS task in a
// VPC whose execute-api interface endpoint has private DNS on, and calls a
// private REST API from it over HTTPS as a VPC caller does, trusting the
// endpoint's certificate through the image's own CA bundle and the private
// custom domain's imported certificate as its caller is given it: by the
// API's default name,
// by the endpoint's Regional name with the API in the Host header or in
// x-apigw-api-id, and through a private custom domain name the endpoint has
// a domain name access association with, both by the domain name a private
// hosted zone answers and with it in the Host header. A public API's default
// name answers nothing through the endpoint. The API's resource policy
// admits the caller by aws:VpcSourceIp and refuses any request that carries
// aws:SourceIp, which a request through an endpoint never does; a policy
// naming another range refuses the task. The endpoint's network interfaces
// admit only what their security groups do: the VPC's default group the
// endpoint joins, then a group that admits nothing, which times the task
// out, until a rule admits its subnet.
func TestAPIGateway_PrivateAPIFromInsideTheVPC(t *testing.T) {
	t.Parallel()
	e, c, ecsc, r53 := ec2Client(), apigwClient(), ecsClient(), r53Client()

	vpc, err := e.CreateVpc(ctx, &ec2.CreateVpcInput{CidrBlock: aws.String("10.50.0.0/16")})
	require.NoError(t, err)
	vpcID := aws.ToString(vpc.Vpc.VpcId)
	subnet := aws.ToString(createSubnetFor(t, e, vpc.Vpc.VpcId, "10.50.1.0/24"))
	created, err := e.CreateVpcEndpoint(ctx, &ec2.CreateVpcEndpointInput{
		VpcId: aws.String(vpcID), ServiceName: aws.String("com.amazonaws.us-east-1.execute-api"),
		VpcEndpointType: ec2types.VpcEndpointTypeInterface, SubnetIds: []string{subnet}, PrivateDnsEnabled: aws.Bool(true),
	})
	require.NoError(t, err)
	endpointID := aws.ToString(created.VpcEndpoint.VpcEndpointId)
	t.Cleanup(func() {
		_, _ = e.DeleteVpcEndpoints(ctx, &ec2.DeleteVpcEndpointsInput{VpcEndpointIds: []string{endpointID}})
	})
	waitVpcEndpointAvailable(t, e, endpointID)
	regional := aws.ToString(created.VpcEndpoint.DnsEntries[0].DnsName)
	endpointZone := aws.ToString(created.VpcEndpoint.DnsEntries[0].HostedZoneId)

	apiPolicy := func(vpcSourceRange string) string {
		return fmt.Sprintf(`{"Version":"2012-10-17","Statement":[`+
			`{"Effect":"Allow","Principal":"*","Action":"execute-api:Invoke","Resource":"execute-api:/*","Condition":{"StringEquals":{"aws:SourceVpce":%q},"IpAddress":{"aws:VpcSourceIp":%q}}},`+
			`{"Effect":"Deny","Principal":"*","Action":"execute-api:Invoke","Resource":"execute-api:/*","Condition":{"Null":{"aws:SourceIp":"false"}}}]}`,
			endpointID, vpcSourceRange)
	}
	private := apigwMockAPI(t, c, &apigwtypes.EndpointConfiguration{Types: []apigwtypes.EndpointType{apigwtypes.EndpointTypePrivate}}, apiPolicy("10.50.1.0/24"))
	public := apigwMockAPI(t, c, &apigwtypes.EndpointConfiguration{Types: []apigwtypes.EndpointType{apigwtypes.EndpointTypeRegional}},
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":"*","Action":"execute-api:Invoke","Resource":"execute-api:/*"}]}`)

	const domainName = "orders.private-api.example.com"
	domainCertificate := importELBv2Certificate(t, domainName)
	domainPEM, err := acmClient().GetCertificate(ctx, &acm.GetCertificateInput{CertificateArn: aws.String(domainCertificate)})
	require.NoError(t, err)
	domain, err := c.CreateDomainName(ctx, &apigateway.CreateDomainNameInput{
		DomainName:            aws.String(domainName),
		CertificateArn:        aws.String(domainCertificate),
		EndpointConfiguration: &apigwtypes.EndpointConfiguration{Types: []apigwtypes.EndpointType{apigwtypes.EndpointTypePrivate}},
		Policy: aws.String(fmt.Sprintf(`{"Version":"2012-10-17","Statement":[`+
			`{"Effect":"Allow","Principal":"*","Action":"execute-api:Invoke","Resource":["execute-api:/*"]},`+
			`{"Effect":"Deny","Principal":"*","Action":"execute-api:Invoke","Resource":["execute-api:/*"],"Condition":{"StringNotEquals":{"aws:SourceVpce":%q}}}]}`, endpointID)),
	})
	require.NoError(t, err)
	domainID := aws.ToString(domain.DomainNameId)
	t.Cleanup(func() {
		_, _ = c.DeleteDomainName(ctx, &apigateway.DeleteDomainNameInput{DomainName: aws.String(domainName), DomainNameId: aws.String(domainID)})
	})
	_, err = c.CreateBasePathMapping(ctx, &apigateway.CreateBasePathMappingInput{
		DomainName: aws.String(domainName), DomainNameId: aws.String(domainID), RestApiId: aws.String(private), Stage: aws.String("prod"), BasePath: aws.String("v1"),
	})
	require.NoError(t, err)
	association, err := c.CreateDomainNameAccessAssociation(ctx, &apigateway.CreateDomainNameAccessAssociationInput{
		DomainNameArn: domain.DomainNameArn, AccessAssociationSource: aws.String(endpointID), AccessAssociationSourceType: apigwtypes.AccessAssociationSourceTypeVpce,
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = c.DeleteDomainNameAccessAssociation(ctx, &apigateway.DeleteDomainNameAccessAssociationInput{DomainNameAccessAssociationArn: association.DomainNameAccessAssociationArn})
	})

	zone, err := r53.CreateHostedZone(ctx, &route53.CreateHostedZoneInput{
		Name:             aws.String(domainName),
		CallerReference:  aws.String("private-api-vpc-" + vpcID),
		HostedZoneConfig: &r53types.HostedZoneConfig{PrivateZone: true},
		VPC:              &r53types.VPC{VPCId: aws.String(vpcID), VPCRegion: r53types.VPCRegionUsEast1},
	})
	require.NoError(t, err)
	zoneID := aws.ToString(zone.HostedZone.Id)
	record := &r53types.ResourceRecordSet{
		Name: aws.String(domainName), Type: r53types.RRTypeA,
		AliasTarget: &r53types.AliasTarget{DNSName: aws.String(regional), HostedZoneId: aws.String(endpointZone), EvaluateTargetHealth: false},
	}
	_, err = r53.ChangeResourceRecordSets(ctx, &route53.ChangeResourceRecordSetsInput{
		HostedZoneId: aws.String(zoneID),
		ChangeBatch:  &r53types.ChangeBatch{Changes: []r53types.Change{{Action: r53types.ChangeActionCreate, ResourceRecordSet: record}}},
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = r53.ChangeResourceRecordSets(ctx, &route53.ChangeResourceRecordSetsInput{
			HostedZoneId: aws.String(zoneID),
			ChangeBatch:  &r53types.ChangeBatch{Changes: []r53types.Change{{Action: r53types.ChangeActionDelete, ResourceRecordSet: record}}},
		})
		_, _ = r53.DeleteHostedZone(ctx, &route53.DeleteHostedZoneInput{Id: aws.String(zoneID)})
	})

	privateHost := private + ".execute-api.us-east-1.amazonaws.com"
	run := apigwVPCCaller(t, ecsc, subnet,
		"cat > /tmp/domain.pem <<'PEM'\n"+strings.TrimSpace(aws.ToString(domainPEM.Certificate))+"\nPEM")
	expect := apigwExpectStatus

	require.Equal(t, int32(0), run(
		expect(200, "https://"+privateHost+"/prod"),
		expect(200, fmt.Sprintf("-H 'Host: %s' https://%s/prod", privateHost, regional)),
		expect(200, fmt.Sprintf("-H 'x-apigw-api-id: %s' https://%s/prod", private, regional)),
		expect(403, "https://"+public+".execute-api.us-east-1.amazonaws.com/prod"),
		expect(200, "--cacert /tmp/domain.pem https://"+domainName+"/v1"),
		expect(200, fmt.Sprintf("-H 'Host: %s' https://%s/v1", domainName, regional)),
		`[ "$(status http://`+privateHost+`/prod)" = 000 ]`,
	), "exit 10+n names the nth call that answered otherwise; the endpoint serves no plain HTTP")

	defaults, err := e.DescribeSecurityGroups(ctx, &ec2.DescribeSecurityGroupsInput{Filters: []ec2types.Filter{
		{Name: aws.String("vpc-id"), Values: []string{vpcID}}, {Name: aws.String("group-name"), Values: []string{"default"}},
	}})
	require.NoError(t, err)
	require.Len(t, defaults.SecurityGroups, 1)
	require.Len(t, created.VpcEndpoint.Groups, 1, "an endpoint created without groups joins the VPC's default group")
	require.Equal(t, aws.ToString(defaults.SecurityGroups[0].GroupId), aws.ToString(created.VpcEndpoint.Groups[0].GroupId))
	closed, err := e.CreateSecurityGroup(ctx, &ec2.CreateSecurityGroupInput{
		GroupName: aws.String(uniquename.New("vpce-closed")), Description: aws.String("admits nothing yet"), VpcId: aws.String(vpcID),
	})
	require.NoError(t, err)
	_, err = e.ModifyVpcEndpoint(ctx, &ec2.ModifyVpcEndpointInput{
		VpcEndpointId: aws.String(endpointID), AddSecurityGroupIds: []string{aws.ToString(closed.GroupId)},
		RemoveSecurityGroupIds: []string{aws.ToString(defaults.SecurityGroups[0].GroupId)},
	})
	require.NoError(t, err)
	described, err := e.DescribeVpcEndpoints(ctx, &ec2.DescribeVpcEndpointsInput{VpcEndpointIds: []string{endpointID}})
	require.NoError(t, err)
	require.Len(t, described.VpcEndpoints[0].Groups, 1)
	require.Equal(t, aws.ToString(closed.GroupId), aws.ToString(described.VpcEndpoints[0].Groups[0].GroupId))
	require.Equal(t, int32(0), run(`curl -s -o /dev/null --max-time 5 https://`+privateHost+`/prod; [ $? = 28 ]`),
		"an endpoint whose groups admit nothing times the caller out")
	_, err = e.AuthorizeSecurityGroupIngress(ctx, &ec2.AuthorizeSecurityGroupIngressInput{
		GroupId: closed.GroupId,
		IpPermissions: []ec2types.IpPermission{{
			IpProtocol: aws.String("tcp"), FromPort: aws.Int32(0), ToPort: aws.Int32(65535),
			IpRanges: []ec2types.IpRange{{CidrIp: aws.String("10.50.1.0/24")}},
		}},
	})
	require.NoError(t, err)
	require.Equal(t, int32(0), run(expect(200, "https://"+privateHost+"/prod")), "a rule admitting the task's subnet admits it")

	_, err = c.UpdateRestApi(ctx, &apigateway.UpdateRestApiInput{
		RestApiId:       aws.String(private),
		PatchOperations: []apigwtypes.PatchOperation{{Op: apigwtypes.OpReplace, Path: aws.String("/policy"), Value: aws.String(apiPolicy("198.51.100.0/24"))}},
	})
	require.NoError(t, err)
	require.Equal(t, int32(0), run(expect(200, "https://"+privateHost+"/prod")), "a stage holds the policy its deployment froze")
	apigwDeploy(t, c, private, "prod", nil)
	require.Equal(t, int32(0), run(
		expect(403, "https://"+privateHost+"/prod"),
		expect(403, "--cacert /tmp/domain.pem https://"+domainName+"/v1"),
	), "a resource policy naming another range refuses the task once deployed")

	// The task's curl speaks TLS 1.2 at most and offers HTTP/2. Under a
	// TLS 1.3 policy the API's own names refuse its handshake, while the
	// endpoint's names keep the TLS_1_2 a private API defaults to and the
	// domain name its own policy, and reach the resource policy.
	_, err = c.UpdateRestApi(ctx, &apigateway.UpdateRestApiInput{RestApiId: aws.String(private), PatchOperations: []apigwtypes.PatchOperation{
		{Op: apigwtypes.OpReplace, Path: aws.String("/securityPolicy"), Value: aws.String("SecurityPolicy_TLS13_1_3_2025_09")},
		{Op: apigwtypes.OpReplace, Path: aws.String("/endpointAccessMode"), Value: aws.String("BASIC")},
	}})
	require.NoError(t, err)
	require.Equal(t, int32(0), run(
		fmt.Sprintf(`[ "$(curl -s -o /dev/null -w '%%{http_version}' --http2 --max-time 20 -H 'x-apigw-api-id: %s' https://%s/prod)" = 1.1 ]`, private, regional),
		`[ "$(status https://`+privateHost+`/prod)" = 000 ]`,
		expect(403, fmt.Sprintf("-H 'x-apigw-api-id: %s' https://%s/prod", private, regional)),
		expect(403, "--cacert /tmp/domain.pem https://"+domainName+"/v1"),
	), "a private API answers HTTP/2 as HTTP/1.1, and each name takes its own security policy: "+
		"a refused handshake answers 000, the resource policy 403 (exit 10+n names the nth call)")
}
