package aws_sdk_test

import (
	"encoding/json"
	"net"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/apigateway"
	apigwtypes "github.com/aws/aws-sdk-go-v2/service/apigateway/types"
	"github.com/aws/aws-sdk-go-v2/service/apigatewayv2"
	apigwv2types "github.com/aws/aws-sdk-go-v2/service/apigatewayv2/types"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	elbv2 "github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2"
	elbtypes "github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2/types"
	"github.com/aws/aws-sdk-go-v2/service/servicediscovery"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// apigwPrivateBackend echoes the path, Host and X-Forwarded-For that reached
// it, tagged with its own name.
func apigwPrivateBackend(t *testing.T, name string) (string, int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"backend": name, "path": r.URL.Path, "query": r.URL.RawQuery, "host": r.Host, "xff": r.Header.Get("X-Forwarded-For"),
		})
	})}
	go func() { _ = server.Serve(ln) }()
	t.Cleanup(func() { _ = server.Close() })
	host, portText, err := net.SplitHostPort(ln.Addr().String())
	require.NoError(t, err)
	port, err := strconv.Atoi(portText)
	require.NoError(t, err)
	return host, port
}

func apigwPrivateEcho(t *testing.T, inv apigwInvocation) map[string]string {
	t.Helper()
	var out map[string]string
	require.NoError(t, json.Unmarshal([]byte(inv.body), &out), inv.body)
	return out
}

// apigwPrivateVPC creates a VPC with two subnets in two Availability Zones
// and a security group, the network a VPC link V2 joins.
func apigwPrivateVPC(t *testing.T, octet string) (string, []string, string) {
	t.Helper()
	vpcID, subnets := elbv2FidVPCSubnets(t, "10."+octet+".0.0/16", "10."+octet+".1.0/24", "10."+octet+".2.0/24")
	sg, err := ec2Client().CreateSecurityGroup(ctx, &ec2.CreateSecurityGroupInput{
		GroupName: aws.String(uniquename.New("vpc-link")), Description: aws.String("VPC link"), VpcId: aws.String(vpcID),
	})
	require.NoError(t, err)
	return vpcID, subnets, aws.ToString(sg.GroupId)
}

// apigwPrivateALB puts the backend behind an Application Load Balancer's
// HTTP listener on port 80 and waits for it to be in service.
func apigwPrivateALB(t *testing.T, vpcID string, subnets []string, host string, port int) (string, string) {
	t.Helper()
	elb := elbv2Client()
	lbArn := elbv2FidLoadBalancer(t, elb, subnets, "vpclink-alb", elbtypes.LoadBalancerTypeEnumApplication)
	t.Cleanup(func() {
		_, _ = elb.DeleteLoadBalancer(ctx, &elbv2.DeleteLoadBalancerInput{LoadBalancerArn: aws.String(lbArn)})
	})
	tg, err := elb.CreateTargetGroup(ctx, &elbv2.CreateTargetGroupInput{
		Name: aws.String(uniquename.New("vpclink-tg")), Protocol: elbtypes.ProtocolEnumHttp, Port: aws.Int32(80),
		VpcId: aws.String(vpcID), TargetType: elbtypes.TargetTypeEnumIp,
		HealthCheckIntervalSeconds: aws.Int32(5), HealthCheckTimeoutSeconds: aws.Int32(2),
	})
	require.NoError(t, err)
	tgArn := aws.ToString(tg.TargetGroups[0].TargetGroupArn)
	target := elbtypes.TargetDescription{Id: aws.String(host), Port: aws.Int32(int32(port))}
	_, err = elb.RegisterTargets(ctx, &elbv2.RegisterTargetsInput{TargetGroupArn: aws.String(tgArn), Targets: []elbtypes.TargetDescription{target}})
	require.NoError(t, err)
	listener, err := elb.CreateListener(ctx, &elbv2.CreateListenerInput{
		LoadBalancerArn: aws.String(lbArn), Protocol: elbtypes.ProtocolEnumHttp, Port: aws.Int32(80),
		DefaultActions: []elbtypes.Action{{Type: elbtypes.ActionTypeEnumForward, TargetGroupArn: aws.String(tgArn)}},
	})
	require.NoError(t, err)
	waitForELBv2TargetHealth(t, tgArn, target, elbtypes.TargetHealthStateEnumHealthy)
	return lbArn, aws.ToString(listener.Listeners[0].ListenerArn)
}

