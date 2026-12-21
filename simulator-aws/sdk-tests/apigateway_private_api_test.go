package aws_sdk_test

import (
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/apigateway"
	apigwtypes "github.com/aws/aws-sdk-go-v2/service/apigateway/types"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/aws/smithy-go"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// apigwInvokeHost sends a request to an execute-api host other than an API's
// default endpoint.
func apigwInvokeHost(t *testing.T, host, path string, header map[string]string) apigwInvocation {
	t.Helper()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+host+path, nil)
	require.NoError(t, err)
	for k, v := range header {
		request.Header.Set(k, v)
	}
	return apigwDo(t, request)
}

// TestAPIGateway_PrivateAPI creates interface VPC endpoints for execute-api,
// which are Pending until their nodes serve, and a private REST API
// associated with one of them. The endpoint reports
// its Regional, zonal and private DNS names; the API deploys only once it
// has a resource policy; and it answers on the endpoint's names with an
// x-apigw-api-id header and on the Route 53 alias of its associated
// endpoint, never on its default endpoint. The resource policy admits only
// the endpoint its aws:SourceVpce condition names, and the endpoint's own
// policy narrows what the endpoint may invoke.
func TestAPIGateway_PrivateAPI(t *testing.T) {
	t.Parallel()
	e := ec2Client()
	c := apigwClient()

	vpc, err := e.CreateVpc(ctx, &ec2.CreateVpcInput{CidrBlock: aws.String("10.126.0.0/16")})
	require.NoError(t, err)
	vpcID := aws.ToString(vpc.Vpc.VpcId)
	var subnets []string
	for i, zone := range []string{"us-east-1a", "us-east-1b"} {
		subnet, err := e.CreateSubnet(ctx, &ec2.CreateSubnetInput{
			VpcId: aws.String(vpcID), CidrBlock: aws.String(fmt.Sprintf("10.126.%d.0/24", i+1)), AvailabilityZone: aws.String(zone),
		})
		require.NoError(t, err)
		subnets = append(subnets, aws.ToString(subnet.Subnet.SubnetId))
	}
	endpoint := func(privateDNS bool, subnetIDs ...string) ec2types.VpcEndpoint {
		out, err := e.CreateVpcEndpoint(ctx, &ec2.CreateVpcEndpointInput{
			VpcId: aws.String(vpcID), ServiceName: aws.String("com.amazonaws.us-east-1.execute-api"),
			VpcEndpointType: ec2types.VpcEndpointTypeInterface, SubnetIds: subnetIDs, PrivateDnsEnabled: aws.Bool(privateDNS),
		})
		require.NoError(t, err)
		id := aws.ToString(out.VpcEndpoint.VpcEndpointId)
		t.Cleanup(func() { _, _ = e.DeleteVpcEndpoints(ctx, &ec2.DeleteVpcEndpointsInput{VpcEndpointIds: []string{id}}) })
		waitVpcEndpointAvailable(t, e, id)
		return *out.VpcEndpoint
	}
	associated := endpoint(true, subnets...)
	other := endpoint(false, subnets[0])
	associatedID := aws.ToString(associated.VpcEndpointId)

	require.Len(t, associated.DnsEntries, 5)
	regional := aws.ToString(associated.DnsEntries[0].DnsName)
	assert.Regexp(t, "^"+regexp.QuoteMeta(associatedID)+`-[a-z0-9]{8}\.execute-api\.us-east-1\.vpce\.amazonaws\.com$`, regional)
	label := strings.TrimSuffix(regional, ".execute-api.us-east-1.vpce.amazonaws.com")
	assert.Equal(t, label+"-us-east-1a.execute-api.us-east-1.vpce.amazonaws.com", aws.ToString(associated.DnsEntries[1].DnsName))
	assert.Equal(t, label+"-us-east-1b.execute-api.us-east-1.vpce.amazonaws.com", aws.ToString(associated.DnsEntries[2].DnsName))
	assert.Equal(t, "execute-api.us-east-1.amazonaws.com", aws.ToString(associated.DnsEntries[3].DnsName))
	zone := aws.ToString(associated.DnsEntries[0].HostedZoneId)
	assert.Equal(t, zone, aws.ToString(associated.DnsEntries[1].HostedZoneId))
	assert.Equal(t, zone, aws.ToString(associated.DnsEntries[2].HostedZoneId))
	assert.NotEqual(t, zone, aws.ToString(associated.DnsEntries[3].HostedZoneId), "the private name comes from the hidden private hosted zone")
	assert.Equal(t, "*.execute-api.us-east-1.amazonaws.com", aws.ToString(associated.DnsEntries[4].DnsName), "execute-api's second private name")
	assert.Equal(t, aws.ToString(associated.DnsEntries[3].HostedZoneId), aws.ToString(associated.DnsEntries[4].HostedZoneId))
	require.Len(t, other.DnsEntries, 2, "an endpoint without private DNS has no private name")
	otherRegional := aws.ToString(other.DnsEntries[0].DnsName)

	api, err := c.CreateRestApi(ctx, &apigateway.CreateRestApiInput{
		Name: aws.String(uniquename.New("private-api")),
		EndpointConfiguration: &apigwtypes.EndpointConfiguration{
			Types: []apigwtypes.EndpointType{apigwtypes.EndpointTypePrivate}, VpcEndpointIds: []string{associatedID},
		},
	})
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
		ResponseTemplates: map[string]string{"application/json": `{"api":"$context.apiId","vpce":"$context.identity.vpceId","vpc":"$context.identity.vpcId"}`},
	})
	require.NoError(t, err)

	_, err = c.CreateDeployment(ctx, &apigateway.CreateDeploymentInput{RestApiId: aws.String(apiID), StageName: aws.String("prod")})
	var apiErr smithy.APIError
	require.True(t, errors.As(err, &apiErr), "a private API without a resource policy deploys: %v", err)
	assert.Equal(t, "BadRequestException", apiErr.ErrorCode())
	assert.Equal(t, "Private REST API doesn't have a resource policy attached to it", apiErr.ErrorMessage())

	policy := fmt.Sprintf(`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":"*","Action":"execute-api:Invoke","Resource":"execute-api:/*","Condition":{"StringEquals":{"aws:SourceVpce":%q}}}]}`, associatedID)
	_, err = c.UpdateRestApi(ctx, &apigateway.UpdateRestApiInput{
		RestApiId:       aws.String(apiID),
		PatchOperations: []apigwtypes.PatchOperation{{Op: apigwtypes.OpReplace, Path: aws.String("/policy"), Value: aws.String(policy)}},
	})
	require.NoError(t, err)
	apigwDeploy(t, c, apiID, "prod", nil)

	byID := map[string]string{"x-apigw-api-id": apiID}
	for name, host := range map[string]string{
		"Route 53 alias":    apiID + "-" + associatedID + ".execute-api.us-east-1.amazonaws.com",
		"Regional DNS name": regional,
		"zonal DNS name":    aws.ToString(associated.DnsEntries[2].DnsName),
	} {
		got := apigwInvokeHost(t, host, "/prod", byID)
		assert.Equal(t, http.StatusOK, got.status, "%s: %s", name, got.body)
		assert.JSONEq(t, fmt.Sprintf(`{"api":%q,"vpce":%q,"vpc":%q}`, apiID, associatedID, vpcID), got.body, name)
	}

	public := apigwInvoke(t, apiID, http.MethodGet, "/prod", "", nil)
	assert.Equal(t, http.StatusForbidden, public.status)
	assert.JSONEq(t, `{"message":"Forbidden"}`, public.body, "a private API's default endpoint refuses every caller")

	unnamed := apigwInvokeHost(t, regional, "/prod", nil)
	assert.Equal(t, http.StatusForbidden, unnamed.status, "an endpoint name without x-apigw-api-id names no API")

	identity, err := stsClient().GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
	require.NoError(t, err)
	resource := "arn:aws:execute-api:us-east-1:" + aws.ToString(identity.Account) + ":" + apiID + "/prod/GET/"
	wrongEndpoint := apigwInvokeHost(t, otherRegional, "/prod", byID)
	assert.Equal(t, http.StatusForbidden, wrongEndpoint.status)
	assert.JSONEq(t, fmt.Sprintf(`{"Message":"User: anonymous is not authorized to perform: execute-api:Invoke on resource: %s"}`, resource), wrongEndpoint.body,
		"the resource policy admits only the endpoint its condition names")

	_, err = e.ModifyVpcEndpoint(ctx, &ec2.ModifyVpcEndpointInput{
		VpcEndpointId:  aws.String(associatedID),
		PolicyDocument: aws.String(fmt.Sprintf(`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":"*","Action":"execute-api:Invoke","Resource":"arn:aws:execute-api:us-east-1:*:%s/prod/POST/*"}]}`, apiID)),
	})
	require.NoError(t, err)
	narrowed := apigwInvokeHost(t, regional, "/prod", byID)
	assert.Equal(t, http.StatusForbidden, narrowed.status)
	assert.JSONEq(t, fmt.Sprintf(`{"Message":"User: anonymous is not authorized to perform: execute-api:Invoke on resource: %s"}`, resource), narrowed.body,
		"the endpoint's policy allows only POST")

	_, err = e.ModifyVpcEndpoint(ctx, &ec2.ModifyVpcEndpointInput{
		VpcEndpointId: aws.String(associatedID),
		PolicyDocument: aws.String(fmt.Sprintf(`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":"*","Action":"execute-api:Invoke","Resource":"*"},`+
			`{"Effect":"Deny","Principal":"*","Action":"execute-api:Invoke","Resource":"arn:aws:execute-api:us-east-1:*:%s/prod/GET/*"}]}`, apiID)),
	})
	require.NoError(t, err)
	denied := apigwInvokeHost(t, regional, "/prod", byID)
	assert.Equal(t, http.StatusForbidden, denied.status)
	assert.JSONEq(t, fmt.Sprintf(`{"Message":"User: anonymous is not authorized to perform: execute-api:Invoke on resource: %s with an explicit deny in a VPC endpoint policy"}`, resource), denied.body,
		"an endpoint policy's explicit deny names the endpoint policy")

	_, err = e.ModifyVpcEndpoint(ctx, &ec2.ModifyVpcEndpointInput{VpcEndpointId: aws.String(associatedID), RemoveSubnetIds: []string{subnets[1]}, PrivateDnsEnabled: aws.Bool(false)})
	require.NoError(t, err)
	described, err := e.DescribeVpcEndpoints(ctx, &ec2.DescribeVpcEndpointsInput{VpcEndpointIds: []string{associatedID}})
	require.NoError(t, err)
	require.Len(t, described.VpcEndpoints, 1)
	var names []string
	for _, entry := range described.VpcEndpoints[0].DnsEntries {
		names = append(names, aws.ToString(entry.DnsName))
	}
	assert.Equal(t, []string{regional, label + "-us-east-1a.execute-api.us-east-1.vpce.amazonaws.com"}, names,
		"the endpoint's names follow its subnets and its private DNS setting")
}
