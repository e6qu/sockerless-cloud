package apigatewayprivateapi_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/ecs"
	ecstypes "github.com/aws/aws-sdk-go-v2/service/ecs/types"

	"github.com/e6qu/sockerless-cloud/simulator-aws/terraform-tests/internal/tfsim"
	"github.com/stretchr/testify/require"
)

// TestAPIGatewayPrivateAPITerraform applies an interface VPC endpoint for
// execute-api and a private REST API associated with it, with a resource
// policy admitting only that endpoint, and a private custom domain name
// mapping the stage with a domain name access association with the
// endpoint, named by the two. An Amazon ECS task in the VPC reaches the
// stage on the API's Route 53 alias, the endpoint's Regional DNS name, the
// API's private DNS name and the custom domain, each reporting the endpoint
// in $context.identity.vpceId; outside the VPC the API's default endpoint
// refuses every caller.
func TestAPIGatewayPrivateAPITerraform(t *testing.T) {
	env := tfsim.Start(t, ".")
	env.Terraform(t, "init")
	env.Terraform(t, "apply", "-auto-approve")
	var outputs map[string]struct {
		Value string `json:"value"`
	}
	require.NoError(t, json.Unmarshal(env.Terraform(t, "output", "-json"), &outputs))
	apiID, vpceID := outputs["api_id"].Value, outputs["vpce_id"].Value
	ctx := context.Background()

	ecsc := ecs.New(ecs.Options{Region: "us-east-1", BaseEndpoint: aws.String(env.Endpoint), HTTPClient: env.Client,
		Credentials: credentials.NewStaticCredentialsProvider("test", "test", "")})
	started, err := ecsc.RunTask(ctx, &ecs.RunTaskInput{
		Cluster: aws.String(outputs["cluster"].Value), TaskDefinition: aws.String(outputs["caller_task_definition"].Value),
		LaunchType: ecstypes.LaunchTypeFargate,
		NetworkConfiguration: &ecstypes.NetworkConfiguration{
			AwsvpcConfiguration: &ecstypes.AwsVpcConfiguration{Subnets: []string{outputs["subnet_id"].Value}},
		},
	})
	require.NoError(t, err)
	require.Len(t, started.Tasks, 1)
	stopped, err := ecs.NewTasksStoppedWaiter(ecsc).WaitForOutput(ctx, &ecs.DescribeTasksInput{
		Cluster: aws.String(outputs["cluster"].Value), Tasks: []string{aws.ToString(started.Tasks[0].TaskArn)},
	}, 5*time.Minute)
	require.NoError(t, err)
	require.NotEmpty(t, stopped.Tasks[0].Containers)
	require.NotNil(t, stopped.Tasks[0].Containers[0].ExitCode, aws.ToString(stopped.Tasks[0].StoppedReason))
	require.Equal(t, int32(0), aws.ToInt32(stopped.Tasks[0].Containers[0].ExitCode),
		"the Route 53 alias, the Regional name with x-apigw-api-id, the private DNS name and the private custom domain answer in the VPC (exit 10+n names the nth check)")

	// The default endpoint answers outside every VPC, and refuses.
	proxy, err := url.Parse(env.BaseURL)
	require.NoError(t, err)
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxy)}}
	response, err := client.Get("http://" + apiID + ".execute-api.us-east-1.amazonaws.com/" + outputs["stage"].Value)
	require.NoError(t, err)
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	require.Equal(t, http.StatusForbidden, response.StatusCode, string(body))

	domainARN := outputs["domain_name_arn"].Value
	require.Regexp(t, `^arn:aws:apigateway:us-east-1:\d{12}:/domainnames/orders\.private-api\.example\.test\+[a-z0-9]+$`, domainARN)
	require.Equal(t, strings.Replace(domainARN, ":/domainnames/", ":/domainnameaccessassociations/domainname/", 1)+"/vpcesource/"+vpceID,
		outputs["access_association_arn"].Value, "an access association is named by its domain name and its endpoint")

	env.Terraform(t, "plan", "-detailed-exitcode")
}