// apigwVpcLinkV2 creates a VPC link V2, waits for API Gateway to provision
// its network interfaces, and returns the link and the interfaces' addresses.
func apigwVpcLinkV2(t *testing.T, subnets []string, sg string) (string, []string) {
	t.Helper()
	c := apigwv2Client()
	link, err := c.CreateVpcLink(ctx, &apigatewayv2.CreateVpcLinkInput{
		Name: aws.String(uniquename.New("vpc-link")), SubnetIds: subnets, SecurityGroupIds: []string{sg},
	})
	require.NoError(t, err)
	id := aws.ToString(link.VpcLinkId)
	assert.Equal(t, apigwv2types.VpcLinkStatusPending, link.VpcLinkStatus)
	t.Cleanup(func() { _, _ = c.DeleteVpcLink(ctx, &apigatewayv2.DeleteVpcLinkInput{VpcLinkId: aws.String(id)}) })
	require.Eventually(t, func() bool {
		got, err := c.GetVpcLink(ctx, &apigatewayv2.GetVpcLinkInput{VpcLinkId: aws.String(id)})
		return err == nil && got.VpcLinkStatus == apigwv2types.VpcLinkStatusAvailable
	}, 30*time.Second, 100*time.Millisecond, "VPC link %s stayed PENDING", id)
	enis, err := ec2Client().DescribeNetworkInterfaces(ctx, &ec2.DescribeNetworkInterfacesInput{Filters: []ec2types.Filter{
		{Name: aws.String("subnet-id"), Values: subnets},
		{Name: aws.String("requester-managed"), Values: []string{"true"}},
	}})
	require.NoError(t, err)
	require.Len(t, enis.NetworkInterfaces, len(subnets), "the link has an interface in each subnet")
	var addresses []string
	for _, eni := range enis.NetworkInterfaces {
		assert.Equal(t, []string{sg}, apigwGroupIDs(eni.Groups))
		addresses = append(addresses, aws.ToString(eni.PrivateIpAddress))
	}
	return id, addresses
}

func apigwGroupIDs(groups []ec2types.GroupIdentifier) []string {
	var ids []string
	for _, g := range groups {
		ids = append(ids, aws.ToString(g.GroupId))
	}
	return ids
}

