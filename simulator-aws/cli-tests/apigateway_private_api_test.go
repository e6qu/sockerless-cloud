package aws_cli_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAPIGatewayPrivateAPICLI creates an interface VPC endpoint for
// execute-api with create-vpc-endpoint, waits for it to leave pending, and
// creates a private REST API associated with it with create-rest-api.
// create-deployment refuses the API until update-rest-api attaches a
// resource policy; once deployed, the API answers on its Route 53 alias and
// on the endpoint's Regional DNS name, and its default endpoint refuses
// every caller.
func TestAPIGatewayPrivateAPICLI(t *testing.T) {
	t.Parallel()
	q := func(args ...string) string { return strings.TrimSpace(runCLI(t, awsCLI(args...))) }

	vpcID := q("ec2", "create-vpc", "--cidr-block", "10.127.0.0/16", "--query", "Vpc.VpcId", "--output", "text")
	subnet := q("ec2", "create-subnet", "--vpc-id", vpcID, "--cidr-block", "10.127.1.0/24",
		"--availability-zone", "us-east-1a", "--query", "Subnet.SubnetId", "--output", "text")
	var endpoint struct {
		VpcEndpoint struct {
			VpcEndpointID string `json:"VpcEndpointId"`
			DNSEntries    []struct {
				DNSName string `json:"DnsName"`
			} `json:"DnsEntries"`
		} `json:"VpcEndpoint"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("ec2", "create-vpc-endpoint", "--vpc-id", vpcID,
		"--vpc-endpoint-type", "Interface", "--service-name", "com.amazonaws.us-east-1.execute-api",
		"--subnet-ids", subnet, "--private-dns-enabled"))), &endpoint))
	vpceID := endpoint.VpcEndpoint.VpcEndpointID
	t.Cleanup(func() { runCLIIgnore(awsCLI("ec2", "delete-vpc-endpoints", "--vpc-endpoint-ids", vpceID)) })
	// The endpoint is Pending until a node stands at its network interface;
	// the CLI has no waiter for endpoints, so it polls the endpoint's State.
	deadline := time.Now().Add(2 * time.Minute)
	for {
		state := q("ec2", "describe-vpc-endpoints", "--vpc-endpoint-ids", vpceID, "--query", "VpcEndpoints[0].State", "--output", "text")
		if strings.EqualFold(state, "available") {
			break
		}
		require.True(t, strings.EqualFold(state, "pending"), "endpoint %s left pending for %s", vpceID, state)
		require.True(t, time.Now().Before(deadline), "endpoint %s is still pending", vpceID)
		time.Sleep(time.Second)
	}
	var names []string
	for _, entry := range endpoint.VpcEndpoint.DNSEntries {
		names = append(names, entry.DNSName)
	}
	require.Len(t, names, 4)
	assert.Regexp(t, "^"+vpceID+`-[a-z0-9]{8}\.execute-api\.us-east-1\.vpce\.amazonaws\.com$`, names[0])
	assert.Equal(t, strings.Replace(names[0], ".execute-api.", "-us-east-1a.execute-api.", 1), names[1])
	assert.Equal(t, "execute-api.us-east-1.amazonaws.com", names[2])
	assert.Equal(t, "*.execute-api.us-east-1.amazonaws.com", names[3])

	var api struct {
		ID             string `json:"id"`
		RootResourceID string `json:"rootResourceId"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigateway", "create-rest-api", "--name", uniquename.New("cli-private-api"),
		"--endpoint-configuration", fmt.Sprintf(`{"types":["PRIVATE"],"vpcEndpointIds":[%q]}`, vpceID)))), &api))
	t.Cleanup(func() { runCLIIgnore(awsCLI("apigateway", "delete-rest-api", "--rest-api-id", api.ID)) })
	method := []string{"--rest-api-id", api.ID, "--resource-id", api.RootResourceID, "--http-method", "GET"}
	q(append([]string{"apigateway", "put-method", "--authorization-type", "NONE"}, method...)...)
	q(append([]string{"apigateway", "put-integration", "--type", "MOCK", "--request-templates", `{"application/json":"{\"statusCode\": 200}"}`}, method...)...)
	q(append([]string{"apigateway", "put-method-response", "--status-code", "200"}, method...)...)
	q(append([]string{"apigateway", "put-integration-response", "--status-code", "200",
		"--response-templates", `{"application/json":"{\"stage\": \"$context.stage\"}"}`}, method...)...)

	refused := runCLIExpectError(t, awsCLI("apigateway", "create-deployment", "--rest-api-id", api.ID, "--stage-name", "prod"))
	assert.Contains(t, refused, "BadRequestException")
	assert.Contains(t, refused, "Private REST API doesn't have a resource policy attached to it")

	policy := fmt.Sprintf(`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":"*","Action":"execute-api:Invoke","Resource":"execute-api:/*","Condition":{"StringEquals":{"aws:SourceVpce":%q}}}]}`, vpceID)
	value, err := json.Marshal(policy)
	require.NoError(t, err)
	q("apigateway", "update-rest-api", "--rest-api-id", api.ID, "--patch-operations", "op=replace,path=/policy,value="+string(value))
	q("apigateway", "create-deployment", "--rest-api-id", api.ID, "--stage-name", "prod")

	proxy, err := url.Parse(baseURL)
	require.NoError(t, err)
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxy)}}
	get := func(host string, header map[string]string) (int, string) {
		request, err := http.NewRequest(http.MethodGet, "http://"+host+"/prod", nil)
		require.NoError(t, err)
		for k, v := range header {
			request.Header.Set(k, v)
		}
		response, err := client.Do(request)
		require.NoError(t, err)
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		require.NoError(t, err)
		return response.StatusCode, string(body)
	}
	status, body := get(api.ID+"-"+vpceID+".execute-api.us-east-1.amazonaws.com", nil)
	require.Equal(t, http.StatusOK, status, body)
	assert.JSONEq(t, `{"stage":"prod"}`, body)
	status, body = get(names[0], map[string]string{"x-apigw-api-id": api.ID})
	require.Equal(t, http.StatusOK, status, body)
	assert.JSONEq(t, `{"stage":"prod"}`, body)
	status, body = get(api.ID+".execute-api.us-east-1.amazonaws.com", nil)
	assert.Equal(t, http.StatusForbidden, status)
	assert.JSONEq(t, `{"message":"Forbidden"}`, body)
}
