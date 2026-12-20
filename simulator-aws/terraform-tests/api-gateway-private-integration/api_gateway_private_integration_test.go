package apigatewayprivateintegration_test

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	elbv2 "github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2"
	elbtypes "github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2/types"
	"github.com/e6qu/sockerless-cloud/simulator-aws/terraform-tests/internal/tfsim"
	"github.com/stretchr/testify/require"
)

// TestAPIGatewayPrivateIntegrationTerraform applies a VPC link V2 to an
// internal Application Load Balancer, an HTTP API whose VPC_LINK integration
// names the load balancer's listener, and a REST API whose VPC_LINK
// integration names the load balancer, reaching the link through a stage
// variable. Both reach the target: the HTTP API's request carries its stage,
// and the REST API's carries the integration URI's path and host.
func TestAPIGatewayPrivateIntegrationTerraform(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	backend := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"path": r.URL.Path, "host": r.Host})
	})}
	go func() { _ = backend.Serve(ln) }()
	defer backend.Close()
	targetIP, targetPort, err := net.SplitHostPort(ln.Addr().String())
	require.NoError(t, err)

	env := tfsim.Start(t, ".")
	env.Terraform(t, "init")
	vars := []string{"-var", "target_ip=" + targetIP, "-var", "target_port=" + targetPort}
	env.Terraform(t, append([]string{"apply", "-auto-approve"}, vars...)...)
	var outputs map[string]struct {
		Value string `json:"value"`
	}
	require.NoError(t, json.Unmarshal(env.Terraform(t, "output", "-json"), &outputs))
	require.NotEmpty(t, outputs["vpc_link_id"].Value)

	elb := elbv2.New(elbv2.Options{Region: "us-east-1", BaseEndpoint: aws.String(env.Endpoint), HTTPClient: env.Client,
		Credentials: credentials.NewStaticCredentialsProvider("test", "test", "")})
	port, err := strconv.Atoi(targetPort)
	require.NoError(t, err)
	require.NoError(t, elbv2.NewTargetInServiceWaiter(elb).Wait(context.Background(), &elbv2.DescribeTargetHealthInput{
		TargetGroupArn: aws.String(outputs["target_group_arn"].Value),
		Targets:        []elbtypes.TargetDescription{{Id: aws.String(targetIP), Port: aws.Int32(int32(port))}},
	}, time.Minute))

	// The invoke URLs' hosts are the APIs' execute-api names; the simulator is
	// the proxy coordinate that reaches them, over plain HTTP.
	proxy, err := url.Parse(env.BaseURL)
	require.NoError(t, err)
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxy)}}
	get := func(invokeURL, path string) map[string]string {
		t.Helper()
		response, err := client.Get(strings.Replace(strings.TrimSuffix(invokeURL, "/"), "https://", "http://", 1) + path)
		require.NoError(t, err)
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, response.StatusCode, string(body))
		var out map[string]string
		require.NoError(t, json.Unmarshal(body, &out), string(body))
		return out
	}
	require.Equal(t, "/test/items", get(outputs["http_invoke_url"].Value, "/items")["path"])
	require.Equal(t, map[string]string{"path": "/backend/orders", "host": "orders.example.internal"},
		get(outputs["rest_invoke_url"].Value, "/orders"))

	env.Terraform(t, append([]string{"plan", "-detailed-exitcode"}, vars...)...)
	env.Terraform(t, append([]string{"destroy", "-auto-approve"}, vars...)...)
}
