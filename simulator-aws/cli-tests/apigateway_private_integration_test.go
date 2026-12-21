package aws_cli_test

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAPIGatewayPrivateIntegrationCLI creates a VPC link V2 with
// create-vpc-link, waits for API Gateway to provision its network interfaces,
// and routes an HTTP API through it to an Application Load Balancer's
// listener with a VPC_LINK integration: the request carries the stage, and
// the load balancer sees it come from the link's interface.
func TestAPIGatewayPrivateIntegrationCLI(t *testing.T) {
	t.Parallel()
	q := func(args ...string) string { return strings.TrimSpace(runCLI(t, awsCLI(args...))) }
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	backend := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"path": r.URL.Path, "xff": r.Header.Get("X-Forwarded-For")})
	})}
	go func() { _ = backend.Serve(ln) }()
	t.Cleanup(func() { _ = backend.Close() })
	host, port, err := net.SplitHostPort(ln.Addr().String())
	require.NoError(t, err)

	vpcID := q("ec2", "create-vpc", "--cidr-block", "10.109.0.0/16", "--query", "Vpc.VpcId", "--output", "text")
	var subnets []string
	for i, zone := range []string{"us-east-1a", "us-east-1b"} {
		subnets = append(subnets, q("ec2", "create-subnet", "--vpc-id", vpcID, "--cidr-block", "10.109."+string(rune('1'+i))+".0/24",
			"--availability-zone", zone, "--query", "Subnet.SubnetId", "--output", "text"))
	}
	sg := q("ec2", "create-security-group", "--group-name", uniquename.New("cli-vpc-link"), "--description", "VPC link",
		"--vpc-id", vpcID, "--query", "GroupId", "--output", "text")

	lbArn := q("elbv2", "create-load-balancer", "--name", uniquename.New("cli-vpclink-lb"), "--type", "application",
		"--subnets", subnets[0], subnets[1], "--query", "LoadBalancers[0].LoadBalancerArn", "--output", "text")
	t.Cleanup(func() { runCLIIgnore(awsCLI("elbv2", "delete-load-balancer", "--load-balancer-arn", lbArn)) })
	tgArn := q("elbv2", "create-target-group", "--name", uniquename.New("cli-vpclink-tg"), "--protocol", "HTTP", "--port", "80",
		"--vpc-id", vpcID, "--target-type", "ip", "--health-check-interval-seconds", "5", "--health-check-timeout-seconds", "2",
		"--query", "TargetGroups[0].TargetGroupArn", "--output", "text")
	target := "Id=" + host + ",Port=" + port
	q("elbv2", "register-targets", "--target-group-arn", tgArn, "--targets", target)
	listenerArn := q("elbv2", "create-listener", "--load-balancer-arn", lbArn, "--protocol", "HTTP", "--port", "80",
		"--default-actions", "Type=forward,TargetGroupArn="+tgArn, "--query", "Listeners[0].ListenerArn", "--output", "text")
	waitForELBv2TargetHealthCLI(t, tgArn, target, "healthy")

	var link struct {
		VpcLinkID     string `json:"VpcLinkId"`
		VpcLinkStatus string `json:"VpcLinkStatus"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigatewayv2", "create-vpc-link", "--name", uniquename.New("cli-vpc-link"),
		"--subnet-ids", subnets[0], subnets[1], "--security-group-ids", sg))), &link))
	assert.Equal(t, "PENDING", link.VpcLinkStatus)
	t.Cleanup(func() { runCLIIgnore(awsCLI("apigatewayv2", "delete-vpc-link", "--vpc-link-id", link.VpcLinkID)) })
	require.Eventually(t, func() bool {
		return q("apigatewayv2", "get-vpc-link", "--vpc-link-id", link.VpcLinkID, "--query", "VpcLinkStatus", "--output", "text") == "AVAILABLE"
	}, 30*time.Second, 250*time.Millisecond, "the VPC link stays PENDING")
	addresses := strings.Fields(q("ec2", "describe-network-interfaces",
		"--filters", "Name=tag:VpcLinkId,Values="+link.VpcLinkID,
		"--query", "NetworkInterfaces[].PrivateIpAddress", "--output", "text"))
	require.Len(t, addresses, 2, "the link has an interface in each subnet")

	apiID := q("apigatewayv2", "create-api", "--name", uniquename.New("cli-private"), "--protocol-type", "HTTP",
		"--query", "ApiId", "--output", "text")
	t.Cleanup(func() { runCLIIgnore(awsCLI("apigatewayv2", "delete-api", "--api-id", apiID)) })
	integrationID := q("apigatewayv2", "create-integration", "--api-id", apiID, "--integration-type", "HTTP_PROXY",
		"--integration-method", "GET", "--connection-type", "VPC_LINK", "--connection-id", link.VpcLinkID,
		"--integration-uri", listenerArn, "--payload-format-version", "1.0", "--query", "IntegrationId", "--output", "text")
	q("apigatewayv2", "create-route", "--api-id", apiID, "--route-key", "GET /items", "--target", "integrations/"+integrationID)
	q("apigatewayv2", "create-stage", "--api-id", apiID, "--stage-name", "test", "--auto-deploy")

	proxy, err := url.Parse(baseURL)
	require.NoError(t, err)
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxy)}}
	response, err := client.Get("http://" + apiID + ".execute-api.us-east-1.amazonaws.com/test/items")
	require.NoError(t, err)
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, response.StatusCode, string(body))
	var echo map[string]string
	require.NoError(t, json.Unmarshal(body, &echo))
	assert.Equal(t, "/test/items", echo["path"])
	assert.Contains(t, addresses, echo["xff"])
}