// TestAPIGatewayV2_PrivateIntegrations reaches an Application Load
// Balancer's HTTP and HTTPS listeners and an AWS Cloud Map service through a
// VPC link V2. The request carries the stage in its path, and the load
// balancer sees it come from one of the link's network interfaces. Deleting the link deletes its
// interfaces.
func TestAPIGatewayV2_PrivateIntegrations(t *testing.T) {
	t.Parallel()
	c := apigwv2Client()
	vpcID, subnets, sg := apigwPrivateVPC(t, "103")
	albHost, albPort := apigwPrivateBackend(t, "alb")
	_, listenerArn := apigwPrivateALB(t, vpcID, subnets, albHost, albPort)
	linkID, linkAddresses := apigwVpcLinkV2(t, subnets, sg)

	mapHost, mapPort := apigwPrivateBackend(t, "cloud-map")
	cm := cmClient()
	ns, err := cm.CreateHttpNamespace(ctx, &servicediscovery.CreateHttpNamespaceInput{Name: aws.String(uniquename.New("vpclink-ns"))})
	require.NoError(t, err)
	nsID := cmNamespaceIDFromOp(t, cm, ns.OperationId)
	t.Cleanup(func() { _, _ = cm.DeleteNamespace(ctx, &servicediscovery.DeleteNamespaceInput{Id: aws.String(nsID)}) })
	svc, err := cm.CreateService(ctx, &servicediscovery.CreateServiceInput{Name: aws.String("orders"), NamespaceId: aws.String(nsID)})
	require.NoError(t, err)
	svcID := aws.ToString(svc.Service.Id)
	t.Cleanup(func() { _, _ = cm.DeleteService(ctx, &servicediscovery.DeleteServiceInput{Id: aws.String(svcID)}) })
	for _, inst := range []struct{ id, deployment, port string }{
		{"green", "green", strconv.Itoa(mapPort)},
		{"blue", "blue", "1"},
	} {
		_, err = cm.RegisterInstance(ctx, &servicediscovery.RegisterInstanceInput{
			ServiceId: aws.String(svcID), InstanceId: aws.String(inst.id),
			Attributes: map[string]string{"AWS_INSTANCE_IPV4": mapHost, "AWS_INSTANCE_PORT": inst.port, "deployment": inst.deployment},
		})
		require.NoError(t, err)
	}

	apiID := apigwv2HTTPAPI(t, c, "v2-private", nil)
	alb, err := c.CreateIntegration(ctx, &apigatewayv2.CreateIntegrationInput{
		ApiId: aws.String(apiID), IntegrationType: apigwv2types.IntegrationTypeHttpProxy, IntegrationMethod: aws.String("ANY"),
		ConnectionType: apigwv2types.ConnectionTypeVpcLink, ConnectionId: aws.String(linkID),
		IntegrationUri: aws.String(listenerArn), PayloadFormatVersion: aws.String("1.0"),
	})
	require.NoError(t, err)
	cloudMap, err := c.CreateIntegration(ctx, &apigatewayv2.CreateIntegrationInput{
		ApiId: aws.String(apiID), IntegrationType: apigwv2types.IntegrationTypeHttpProxy, IntegrationMethod: aws.String("ANY"),
		ConnectionType: apigwv2types.ConnectionTypeVpcLink, ConnectionId: aws.String(linkID),
		IntegrationUri:       aws.String(aws.ToString(svc.Service.Arn) + "?deployment=green"),
		PayloadFormatVersion: aws.String("1.0"),
		RequestParameters:    map[string]string{"overwrite:path": "$request.path"},
	})
	require.NoError(t, err)
	apigwv2Route(t, c, apiID, "ANY /items/{proxy+}", aws.ToString(alb.IntegrationId), nil)
	apigwv2Route(t, c, apiID, "GET /orders", aws.ToString(cloudMap.IntegrationId), nil)
	_, err = c.CreateStage(ctx, &apigatewayv2.CreateStageInput{ApiId: aws.String(apiID), StageName: aws.String("test"), AutoDeploy: aws.Bool(true)})
	require.NoError(t, err)

	served := apigwInvoke(t, apiID, http.MethodGet, "/test/items/7?color=red", "", nil)
	require.Equal(t, http.StatusOK, served.status, served.body)
	echo := apigwPrivateEcho(t, served)
	assert.Equal(t, "alb", echo["backend"])
	assert.Equal(t, "/test/items/7", echo["path"], "a private integration's request includes the stage")
	assert.Equal(t, "color=red", echo["query"])
	assert.Contains(t, linkAddresses, echo["xff"], "the load balancer sees the VPC link's interface as the client")

	served = apigwInvoke(t, apiID, http.MethodGet, "/test/orders", "", nil)
	require.Equal(t, http.StatusOK, served.status, served.body)
	echo = apigwPrivateEcho(t, served)
	assert.Equal(t, "cloud-map", echo["backend"], "the service ARN's query selects the instances DiscoverInstances returns")
	assert.Equal(t, "/orders", echo["path"], "overwrite:path with $request.path drops the stage")

	// An HTTPS listener presents an ACM certificate, which API Gateway trusts
	// as it trusts the Amazon authorities that sign ACM certificates; the
	// listener, too, sees the request come from one of the link's interfaces.
	const secureName = "orders.vpclink-v2.test"
	certArn := issueDNSValidatedCertificate(t, secureName, "vpclink-v2.test.")
	elb := elbv2Client()
	httpListener, err := elb.DescribeListeners(ctx, &elbv2.DescribeListenersInput{ListenerArns: []string{listenerArn}})
	require.NoError(t, err)
	var secureListener string
	elbv2CreateListenerOnFreePort(t, func(port int32) error {
		out, err := elb.CreateListener(ctx, &elbv2.CreateListenerInput{
			LoadBalancerArn: httpListener.Listeners[0].LoadBalancerArn, Protocol: elbtypes.ProtocolEnumHttps, Port: aws.Int32(port),
			Certificates:   []elbtypes.Certificate{{CertificateArn: aws.String(certArn)}},
			DefaultActions: httpListener.Listeners[0].DefaultActions,
		})
		if err == nil {
			secureListener = aws.ToString(out.Listeners[0].ListenerArn)
		}
		return err
	})
	secure, err := c.CreateIntegration(ctx, &apigatewayv2.CreateIntegrationInput{
		ApiId: aws.String(apiID), IntegrationType: apigwv2types.IntegrationTypeHttpProxy, IntegrationMethod: aws.String("ANY"),
		ConnectionType: apigwv2types.ConnectionTypeVpcLink, ConnectionId: aws.String(linkID),
		IntegrationUri: aws.String(secureListener), PayloadFormatVersion: aws.String("1.0"),
		TlsConfig: &apigwv2types.TlsConfigInput{ServerNameToVerify: aws.String(secureName)},
	})
	require.NoError(t, err)
	apigwv2Route(t, c, apiID, "GET /secure", aws.ToString(secure.IntegrationId), nil)
	served = apigwInvoke(t, apiID, http.MethodGet, "/test/secure", "", nil)
	require.Equal(t, http.StatusOK, served.status, served.body)
	echo = apigwPrivateEcho(t, served)
	assert.Equal(t, "alb", echo["backend"])
	assert.True(t, strings.HasPrefix(echo["host"], secureName+":"), "the request carries the name the certificate covers: %s", echo["host"])
	assert.Contains(t, linkAddresses, echo["xff"], "the HTTPS listener sees the VPC link's interface as the client")

	_, err = c.DeleteVpcLink(ctx, &apigatewayv2.DeleteVpcLinkInput{VpcLinkId: aws.String(linkID)})
	require.NoError(t, err)
	enis, err := ec2Client().DescribeNetworkInterfaces(ctx, &ec2.DescribeNetworkInterfacesInput{Filters: []ec2types.Filter{
		{Name: aws.String("subnet-id"), Values: subnets}, {Name: aws.String("requester-managed"), Values: []string{"true"}},
	}})
	require.NoError(t, err)
	assert.Empty(t, enis.NetworkInterfaces, "deleting the link deletes its interfaces")
	served = apigwInvoke(t, apiID, http.MethodGet, "/test/items/7", "", nil)
	assert.Equal(t, http.StatusInternalServerError, served.status, "an integration through a deleted link fails")
}

