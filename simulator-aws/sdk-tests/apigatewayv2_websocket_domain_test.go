package aws_sdk_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/service/apigatewaymanagementapi"
	"github.com/aws/aws-sdk-go-v2/service/apigatewayv2"
	apigwv2types "github.com/aws/aws-sdk-go-v2/service/apigatewayv2/types"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAPIGatewayV2_WebSocketCustomDomain connects to a WebSocket API stage
// through a custom domain name's API mapping and has a backend post to the
// connection at the mapping's base path, with no stage in the path.
func TestAPIGatewayV2_WebSocketCustomDomain(t *testing.T) {
	t.Parallel()
	c := apigwv2Client()
	domain := fmt.Sprintf("ws-%d.sdk-custom-domains.example.com", time.Now().UnixNano())
	regional := apigwCustomDomain(t, c, domain, "")
	// The domain's DNS alias resolves it to its Regional domain name.
	resolve := func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		if host == domain {
			addr = net.JoinHostPort(regional, port)
		}
		return simDialContext(ctx, network, addr)
	}

	apiID := apigwWSAPI(t, c, "ws-domain", "$request.body.action")
	integration, err := c.CreateIntegration(ctx, &apigatewayv2.CreateIntegrationInput{
		ApiId: aws.String(apiID), IntegrationType: apigwv2types.IntegrationTypeMock,
		TemplateSelectionExpression: aws.String(`\$default`),
		RequestTemplates:            map[string]string{"$default": `{"statusCode": 200}`},
	})
	require.NoError(t, err)
	_, err = c.CreateIntegrationResponse(ctx, &apigatewayv2.CreateIntegrationResponseInput{
		ApiId: aws.String(apiID), IntegrationId: integration.IntegrationId, IntegrationResponseKey: aws.String("$default"),
		TemplateSelectionExpression: aws.String(`\$default`),
		ResponseTemplates: map[string]string{
			"$default": `{"domain":"$context.domainName","stage":"$context.stage","connection":"$context.connectionId"}`,
		},
	})
	require.NoError(t, err)
	apigwWSTwoWay(t, c, apiID, apigwv2Route(t, c, apiID, "whoami", aws.ToString(integration.IntegrationId), nil))
	apigwWSStage(t, c, apiID, "live")
	_, err = c.CreateApiMapping(ctx, &apigatewayv2.CreateApiMappingInput{
		DomainName: aws.String(domain), ApiMappingKey: aws.String("chat"), ApiId: aws.String(apiID), Stage: aws.String("live"),
	})
	require.NoError(t, err)
	httpAPI := apigwv2HTTPAPI(t, c, "ws-domain-http", nil)
	_, err = c.CreateStage(ctx, &apigatewayv2.CreateStageInput{ApiId: aws.String(httpAPI), StageName: aws.String("$default")})
	require.NoError(t, err)
	_, err = c.CreateApiMapping(ctx, &apigatewayv2.CreateApiMappingInput{
		DomainName: aws.String(domain), ApiMappingKey: aws.String("rest"), ApiId: aws.String(httpAPI), Stage: aws.String("$default"),
	})
	var badRequest *apigwv2types.BadRequestException
	require.ErrorAs(t, err, &badRequest, "a domain name that maps a WebSocket API maps no HTTP API")

	dialer := *apigwWSDialer
	dialer.NetDialContext = resolve
	_, refused, err := apigwWSDial(t, &dialer, "ws://"+domain+"/elsewhere", nil)
	require.ErrorIs(t, err, websocket.ErrBadHandshake)
	assert.Equal(t, http.StatusForbidden, refused.StatusCode, "a base path no mapping has")
	conn, _, err := apigwWSDial(t, &dialer, "ws://"+domain+"/chat", nil)
	require.NoError(t, err)
	require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(`{"action":"whoami"}`)))
	var whoami map[string]string
	require.NoError(t, json.Unmarshal([]byte(apigwWSRead(t, conn)), &whoami))
	assert.Equal(t, domain, whoami["domain"], "$context.domainName is the custom domain name")
	assert.Equal(t, "live", whoami["stage"])

	management := apigatewaymanagementapi.NewFromConfig(sdkConfig(), func(o *apigatewaymanagementapi.Options) {
		o.BaseEndpoint = aws.String("http://" + domain + "/chat")
		o.HTTPClient = awshttp.NewBuildableClient().WithTransportOptions(func(tr *http.Transport) { tr.DialContext = resolve })
	})
	_, err = management.PostToConnection(ctx, &apigatewaymanagementapi.PostToConnectionInput{
		ConnectionId: aws.String(whoami["connection"]), Data: []byte(`{"via":"custom domain"}`),
	})
	require.NoError(t, err)
	assert.JSONEq(t, `{"via":"custom domain"}`, apigwWSRead(t, conn))
}