// TestAPIGatewayV2_VpcLinkWithoutItsSubnetFails covers a VPC link V2 whose
// subnet does not exist: it turns FAILED and creates no interface.
func TestAPIGatewayV2_VpcLinkWithoutItsSubnetFails(t *testing.T) {
	t.Parallel()
	c := apigwv2Client()
	link, err := c.CreateVpcLink(ctx, &apigatewayv2.CreateVpcLinkInput{Name: aws.String(uniquename.New("vpc-link")), SubnetIds: []string{"subnet-0000000000000dead"}})
	require.NoError(t, err)
	id := aws.ToString(link.VpcLinkId)
	t.Cleanup(func() { _, _ = c.DeleteVpcLink(ctx, &apigatewayv2.DeleteVpcLinkInput{VpcLinkId: aws.String(id)}) })
	var got *apigatewayv2.GetVpcLinkOutput
	require.Eventually(t, func() bool {
		got, err = c.GetVpcLink(ctx, &apigatewayv2.GetVpcLinkInput{VpcLinkId: aws.String(id)})
		return err == nil && got.VpcLinkStatus != apigwv2types.VpcLinkStatusPending
	}, 30*time.Second, 100*time.Millisecond)
	assert.Equal(t, apigwv2types.VpcLinkStatusFailed, got.VpcLinkStatus)
	assert.Contains(t, aws.ToString(got.VpcLinkStatusMessage), "subnet-0000000000000dead")
}

// TestAPIGateway_PrivateIntegrations reaches a load balancer from a REST API
// through a VPC link V2 named by a stage variable, with the integration URI's
// host as the request's Host, and a Network Load Balancer through a VPC link
// V1, as a WebSocket API's private integration does too.
func TestAPIGateway_PrivateIntegrations(t *testing.T) {
	t.Parallel()
	c := apigwClient()
	elb := elbv2Client()
	vpcID, subnets, sg := apigwPrivateVPC(t, "104")
	albHost, albPort := apigwPrivateBackend(t, "alb")
	albArn, _ := apigwPrivateALB(t, vpcID, subnets, albHost, albPort)
	linkV2, linkAddresses := apigwVpcLinkV2(t, subnets, sg)

	nlbHost, nlbPort := apigwPrivateBackend(t, "nlb")
	nlbArn := elbv2FidLoadBalancer(t, elb, subnets[:1], "vpclink-nlb", elbtypes.LoadBalancerTypeEnumNetwork)
	t.Cleanup(func() {
		_, _ = elb.DeleteLoadBalancer(ctx, &elbv2.DeleteLoadBalancerInput{LoadBalancerArn: aws.String(nlbArn)})
	})
	tg, err := elb.CreateTargetGroup(ctx, &elbv2.CreateTargetGroupInput{
		Name: aws.String(uniquename.New("vpclink-nlb-tg")), Protocol: elbtypes.ProtocolEnumTcp, Port: aws.Int32(int32(nlbPort)),
		VpcId: aws.String(vpcID), TargetType: elbtypes.TargetTypeEnumIp,
	})
	require.NoError(t, err)
	tgArn := aws.ToString(tg.TargetGroups[0].TargetGroupArn)
	nlbTarget := elbtypes.TargetDescription{Id: aws.String(nlbHost), Port: aws.Int32(int32(nlbPort))}
	_, err = elb.RegisterTargets(ctx, &elbv2.RegisterTargetsInput{TargetGroupArn: aws.String(tgArn), Targets: []elbtypes.TargetDescription{nlbTarget}})
	require.NoError(t, err)
	listenerPort := elbv2CreateListenerOnFreePort(t, func(port int32) error {
		_, err := elb.CreateListener(ctx, &elbv2.CreateListenerInput{
			LoadBalancerArn: aws.String(nlbArn), Protocol: elbtypes.ProtocolEnumTcp, Port: aws.Int32(port),
			DefaultActions: []elbtypes.Action{{Type: elbtypes.ActionTypeEnumForward, TargetGroupArn: aws.String(tgArn)}},
		})
		return err
	})
	waitForELBv2TargetHealth(t, tgArn, nlbTarget, elbtypes.TargetHealthStateEnumHealthy)
	v1, err := c.CreateVpcLink(ctx, &apigateway.CreateVpcLinkInput{Name: aws.String(uniquename.New("vpc-link-v1")), TargetArns: []string{nlbArn}})
	require.NoError(t, err)
	linkV1 := aws.ToString(v1.Id)
	t.Cleanup(func() { _, _ = c.DeleteVpcLink(ctx, &apigateway.DeleteVpcLinkInput{VpcLinkId: aws.String(linkV1)}) })
	require.Eventually(t, func() bool {
		got, err := c.GetVpcLink(ctx, &apigateway.GetVpcLinkInput{VpcLinkId: aws.String(linkV1)})
		return err == nil && got.Status == apigwtypes.VpcLinkStatusAvailable
	}, 30*time.Second, 100*time.Millisecond, "VPC link %s stayed PENDING", linkV1)

	apiID, ids := apigwRestAPI(t, c, "rest-private", "/v2", "/v1")
	for _, m := range []struct {
		path string
		in   apigateway.PutIntegrationInput
	}{
		{"/v2", apigateway.PutIntegrationInput{
			Uri: aws.String("http://orders.example.internal/backend/v2"), ConnectionId: aws.String("${stageVariables.vpcLinkV2Id}"),
			IntegrationTarget: aws.String(albArn),
		}},
		{"/v1", apigateway.PutIntegrationInput{
			Uri: aws.String("http://ledger.example.internal:" + strconv.Itoa(int(listenerPort)) + "/backend/v1"), ConnectionId: aws.String(linkV1),
		}},
	} {
		_, err = c.PutMethod(ctx, &apigateway.PutMethodInput{
			RestApiId: aws.String(apiID), ResourceId: aws.String(ids[m.path]), HttpMethod: aws.String("GET"), AuthorizationType: aws.String("NONE"),
		})
		require.NoError(t, err)
		in := m.in
		in.RestApiId, in.ResourceId, in.HttpMethod = aws.String(apiID), aws.String(ids[m.path]), aws.String("GET")
		in.Type, in.IntegrationHttpMethod, in.ConnectionType = apigwtypes.IntegrationTypeHttpProxy, aws.String("GET"), apigwtypes.ConnectionTypeVpcLink
		_, err = c.PutIntegration(ctx, &in)
		require.NoError(t, err)
	}
	apigwDeploy(t, c, apiID, "prod", map[string]string{"vpcLinkV2Id": linkV2})

	served := apigwInvoke(t, apiID, http.MethodGet, "/prod/v2", "", nil)
	require.Equal(t, http.StatusOK, served.status, served.body)
	echo := apigwPrivateEcho(t, served)
	assert.Equal(t, "alb", echo["backend"])
	assert.Equal(t, "/backend/v2", echo["path"])
	assert.Equal(t, "orders.example.internal", echo["host"], "the integration URI sets the request's Host")
	assert.Contains(t, linkAddresses, echo["xff"])

	served = apigwInvoke(t, apiID, http.MethodGet, "/prod/v1", "", nil)
	require.Equal(t, http.StatusOK, served.status, served.body)
	echo = apigwPrivateEcho(t, served)
	assert.Equal(t, "nlb", echo["backend"])
	assert.Equal(t, "/backend/v1", echo["path"])
	assert.True(t, strings.HasPrefix(echo["host"], "ledger.example.internal:"), echo["host"])

	v2 := apigwv2Client()
	wsID := apigwWSAPI(t, v2, "ws-private", `\$default`)
	ws, err := v2.CreateIntegration(ctx, &apigatewayv2.CreateIntegrationInput{
		ApiId: aws.String(wsID), IntegrationType: apigwv2types.IntegrationTypeHttpProxy, IntegrationMethod: aws.String("POST"),
		IntegrationUri: aws.String("http://ledger.example.internal:" + strconv.Itoa(int(listenerPort)) + "/backend/ws"),
		ConnectionType: apigwv2types.ConnectionTypeVpcLink, ConnectionId: aws.String(linkV1),
	})
	require.NoError(t, err)
	apigwWSTwoWay(t, v2, wsID, apigwv2Route(t, v2, wsID, "$default", aws.ToString(ws.IntegrationId), nil))
	apigwWSStage(t, v2, wsID, "live")
	conn, _, err := apigwWSDial(t, apigwWSDialer, apigwWSURL(wsID, "live", ""), nil)
	require.NoError(t, err)
	require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(`{"hello":"ledger"}`)))
	echo = map[string]string{}
	require.NoError(t, json.Unmarshal([]byte(apigwWSRead(t, conn)), &echo))
	assert.Equal(t, "nlb", echo["backend"], "a WebSocket API's private integration reaches the VPC link V1's Network Load Balancer")
	assert.Equal(t, "/backend/ws", echo["path"])
	assert.True(t, strings.HasPrefix(echo["host"], "ledger.example.internal:"), echo["host"])
}
